// SPDX-License-Identifier: GPL-3.0-or-later

package apksig

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/ryptozee/apkd/internal/apksig/apksigtest"
)

func read(t *testing.T, b []byte) (*Signer, error) {
	t.Helper()
	return Read(bytes.NewReader(b), int64(len(b)))
}

// ---------- tests ----------

func TestReadV2(t *testing.T) {
	c := apksigtest.Cert(t, "Dev A")
	s, err := read(t, apksigtest.APK(t, apksigtest.SigningBlock(apksigtest.Pair{ID: apksigtest.IDV2, Value: apksigtest.SchemeValue(apksigtest.V2Signer(c))}), ""))
	if err != nil {
		t.Fatal(err)
	}
	if s.Scheme != "v2" || len(s.Certificates) != 1 {
		t.Fatalf("signer = %+v", s)
	}
	got := s.Certificates[0]
	if got.SHA256 != apksigtest.Digest(c) || got.Subject != "CN=Dev A,O=Example Org" {
		t.Fatalf("certificate = %+v, want sha256 %s", got, apksigtest.Digest(c))
	}
}

func TestReadPrefersNewestScheme(t *testing.T) {
	a, b, c := apksigtest.Cert(t, "Old"), apksigtest.Cert(t, "Mid"), apksigtest.Cert(t, "New")
	v2 := apksigtest.Pair{ID: apksigtest.IDV2, Value: apksigtest.SchemeValue(apksigtest.V2Signer(a))}
	v3 := apksigtest.Pair{ID: apksigtest.IDV3, Value: apksigtest.SchemeValue(apksigtest.V3Signer(b))}
	v31 := apksigtest.Pair{ID: apksigtest.IDV31, Value: apksigtest.SchemeValue(apksigtest.V3Signer(c))}

	s, err := read(t, apksigtest.APK(t, apksigtest.SigningBlock(v2, v3), ""))
	if err != nil || s.Scheme != "v3" || s.Certificates[0].SHA256 != apksigtest.Digest(b) {
		t.Fatalf("v2+v3: %+v, %v", s, err)
	}
	s, err = read(t, apksigtest.APK(t, apksigtest.SigningBlock(v31, v2, v3), ""))
	if err != nil || s.Scheme != "v3.1" || s.Certificates[0].SHA256 != apksigtest.Digest(c) {
		t.Fatalf("v2+v3+v3.1: %+v, %v", s, err)
	}
}

func TestReadKeepsEachSignersCertificateOnce(t *testing.T) {
	a, b, chain := apksigtest.Cert(t, "A"), apksigtest.Cert(t, "B"), apksigtest.Cert(t, "Intermediate")
	// The first certificate of each signer is its signing certificate; the
	// rest is chain. A signer repeated (v3 per SDK range) is listed once.
	s, err := read(t, apksigtest.APK(t, apksigtest.SigningBlock(apksigtest.Pair{ID: apksigtest.IDV3, Value: apksigtest.SchemeValue(apksigtest.V3Signer(a, chain), apksigtest.V3Signer(b), apksigtest.V3Signer(a))}), ""))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Certificates) != 2 || s.Certificates[0].SHA256 != apksigtest.Digest(a) || s.Certificates[1].SHA256 != apksigtest.Digest(b) {
		t.Fatalf("certificates = %+v", s.Certificates)
	}
}

func TestReadWithZipComment(t *testing.T) {
	c := apksigtest.Cert(t, "Dev")
	s, err := read(t, apksigtest.APK(t, apksigtest.SigningBlock(apksigtest.Pair{ID: apksigtest.IDV2, Value: apksigtest.SchemeValue(apksigtest.V2Signer(c))}), "a zip comment"))
	if err != nil || s.Certificates[0].SHA256 != apksigtest.Digest(c) {
		t.Fatalf("%+v, %v", s, err)
	}
}

func TestReadIgnoresOtherBlockEntries(t *testing.T) {
	c := apksigtest.Cert(t, "Dev")
	padding := apksigtest.Pair{ID: 0x42726577, Value: make([]byte, 100)} // verity padding
	s, err := read(t, apksigtest.APK(t, apksigtest.SigningBlock(padding, apksigtest.Pair{ID: apksigtest.IDV2, Value: apksigtest.SchemeValue(apksigtest.V2Signer(c))}), ""))
	if err != nil || s.Certificates[0].SHA256 != apksigtest.Digest(c) {
		t.Fatalf("%+v, %v", s, err)
	}
}

func TestReadUnparsableCertificateStillHashed(t *testing.T) {
	junk := []byte("not a DER certificate")
	s, err := read(t, apksigtest.APK(t, apksigtest.SigningBlock(apksigtest.Pair{ID: apksigtest.IDV2, Value: apksigtest.SchemeValue(apksigtest.V2Signer(junk))}), ""))
	if err != nil || s.Certificates[0].SHA256 != apksigtest.Digest(junk) || s.Certificates[0].Subject != "" {
		t.Fatalf("%+v, %v", s, err)
	}
}

func TestReadNoSignature(t *testing.T) {
	_, err := read(t, apksigtest.APK(t, nil, ""))
	if !errors.Is(err, ErrNoSignature) {
		t.Fatalf("plain zip: err = %v, want ErrNoSignature", err)
	}
	// A signing block with no v2/v3 entry (e.g. padding only).
	_, err = read(t, apksigtest.APK(t, apksigtest.SigningBlock(apksigtest.Pair{ID: 0x42726577, Value: make([]byte, 8)}), ""))
	if !errors.Is(err, ErrNoSignature) {
		t.Fatalf("block without scheme: err = %v, want ErrNoSignature", err)
	}
}

func TestReadRejectsMalformedInput(t *testing.T) {
	c := apksigtest.Cert(t, "Dev")
	good := apksigtest.APK(t, apksigtest.SigningBlock(apksigtest.Pair{ID: apksigtest.IDV2, Value: apksigtest.SchemeValue(apksigtest.V2Signer(c))}), "")
	eocd := bytes.LastIndex(good, []byte{0x50, 0x4b, 0x05, 0x06})
	cd := int(binary.LittleEndian.Uint32(good[eocd+16:]))

	cases := map[string]func([]byte) []byte{
		"not a zip":         func([]byte) []byte { return []byte("hello") },
		"empty":             func([]byte) []byte { return nil },
		"cd offset too big": func(b []byte) []byte { binary.LittleEndian.PutUint32(b[eocd+16:], 1<<30); return b },
		"block size huge":   func(b []byte) []byte { binary.LittleEndian.PutUint64(b[cd-24:], 1<<62); return b },
		"sizes disagree": func(b []byte) []byte {
			start := cd - 24 - int(binary.LittleEndian.Uint64(b[cd-24:])) + 16
			binary.LittleEndian.PutUint64(b[start:], 7)
			return b
		},
		"signer length overflow": func(b []byte) []byte {
			i := bytes.Index(b, binary.LittleEndian.AppendUint32(nil, apksigtest.IDV2))
			binary.LittleEndian.PutUint32(b[i+4:], 0xfffffff0)
			return b
		},
	}
	for name, corrupt := range cases {
		b := corrupt(append([]byte{}, good...))
		if _, err := read(t, b); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestSameCertificates(t *testing.T) {
	a, b := apksigtest.Cert(t, "A"), apksigtest.Cert(t, "B")
	sa := &Signer{Scheme: "v3", Certificates: []Certificate{{SHA256: apksigtest.Digest(a)}}}
	sa2 := &Signer{Scheme: "v2", Certificates: []Certificate{{SHA256: apksigtest.Digest(a), Subject: "CN=A"}}}
	sb := &Signer{Scheme: "v3", Certificates: []Certificate{{SHA256: apksigtest.Digest(b)}}}
	if !sa.SameCertificates(sa2) {
		t.Error("same certificate under different schemes must match")
	}
	if sa.SameCertificates(sb) || sa.SameCertificates(nil) {
		t.Error("different certificates must not match")
	}
}

func FuzzRead(f *testing.F) {
	f.Add(apksigtest.APK(f, apksigtest.SigningBlock(apksigtest.Pair{ID: apksigtest.IDV2, Value: apksigtest.SchemeValue(apksigtest.V2Signer(apksigtest.Cert(f, "Dev")))}), ""))
	f.Add(apksigtest.APK(f, apksigtest.SigningBlock(apksigtest.Pair{ID: apksigtest.IDV3, Value: apksigtest.SchemeValue(apksigtest.V3Signer(apksigtest.Cert(f, "Dev")))}), "c"))
	f.Add(apksigtest.APK(f, nil, ""))
	f.Fuzz(func(t *testing.T, b []byte) {
		Read(bytes.NewReader(b), int64(len(b))) // must not panic or hang
	})
}
