// SPDX-License-Identifier: GPL-3.0-or-later
//
// The x-ps-rh layout (RequestHeader fields and the constants put in them) and
// the fallback vending version 82201710 are copied from gplayapi's
// net/PsRhSigner.kt (SPDX-FileCopyrightText: 2026 Aurora OSS,
// GPL-3.0-or-later).

package gplay

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/playpb"
)

const (
	defaultAndroidSDK     = 34
	defaultVendingVersion = 82201710 // used when the profile has no Vending.versionCode, as Play's client does
)

// signer builds the x-ps-rh header: a gzip + URL-safe base64 RequestHeader
// carrying timestamps, locality, device metadata, a user agent with the GSF
// id, and a fresh UUID. It is regenerated for every request.
type signer struct {
	now  func() time.Time
	uuid func() string
}

func newSigner(now func() time.Time, uuid func() string) signer {
	if now == nil {
		now = time.Now
	}
	if uuid == nil {
		uuid = randomUUID
	}
	return signer{now: now, uuid: uuid}
}

func (sg signer) psrh(s auth.Session) (string, error) {
	if s.GSFID == "" {
		return "", errors.New("x-ps-rh: session has no GSF id")
	}
	androidID, err := strconv.ParseUint(s.GSFID, 16, 64)
	if err != nil {
		return "", errors.New("x-ps-rh: GSF id is not 64-bit hex")
	}
	props := s.Profile.Props

	ts := timestamp(sg.now())
	timestamps, err := gzipB64(&playpb.TimestampContainer{NestedTimestamp: &playpb.NestedTimestamp{
		Wrapper:   &playpb.TimestampWrapper{Timestamp: ts},
		Timestamp: ts,
	}})
	if err != nil {
		return "", err
	}

	country := countryOf(s.Locale)
	entry := &playpb.TimestampEntry{Entry: country, Timestamp: timestamp(sg.now())}
	locality, err := gzipB64(&playpb.Locality{
		Unknown1:    proto.Uint32(1),
		Unknown2:    proto.Uint32(2),
		CountryCode: proto.String(""),
		Region:      entry,
		Country:     entry,
		Unknown3:    proto.Uint32(0),
	})
	if err != nil {
		return "", err
	}

	h := &playpb.RequestHeader{
		EncodedTimestamps: &playpb.StringWrapper{Data: proto.String(timestamps)},
		Locality:          &playpb.LocalityWrapper{EncodedLocalityProto: proto.String(locality)},
		Unknown:           &playpb.IntWrapper{Integer: proto.Uint32(5)},
		Empty:             proto.String(""),
		DeviceMeta: &playpb.DeviceMeta{
			Android: &playpb.AndroidVersionMeta{
				AndroidSdk:         proto.Uint32(uint32(intOr(props["Build.VERSION.SDK_INT"], defaultAndroidSDK))),
				BuildNumber:        proto.String(props["Build.ID"]),
				AndroidVersion:     proto.String(props["Build.VERSION.RELEASE"]),
				VendingVersionCode: proto.Uint64(uint64(intOr(props["Vending.versionCode"], defaultVendingVersion))),
			},
			Unknown1: &playpb.UnknownByte12{},
			Unknown2: proto.Uint32(1),
		},
		UserAgent: &playpb.UserAgent{
			DeviceName:        proto.String(props["Build.DEVICE"]),
			DeviceHardware:    proto.String(props["Build.HARDWARE"]),
			DeviceModelName:   proto.String(props["Build.MODEL"]),
			FinskyVersion:     proto.String("Finsky/" + props["Vending.versionString"]),
			DeviceProductName: proto.String(props["Build.PRODUCT"]),
			AndroidId:         proto.Uint64(androidID),
			BuildFingerprint:  proto.String(props["Build.FINGERPRINT"]),
		},
		Uuid: &playpb.Uuid{Uuid: proto.String(sg.uuid()), Unknown: proto.Uint32(2)},
	}
	return gzipB64(h)
}

func timestamp(t time.Time) *playpb.Timestamp {
	ms := t.UnixMilli()
	return &playpb.Timestamp{Seconds: uint64(ms / 1000), Nanos: uint32(ms%1000) * 1_000_000}
}

// gzipB64 marshals m, gzips it and encodes it as unpadded URL-safe base64.
func gzipB64(m proto.Message) (string, error) {
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("x-ps-rh: %w", err)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.OS = 0 // as java.util.zip.GZIPOutputStream writes
	if _, err := zw.Write(raw); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf.Bytes()), nil
}

// countryOf returns the two-letter region of a BCP 47 tag ("en-US" → "US"),
// or "" when it has none (a language-only tag or a UN M.49 region).
func countryOf(tag string) string {
	parts := strings.FieldsFunc(tag, func(r rune) bool { return r == '-' || r == '_' })
	for _, p := range parts[min(1, len(parts)):] {
		if len(p) == 2 && isAlpha(p) {
			return strings.ToUpper(p)
		}
	}
	return ""
}

func isAlpha(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

func intOr(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n == 0 {
		return def
	}
	return n
}

func randomUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// itemFieldMask is the x-dfe-item-field-mask APKd sends on getItems:
// RegionalMetadata name (1), price (10) and availability (11);
// GenericMetadata version (2) and developer (14, 15, 45). Standard base64
// without padding: Play answers HTTP 500 to the URL-safe alphabet.
func itemFieldMask() string {
	raw, _ := proto.Marshal(&playpb.FieldMask{
		SharedFields:       bitset(1, 10, 11),
		TypeSpecificFields: bitset(2, 14, 15, 45),
	})
	return base64.RawStdEncoding.EncodeToString(raw)
}

// bitset encodes field numbers as java.util.BitSet.toByteArray() does:
// little-endian, bit n in byte n/8 under mask 1<<(n%8), no trailing zeros.
func bitset(bits ...int) []byte {
	var out []byte
	for _, n := range bits {
		for len(out) <= n/8 {
			out = append(out, 0)
		}
		out[n/8] |= 1 << (n % 8)
	}
	return out
}
