// SPDX-License-Identifier: GPL-3.0-or-later

// Package apksig reads who signed an APK: the signing certificates in its
// APK Signing Block (APK Signature Scheme v2, v3 and v3.1), the same place
// Android reads them from on install.
//
// It does not verify the signatures. APKd already checks every APK against
// the SHA-256 Google Play delivered, so the bytes are the ones Play serves;
// this package reports which certificate they were signed with, so you can
// compare it with the developer's known certificate. APKs signed only with
// the old JAR scheme (v1) have no signing block and yield ErrNoSignature.
//
// Format reference: https://source.android.com/docs/security/features/apksigning/v2
package apksig

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

// Block entry IDs of the signature schemes, newest first.
const (
	idV31 = 0x1b93ad61
	idV3  = 0xf05368c0
	idV2  = 0x7109871a
)

var schemes = []struct {
	id   uint32
	name string
}{{idV31, "v3.1"}, {idV3, "v3"}, {idV2, "v2"}}

const (
	blockMagic   = "APK Sig Block 42"
	eocdSig      = 0x06054b50
	eocdMinSize  = 22
	maxComment   = 0xffff
	maxBlockSize = 32 << 20 // real blocks are kilobytes; this bounds memory
)

var (
	// ErrNoSignature means the APK has no v2/v3 signing block.
	ErrNoSignature = errors.New("apksig: no APK Signature Scheme v2/v3 block")
	// ErrMalformed means the zip structure or signing block is invalid.
	ErrMalformed = errors.New("apksig: malformed APK")
)

// Certificate is one signing certificate.
type Certificate struct {
	SHA256  string `json:"sha256"`            // of the DER encoding, lowercase hex
	Subject string `json:"subject,omitempty"` // distinguished name, if it parses
}

// Signer describes an APK's signing: the newest scheme present and the
// signing certificate of each of its signers (usually exactly one).
type Signer struct {
	Scheme       string        `json:"scheme"` // "v3.1", "v3" or "v2"
	Certificates []Certificate `json:"certificates"`
}

// SameCertificates reports whether s and o list the same certificates, in
// any order and whatever the scheme. A nil Signer matches nothing.
func (s *Signer) SameCertificates(o *Signer) bool {
	if s == nil || o == nil || len(s.Certificates) != len(o.Certificates) {
		return false
	}
	set := map[string]bool{}
	for _, c := range s.Certificates {
		set[c.SHA256] = true
	}
	for _, c := range o.Certificates {
		if !set[c.SHA256] {
			return false
		}
	}
	return true
}

// Read returns the signer of the APK in r, which is size bytes long.
func Read(r io.ReaderAt, size int64) (*Signer, error) {
	cdOffset, err := centralDirectory(r, size)
	if err != nil {
		return nil, err
	}
	entries, err := readBlock(r, cdOffset)
	if err != nil {
		return nil, err
	}
	for _, sc := range schemes {
		if v, ok := entries[sc.id]; ok {
			certs, err := certificates(v)
			if err != nil {
				return nil, fmt.Errorf("%w: %s block: %v", ErrMalformed, sc.name, err)
			}
			return &Signer{Scheme: sc.name, Certificates: certs}, nil
		}
	}
	return nil, ErrNoSignature
}

// centralDirectory finds the End of Central Directory record and returns
// the central directory's offset.
func centralDirectory(r io.ReaderAt, size int64) (int64, error) {
	if size < eocdMinSize {
		return 0, fmt.Errorf("%w: too small for a zip", ErrMalformed)
	}
	n := min(size, eocdMinSize+maxComment)
	tail := make([]byte, n)
	if _, err := r.ReadAt(tail, size-n); err != nil && err != io.EOF {
		return 0, err
	}
	// The record is the last signature whose comment runs exactly to the end.
	for i := len(tail) - eocdMinSize; i >= 0; i-- {
		if binary.LittleEndian.Uint32(tail[i:]) != eocdSig {
			continue
		}
		if int(binary.LittleEndian.Uint16(tail[i+20:])) != len(tail)-i-eocdMinSize {
			continue
		}
		cd := int64(binary.LittleEndian.Uint32(tail[i+16:]))
		if cd == 0xffffffff {
			return 0, fmt.Errorf("%w: zip64 is not supported", ErrMalformed)
		}
		if cd > size-n+int64(i) {
			return 0, fmt.Errorf("%w: central directory offset out of range", ErrMalformed)
		}
		return cd, nil
	}
	return 0, fmt.Errorf("%w: no end of central directory record", ErrMalformed)
}

// readBlock reads the APK Signing Block that ends where the central
// directory starts and returns its entries by ID. No block: ErrNoSignature.
func readBlock(r io.ReaderAt, cdOffset int64) (map[uint32][]byte, error) {
	if cdOffset < 24+8 {
		return nil, ErrNoSignature
	}
	footer := make([]byte, 24)
	if _, err := r.ReadAt(footer, cdOffset-24); err != nil {
		return nil, err
	}
	if string(footer[8:]) != blockMagic {
		return nil, ErrNoSignature
	}
	blockSize := binary.LittleEndian.Uint64(footer)
	if blockSize < 24 || blockSize > maxBlockSize || int64(blockSize)+8 > cdOffset {
		return nil, fmt.Errorf("%w: signing block size %d", ErrMalformed, blockSize)
	}
	block := make([]byte, blockSize+8)
	if _, err := r.ReadAt(block, cdOffset-int64(blockSize)-8); err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint64(block) != blockSize {
		return nil, fmt.Errorf("%w: signing block sizes disagree", ErrMalformed)
	}
	pairs := block[8 : len(block)-24]
	entries := map[uint32][]byte{}
	for len(pairs) > 0 {
		if len(pairs) < 8 {
			return nil, fmt.Errorf("%w: truncated signing block entry", ErrMalformed)
		}
		n := binary.LittleEndian.Uint64(pairs)
		if n < 4 || n > uint64(len(pairs)-8) {
			return nil, fmt.Errorf("%w: signing block entry length %d", ErrMalformed, n)
		}
		id := binary.LittleEndian.Uint32(pairs[8:])
		entries[id] = pairs[12 : 8+n]
		pairs = pairs[8+n:]
	}
	return entries, nil
}

// certificates returns the signing certificate (the first one) of every
// signer in a v2, v3 or v3.1 scheme block, each listed once. The schemes
// share the layout up to the certificates; v3 adds SDK bounds after them.
func certificates(value []byte) ([]Certificate, error) {
	signers, err := prefixed(&value)
	if err != nil {
		return nil, err
	}
	var out []Certificate
	seen := map[string]bool{}
	for len(signers) > 0 {
		signer, err := prefixed(&signers)
		if err != nil {
			return nil, err
		}
		signedData, err := prefixed(&signer)
		if err != nil {
			return nil, err
		}
		if _, err := prefixed(&signedData); err != nil { // digests
			return nil, err
		}
		certs, err := prefixed(&signedData)
		if err != nil {
			return nil, err
		}
		der, err := prefixed(&certs)
		if err != nil {
			return nil, fmt.Errorf("signer has no certificate: %v", err)
		}
		c := describe(der)
		if !seen[c.SHA256] {
			seen[c.SHA256] = true
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no signers")
	}
	return out, nil
}

// describe hashes a DER certificate and, if it parses, names its subject.
func describe(der []byte) Certificate {
	sum := sha256.Sum256(der)
	c := Certificate{SHA256: hex.EncodeToString(sum[:])}
	if parsed, err := x509.ParseCertificate(der); err == nil {
		c.Subject = parsed.Subject.String()
	}
	return c
}

// prefixed takes a uint32-length-prefixed field off the front of *b.
func prefixed(b *[]byte) ([]byte, error) {
	if len(*b) < 4 {
		return nil, errors.New("truncated length prefix")
	}
	n := binary.LittleEndian.Uint32(*b)
	rest := (*b)[4:]
	if uint64(n) > uint64(len(rest)) {
		return nil, fmt.Errorf("length %d exceeds the %d bytes left", n, len(rest))
	}
	field := rest[:n]
	*b = rest[n:]
	return field, nil
}
