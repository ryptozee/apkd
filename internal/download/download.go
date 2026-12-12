// SPDX-License-Identifier: GPL-3.0-or-later

// Package download fetches a resolved release's files from the Play CDN and
// packages them: a single file as .apk, several as a stored-zip .apks. It
// streams, verifies each file's SHA-256 when Play supplied one, and never
// puts signed CDN URLs into errors or logs. Both the HTTP API and the CLI
// use it; the CLI also writes a provenance manifest (see Manifest).
package download

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/apksig"
)

var (
	ErrNoFiles        = errors.New("google play returned no files")
	ErrUnsafeName     = errors.New("google play returned an unsafe file name")
	ErrChecksum       = errors.New("sha-256 mismatch")
	ErrFetchFailed    = errors.New("fetching from the Play CDN failed")
	ErrSignerMismatch = errors.New("the APKs are not all signed with the same certificates")
)

// Entry names come from Google Play, but are still validated before being
// used as zip entries: no separators, no leading dot, no "..".
var safeName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// Check rejects releases that cannot be packaged safely.
func Check(rel *apk.Release) error {
	if len(rel.Files) == 0 {
		return ErrNoFiles
	}
	for _, f := range rel.Files {
		if !safeName.MatchString(f.Name) || strings.Contains(f.Name, "..") {
			return fmt.Errorf("%w: %q", ErrUnsafeName, f.Name)
		}
	}
	return nil
}

// IsBundle reports whether the release is packaged as a .apks zip.
func IsBundle(rel *apk.Release) bool { return len(rel.Files) > 1 }

// Format is "apk" for a single file and "apks" for a bundle.
func Format(rel *apk.Release) string {
	if IsBundle(rel) {
		return "apks"
	}
	return "apk"
}

// Filename is <package>_<versionCode>.apk or .apks.
func Filename(rel *apk.Release) string {
	return fmt.Sprintf("%s_%d.%s", rel.Package, rel.VersionCode, Format(rel))
}

// Open starts every CDN download before anything is written, so a failure
// can still be reported cleanly. On error all opened bodies are closed. The
// error names the file and the HTTP status, never the signed URL.
func Open(ctx context.Context, c *http.Client, files []apk.File) ([]io.ReadCloser, error) {
	bodies, _, err := open(ctx, c, files, nil)
	return bodies, err
}

// opened is what open learned about one CDN response.
type opened struct {
	status int
	took   time.Duration // until the response headers arrived
}

// open is Open, also returning each response's status and latency. When
// log is non-nil a failed fetch is reported there before returning.
func open(ctx context.Context, c *http.Client, files []apk.File, log *progress) ([]io.ReadCloser, []opened, error) {
	bodies := make([]io.ReadCloser, 0, len(files))
	info := make([]opened, 0, len(files))
	for _, f := range files {
		start := log.now()
		b, status, err := fetch(ctx, c, f)
		took := log.now().Sub(start)
		if err != nil {
			log.failed(f.Name, status, took)
			CloseAll(bodies)
			return nil, nil, fmt.Errorf("%w: %s: %s", ErrFetchFailed, f.Name, err)
		}
		bodies = append(bodies, b)
		info = append(info, opened{status: status, took: took})
	}
	return bodies, info, nil
}

// CloseAll closes every body.
func CloseAll(bodies []io.ReadCloser) {
	for _, b := range bodies {
		b.Close()
	}
}

// fetchError is a URL-free description of a failed CDN request.
type fetchError string

func (e fetchError) Error() string { return string(e) }

func fetch(ctx context.Context, c *http.Client, f apk.File) (io.ReadCloser, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return nil, 0, fetchError("bad url")
	}
	for k, vs := range f.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // url.Error embeds the URL; keep only the cause
			return nil, 0, fetchError(ue.Err.Error())
		}
		return nil, 0, fetchError("request failed")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, resp.StatusCode, fetchError(fmt.Sprintf("CDN answered %d", resp.StatusCode))
	}
	return resp.Body, resp.StatusCode, nil
}

// FileSum describes one file as it was actually written: its byte count and
// the SHA-256 of those bytes, computed while streaming, and for an APK the
// certificates in its v2/v3 signing block (nil if it has none).
type FileSum struct {
	Name   string         `json:"name"`
	Type   apk.FileType   `json:"type"`
	Size   int64          `json:"size"`
	SHA256 string         `json:"sha256"`
	Signer *apksig.Signer `json:"signer,omitempty"`
}

// Write streams bodies (in rel.Files order) to w: the raw file for a single
// APK, a stored zip otherwise. Each file with a SHA256 is verified; a
// mismatch returns ErrChecksum (w may already hold the bad bytes).
func Write(w io.Writer, rel *apk.Release, bodies []io.ReadCloser) error {
	_, err := write(w, rel, bodies, nil)
	return err
}

// write is Write, returning what was written. done, if set, is called after
// each file has been copied and verified.
func write(w io.Writer, rel *apk.Release, bodies []io.ReadCloser, done func(i int, s FileSum)) ([]FileSum, error) {
	sums := make([]FileSum, 0, len(rel.Files))
	copyOne := func(i int, dst io.Writer) error {
		s, err := copyChecked(dst, rel.Files[i], bodies[i])
		if err != nil {
			return err
		}
		sums = append(sums, s)
		if done != nil {
			done(i, s)
		}
		return nil
	}
	if !IsBundle(rel) {
		err := copyOne(0, w) // appends to sums; must run before sums is read
		return sums, err
	}
	zw := zip.NewWriter(w)
	for i, f := range rel.Files {
		// APKs are already compressed; Store keeps it fast and streaming.
		ew, err := zw.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Store})
		if err != nil {
			return nil, err
		}
		if err := copyOne(i, ew); err != nil {
			return nil, err
		}
	}
	return sums, zw.Close()
}

// copyChecked copies r to w, always hashing, and compares the digest with
// the one Play supplied, if any.
func copyChecked(w io.Writer, f apk.File, r io.Reader) (FileSum, error) {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), r)
	if err != nil {
		return FileSum{}, fmt.Errorf("%s: %w", f.Name, err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if f.SHA256 != "" && !strings.EqualFold(got, f.SHA256) {
		return FileSum{}, fmt.Errorf("%w: %s", ErrChecksum, f.Name)
	}
	return FileSum{Name: f.Name, Type: f.Type, Size: n, SHA256: got}, nil
}

// SaveOptions tune Save. The zero value is quiet.
type SaveOptions struct {
	// Verbose, if set, receives one line per CDN fetch: the file name,
	// HTTP status, bytes and time taken. Never the URL or its headers.
	Verbose io.Writer
	// Now is the clock used for those timings; default time.Now.
	Now func() time.Time
}

// Saved is the result of Save.
type Saved struct {
	Path  string    // final file
	Files []FileSum // in rel.Files order, as written and verified
}

// Signer returns the signer shared by every APK in the download (OBBs are
// not APKs and are skipped): the base APK's, or nil if no APK has a v2/v3
// signing block. If the APKs disagree, which Android would refuse to
// install, it returns ErrSignerMismatch naming the first odd file.
func (s *Saved) Signer() (*apksig.Signer, error) {
	var first *FileSum
	for i := range s.Files {
		f := &s.Files[i]
		if f.Type == apk.OBB {
			continue
		}
		if first == nil {
			first = f
			continue
		}
		same := f.Signer == nil && first.Signer == nil || first.Signer.SameCertificates(f.Signer)
		if !same {
			return nil, fmt.Errorf("%w: %s and %s", ErrSignerMismatch, first.Name, f.Name)
		}
	}
	if first == nil {
		return nil, nil
	}
	return first.Signer, nil
}

// Save downloads rel into dir (created if missing) as Filename(rel). It
// writes to a temp file and renames it into place, so dir never holds a
// partial or unverified download.
func Save(ctx context.Context, c *http.Client, rel *apk.Release, dir string, o SaveOptions) (*Saved, error) {
	if err := Check(rel); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	log := newProgress(o)
	bodies, info, err := open(ctx, c, rel.Files, log)
	if err != nil {
		return nil, err
	}
	defer CloseAll(bodies)

	final := filepath.Join(dir, Filename(rel))
	var sums []FileSum
	err = writeAtomic(final, func(w io.Writer) error {
		start := log.now()
		var werr error
		sums, werr = write(w, rel, bodies, func(i int, s FileSum) {
			end := log.now()
			log.fetched(s.Name, info[i].status, s.Size, info[i].took+end.Sub(start))
			start = end
		})
		return werr
	})
	if err != nil {
		return nil, err
	}
	readSigners(final, rel, sums)
	return &Saved{Path: final, Files: sums}, nil
}

// readSigners records the signer of every APK in the saved file at path.
// An APK without a v2/v3 signing block, or one that cannot be read, gets
// none; that is reported, not an error, since the bytes are already
// verified against Play.
func readSigners(path string, rel *apk.Release, sums []FileSum) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return
	}
	if !IsBundle(rel) {
		if sums[0].Type != apk.OBB {
			sums[0].Signer, _ = apksig.Read(f, st.Size())
		}
		return
	}
	// Entries are stored uncompressed, so each APK can be read in place.
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return
	}
	entries := map[string]*zip.File{}
	for _, e := range zr.File {
		entries[e.Name] = e
	}
	for i := range sums {
		e, ok := entries[sums[i].Name]
		if !ok || sums[i].Type == apk.OBB || e.Method != zip.Store {
			continue
		}
		off, err := e.DataOffset()
		if err != nil {
			continue
		}
		size := int64(e.UncompressedSize64)
		sums[i].Signer, _ = apksig.Read(io.NewSectionReader(f, off, size), size)
	}
}

// writeAtomic writes path via a temp file in the same directory and a
// rename, so readers never see a partial file.
func writeAtomic(path string, fill func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".apkd-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if err := fill(tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// progress writes Save's verbose lines. A nil *progress is quiet.
type progress struct {
	w     io.Writer
	clock func() time.Time
}

func newProgress(o SaveOptions) *progress {
	p := &progress{w: o.Verbose, clock: o.Now}
	if p.clock == nil {
		p.clock = time.Now
	}
	return p
}

func (p *progress) now() time.Time {
	if p == nil {
		return time.Time{}
	}
	return p.clock()
}

func (p *progress) fetched(name string, status int, n int64, d time.Duration) {
	if p == nil || p.w == nil {
		return
	}
	fmt.Fprintf(p.w, "apkd: %-4s %3d %7s  cdn %s, %s\n", http.MethodGet, status, Duration(d), name, Bytes(n))
}

// failed logs a fetch that got status (0: no response). Network errors are
// not quoted, since they can name the CDN host.
func (p *progress) failed(name string, status int, d time.Duration) {
	if p == nil || p.w == nil {
		return
	}
	if status == 0 {
		fmt.Fprintf(p.w, "apkd: %-4s %3s %7s  cdn %s: failed\n", http.MethodGet, "---", Duration(d), name)
		return
	}
	fmt.Fprintf(p.w, "apkd: %-4s %3d %7s  cdn %s: failed\n", http.MethodGet, status, Duration(d), name)
}

// Duration formats d for logs: milliseconds below a minute.
func Duration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return d.Round(100 * time.Millisecond).String()
}

// Bytes formats n in decimal units: 512 B, 3.4 kB, 52.1 MB, 1.2 GB.
func Bytes(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1e6:
		return fmt.Sprintf("%.1f kB", float64(n)/1e3)
	case n < 1e9:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/1e9)
}
