// SPDX-License-Identifier: GPL-3.0-or-later

package gplay

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/device"
	"github.com/ryptozee/apkd/internal/playpb"
)

var fixedNow = time.UnixMilli(1765000000123)

func fixedClock() time.Time { return fixedNow }
func fixedUUID() string     { return "123e4567-e89b-42d3-a456-426614174000" }

func testSession() auth.Session {
	return auth.Session{
		Profile:                 device.Default(),
		Locale:                  "en-US",
		GSFID:                   "3f00000000000abc",
		DeviceConfigToken:       "config-token",
		CheckinConsistencyToken: "consistency-token",
	}
}

// unwrap reverses the gzip + URL-safe base64 (unpadded) layer.
func unwrap(t *testing.T, s string) []byte {
	t.Helper()
	if strings.ContainsAny(s, "+/=") {
		t.Fatalf("not unpadded URL-safe base64: %q", s)
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func decodeRH(t *testing.T, s string) *playpb.RequestHeader {
	t.Helper()
	h := &playpb.RequestHeader{}
	if err := proto.Unmarshal(unwrap(t, s), h); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestPsRhDecodesToTheExpectedHeader(t *testing.T) {
	sg := signer{now: fixedClock, uuid: fixedUUID}
	s := testSession()

	v, err := sg.psrh(s)
	if err != nil {
		t.Fatal(err)
	}
	h := decodeRH(t, v)

	ts := &playpb.Timestamp{Seconds: 1765000000, Nanos: 123000000}
	gotTS := &playpb.TimestampContainer{}
	if err := proto.Unmarshal(unwrap(t, h.GetEncodedTimestamps().GetData()), gotTS); err != nil {
		t.Fatal(err)
	}
	wantTS := &playpb.TimestampContainer{NestedTimestamp: &playpb.NestedTimestamp{
		Wrapper:   &playpb.TimestampWrapper{Timestamp: ts},
		Timestamp: ts,
	}}
	if !proto.Equal(gotTS, wantTS) {
		t.Errorf("timestamps\n got %v\nwant %v", gotTS, wantTS)
	}

	gotLoc := &playpb.Locality{}
	if err := proto.Unmarshal(unwrap(t, h.GetLocality().GetEncodedLocalityProto()), gotLoc); err != nil {
		t.Fatal(err)
	}
	entry := &playpb.TimestampEntry{Entry: "US", Timestamp: ts}
	wantLoc := &playpb.Locality{
		Unknown1:    proto.Uint32(1),
		Unknown2:    proto.Uint32(2),
		CountryCode: proto.String(""),
		Region:      entry,
		Country:     entry,
		Unknown3:    proto.Uint32(0),
	}
	if !proto.Equal(gotLoc, wantLoc) {
		t.Errorf("locality\n got %v\nwant %v", gotLoc, wantLoc)
	}

	p := s.Profile.Props
	want := &playpb.RequestHeader{
		EncodedTimestamps: h.EncodedTimestamps, // checked above
		Locality:          h.Locality,          // checked above
		Unknown:           &playpb.IntWrapper{Integer: proto.Uint32(5)},
		Empty:             proto.String(""),
		DeviceMeta: &playpb.DeviceMeta{
			Android: &playpb.AndroidVersionMeta{
				AndroidSdk:         proto.Uint32(35),
				BuildNumber:        proto.String(p["Build.ID"]),
				AndroidVersion:     proto.String("15"),
				VendingVersionCode: proto.Uint64(82201710),
			},
			Unknown1: &playpb.UnknownByte12{},
			Unknown2: proto.Uint32(1),
		},
		UserAgent: &playpb.UserAgent{
			DeviceName:        proto.String("tegu"),
			DeviceHardware:    proto.String("tegu"),
			DeviceModelName:   proto.String("Pixel 9a"),
			FinskyVersion:     proto.String("Finsky/" + p["Vending.versionString"]),
			DeviceProductName: proto.String("tegu"),
			AndroidId:         proto.Uint64(0x3f00000000000abc),
			BuildFingerprint:  proto.String(p["Build.FINGERPRINT"]),
		},
		Uuid: &playpb.Uuid{Uuid: proto.String(fixedUUID()), Unknown: proto.Uint32(2)},
	}
	if !proto.Equal(h, want) {
		t.Fatalf("header\n got %v\nwant %v", h, want)
	}
}

func TestPsRhPresenceOnlyFieldsAreOnTheWire(t *testing.T) {
	v, err := signer{now: fixedClock, uuid: fixedUUID}.psrh(testSession())
	if err != nil {
		t.Fatal(err)
	}
	h := decodeRH(t, v)
	if h.Empty == nil || h.DeviceMeta.Unknown1 == nil {
		t.Fatal("empty (14) and deviceMeta.unknown1 (2) must be present")
	}
	loc := &playpb.Locality{}
	if err := proto.Unmarshal(unwrap(t, h.GetLocality().GetEncodedLocalityProto()), loc); err != nil {
		t.Fatal(err)
	}
	if loc.CountryCode == nil || loc.Unknown3 == nil {
		t.Fatal("locality countryCode (4) and unknown3 (11) must be present")
	}
}

func TestPsRhGSFIDAboveInt64Survives(t *testing.T) {
	s := testSession()
	s.GSFID = "ffffffffffffffff"
	v, err := signer{now: fixedClock, uuid: fixedUUID}.psrh(s)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeRH(t, v).GetUserAgent().GetAndroidId(); got != 0xffffffffffffffff {
		t.Fatalf("androidId = %x", got)
	}
}

func TestPsRhRejectsBadGSFID(t *testing.T) {
	for _, id := range []string{"", "xyz", "1ffffffffffffffff"} {
		s := testSession()
		s.GSFID = id
		if _, err := (signer{now: fixedClock, uuid: fixedUUID}).psrh(s); err == nil {
			t.Errorf("gsfid %q: expected error", id)
		}
	}
}

func TestPsRhVendingVersionCodeAndSDKDefaults(t *testing.T) {
	s := testSession()
	s.Profile.Props["Vending.versionCode"] = "84582130"
	s.Profile.Props["Build.VERSION.SDK_INT"] = ""
	v, err := signer{now: fixedClock, uuid: fixedUUID}.psrh(s)
	if err != nil {
		t.Fatal(err)
	}
	a := decodeRH(t, v).GetDeviceMeta().GetAndroid()
	if a.GetVendingVersionCode() != 84582130 || a.GetAndroidSdk() != 34 {
		t.Fatalf("vending=%d sdk=%d", a.GetVendingVersionCode(), a.GetAndroidSdk())
	}
}

func TestPsRhUsesAFreshUUIDPerRequestByDefault(t *testing.T) {
	sg := newSigner(nil, nil)
	a, _ := sg.psrh(testSession())
	b, _ := sg.psrh(testSession())
	ua := decodeRH(t, a).GetUuid().GetUuid()
	ub := decodeRH(t, b).GetUuid().GetUuid()
	if ua == ub || len(ua) != 36 || ua[14] != '4' {
		t.Fatalf("uuids %q %q", ua, ub)
	}
}

func TestCountryOf(t *testing.T) {
	for in, want := range map[string]string{
		"en-US":      "US",
		"en_GB":      "GB",
		"de-de":      "DE",
		"en":         "",
		"es-419":     "",
		"zh-Hans-CN": "CN",
		"":           "",
	} {
		if got := countryOf(in); got != want {
			t.Errorf("countryOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestItemFieldMask(t *testing.T) {
	// FieldMask{3: regional {1,10,11}, 4: generic {2,14,15,45}}, each a
	// java.util.BitSet.toByteArray(): bit n is byte n/8, mask 1<<(n%8).
	wire := []byte{
		0x1a, 0x02, 0x02, 0x0c,
		0x22, 0x06, 0x04, 0xc0, 0x00, 0x00, 0x00, 0x20,
	}
	want := base64.RawStdEncoding.EncodeToString(wire)
	if got := itemFieldMask(); got != want {
		t.Fatalf("mask = %q, want %q", got, want)
	}
	if strings.ContainsAny(want, "-_=") {
		t.Fatalf("mask must be standard alphabet without padding: %q", want)
	}
}

func TestBitset(t *testing.T) {
	if got := bitset(); len(got) != 0 {
		t.Fatalf("empty bitset = %x", got)
	}
	if got := bitset(0, 7, 8, 63); !bytes.Equal(got, []byte{0x81, 0x01, 0, 0, 0, 0, 0, 0x80}) {
		t.Fatalf("bitset = %x", got)
	}
}
