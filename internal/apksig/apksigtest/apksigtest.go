// SPDX-License-Identifier: GPL-3.0-or-later

// Package apksigtest builds synthetic signed APKs for tests: a small zip
// with an APK Signing Block holding real, self-signed X.509 certificates.
// The signatures themselves are placeholders; apksig does not verify them.
package apksigtest

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"math/big"
	"testing"
	"time"
)

// Block entry IDs of the signature schemes.
const (
	IDV2  = 0x7109871a
	IDV3  = 0xf05368c0
	IDV31 = 0x1b93ad61
)

// Cert returns a new self-signed DER certificate for CN=cn, O=Example Org.
func Cert(t testing.TB, cn string) []byte {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn, Organization: []string{"Example Org"}},
		NotBefore:    time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2050, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// Digest is the SHA-256 of a DER certificate, lowercase hex.
func Digest(der []byte) string {
	s := sha256.Sum256(der)
	return hex.EncodeToString(s[:])
}

func u32(n int) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(n)) }
func u64(n int) []byte { return binary.LittleEndian.AppendUint64(nil, uint64(n)) }

// lp prefixes b with its uint32 length.
func lp(parts ...[]byte) []byte {
	b := bytes.Join(parts, nil)
	return append(u32(len(b)), b...)
}

func certSeq(certs ...[]byte) []byte {
	var seq [][]byte
	for _, c := range certs {
		seq = append(seq, lp(c))
	}
	return lp(seq...)
}

// V2Signer is one signer of an APK Signature Scheme v2 block.
func V2Signer(certs ...[]byte) []byte {
	signedData := lp(lp(), certSeq(certs...), lp())   // prefixed: digests, certificates, attributes
	return lp(signedData, lp(), lp([]byte("pubkey"))) // signed data, signatures, public key
}

// V3Signer is one signer of a v3 (or v3.1) block.
func V3Signer(certs ...[]byte) []byte {
	signedData := lp(lp(), certSeq(certs...), u32(24), u32(0x7fffffff), lp())
	return lp(signedData, u32(24), u32(0x7fffffff), lp(), lp([]byte("pubkey")))
}

// SchemeValue is the value of a v2/v3 block entry holding these signers.
func SchemeValue(signers ...[]byte) []byte { return lp(signers...) }

// Pair is one entry of an APK Signing Block.
type Pair struct {
	ID    uint32
	Value []byte
}

// SigningBlock assembles an APK Signing Block from its entries.
func SigningBlock(pairs ...Pair) []byte {
	var body []byte
	for _, p := range pairs {
		body = append(body, u64(len(p.Value)+4)...)
		body = binary.LittleEndian.AppendUint32(body, p.ID)
		body = append(body, p.Value...)
	}
	size := len(body) + 8 + 16 // pairs, trailing size, magic
	out := append(u64(size), body...)
	out = append(out, u64(size)...)
	return append(out, "APK Sig Block 42"...)
}

// APK builds a small zip and, if block is non-nil, splices it in front of
// the central directory the way apksigner does.
func APK(t testing.TB, block []byte, comment string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range []string{"AndroidManifest.xml", "classes.dex"} {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte("contents of " + name))
	}
	if comment != "" {
		zw.SetComment(comment)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if block == nil {
		return b
	}
	eocd := bytes.LastIndex(b, []byte{0x50, 0x4b, 0x05, 0x06})
	cd := int(binary.LittleEndian.Uint32(b[eocd+16:]))
	out := append([]byte{}, b[:cd]...)
	out = append(out, block...)
	out = append(out, b[cd:]...)
	binary.LittleEndian.PutUint32(out[eocd+len(block)+16:], uint32(cd+len(block)))
	return out
}

// Signed returns an APK signed with the given certificates under one scheme
// ID (IDV2, IDV3 or IDV31): one signer per certificate.
func Signed(t testing.TB, id uint32, certs ...[]byte) []byte {
	t.Helper()
	var signers [][]byte
	for _, c := range certs {
		if id == IDV2 {
			signers = append(signers, V2Signer(c))
		} else {
			signers = append(signers, V3Signer(c))
		}
	}
	return APK(t, SigningBlock(Pair{id, SchemeValue(signers...)}), "")
}
