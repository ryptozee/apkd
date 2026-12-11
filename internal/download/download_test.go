// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryptozee/apkd/internal/apk"
)

func sum(b string) string {
	h := sha256.Sum256([]byte(b))
	return hex.EncodeToString(h[:])
}

// cdn serves path -> body and records the Cookie header it saw per path.
func cdn(t *testing.T, files map[string]string) (*httptest.Server, map[string]string) {
	t.Helper()
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.URL.Path]
		if !ok {
			http.Error(w, "nope", http.StatusForbidden)
			return
		}
		seen[r.URL.Path] = r.Header.Get("Cookie")
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func file(srv *httptest.Server, name, path, body string, typ apk.FileType) apk.File {
	return apk.File{Name: name, Type: typ, Size: int64(len(body)), SHA256: sum(body), URL: srv.URL + path}
}

func TestFilename(t *testing.T) {
	one := &apk.Release{Package: "com.a.b", VersionCode: 7, Files: []apk.File{{Name: "base.apk"}}}
	two := &apk.Release{Package: "com.a.b", VersionCode: 7, Files: []apk.File{{Name: "base.apk"}, {Name: "split_x.apk"}}}
	if got := Filename(one); got != "com.a.b_7.apk" {
		t.Errorf("single = %q", got)
	}
	if got := Filename(two); got != "com.a.b_7.apks" {
		t.Errorf("bundle = %q", got)
	}
}

func TestCheck(t *testing.T) {
	if err := Check(&apk.Release{}); !errors.Is(err, ErrNoFiles) {
		t.Errorf("empty: %v", err)
	}
	for _, bad := range []string{"../x.apk", "a/b.apk", ".hidden", "a..b.apk", ""} {
		rel := &apk.Release{Files: []apk.File{{Name: bad}}}
		if err := Check(rel); !errors.Is(err, ErrUnsafeName) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if err := Check(&apk.Release{Files: []apk.File{{Name: "split_config.arm64_v8a.apk"}}}); err != nil {
		t.Errorf("good name: %v", err)
	}
}

func TestOpenForwardsHeadersAndHidesURLs(t *testing.T) {
	srv, seen := cdn(t, map[string]string{"/b": "BASE"})
	f := file(srv, "base.apk", "/b", "BASE", apk.Base)
	f.Header = http.Header{"Cookie": {"k=v"}}
	bodies, err := Open(context.Background(), srv.Client(), []apk.File{f})
	if err != nil {
		t.Fatal(err)
	}
	CloseAll(bodies)
	if seen["/b"] != "k=v" {
		t.Errorf("cookie = %q", seen["/b"])
	}

	missing := file(srv, "split_x.apk", "/secret-signed-path?token=abc", "X", apk.Split)
	_, err = Open(context.Background(), srv.Client(), []apk.File{f, missing})
	if err == nil || !strings.Contains(err.Error(), "split_x.apk") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v, want file name and status", err)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("error leaks the CDN URL: %v", err)
	}
}

func TestWriteSingleAPK(t *testing.T) {
	srv, _ := cdn(t, map[string]string{"/b": "BASE"})
	rel := &apk.Release{Package: "com.a.b", VersionCode: 1, Files: []apk.File{file(srv, "base.apk", "/b", "BASE", apk.Base)}}
	bodies, err := Open(context.Background(), srv.Client(), rel.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer CloseAll(bodies)
	var buf bytes.Buffer
	if err := Write(&buf, rel, bodies); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "BASE" {
		t.Fatalf("got %q", buf.String())
	}
}

func TestWriteBundleIsStoredZip(t *testing.T) {
	srv, _ := cdn(t, map[string]string{"/b": "BASE", "/s": "SPLIT"})
	rel := &apk.Release{Package: "com.a.b", VersionCode: 1, Files: []apk.File{
		file(srv, "base.apk", "/b", "BASE", apk.Base),
		file(srv, "split_x.apk", "/s", "SPLIT", apk.Split),
	}}
	bodies, err := Open(context.Background(), srv.Client(), rel.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer CloseAll(bodies)
	var buf bytes.Buffer
	if err := Write(&buf, rel, bodies); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"base.apk": "BASE", "split_x.apk": "SPLIT"}
	for _, zf := range zr.File {
		if zf.Method != zip.Store {
			t.Errorf("%s method = %d, want Store", zf.Name, zf.Method)
		}
		rc, _ := zf.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		if want[zf.Name] != string(b) {
			t.Errorf("%s = %q", zf.Name, b)
		}
		delete(want, zf.Name)
	}
	if len(want) != 0 {
		t.Errorf("missing entries %v", want)
	}
}

func TestWriteRejectsChecksumMismatch(t *testing.T) {
	srv, _ := cdn(t, map[string]string{"/b": "TAMPERED"})
	f := file(srv, "base.apk", "/b", "TAMPERED", apk.Base)
	f.SHA256 = sum("ORIGINAL")
	rel := &apk.Release{Package: "com.a.b", VersionCode: 1, Files: []apk.File{f}}
	bodies, err := Open(context.Background(), srv.Client(), rel.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer CloseAll(bodies)
	if err := Write(io.Discard, rel, bodies); !errors.Is(err, ErrChecksum) {
		t.Fatalf("err = %v, want ErrChecksum", err)
	}
}

func TestWriteSkipsChecksumWhenPlayGaveNone(t *testing.T) {
	srv, _ := cdn(t, map[string]string{"/o": "OBB"})
	f := file(srv, "main.1.com.a.b.obb", "/o", "OBB", apk.OBB)
	f.SHA256 = ""
	rel := &apk.Release{Package: "com.a.b", VersionCode: 1, Files: []apk.File{f}}
	bodies, _ := Open(context.Background(), srv.Client(), rel.Files)
	defer CloseAll(bodies)
	if err := Write(io.Discard, rel, bodies); err != nil {
		t.Fatal(err)
	}
}

func TestSaveWritesAtomicallyIntoDir(t *testing.T) {
	srv, _ := cdn(t, map[string]string{"/b": "BASE", "/s": "SPLIT"})
	rel := &apk.Release{Package: "com.a.b", VersionCode: 9, Files: []apk.File{
		file(srv, "base.apk", "/b", "BASE", apk.Base),
		file(srv, "split_x.apk", "/s", "SPLIT", apk.Split),
	}}
	dir := filepath.Join(t.TempDir(), "new", "sub") // created on demand
	saved, err := Save(context.Background(), srv.Client(), rel, dir, SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	path := saved.Path
	if path != filepath.Join(dir, "com.a.b_9.apks") {
		t.Fatalf("path = %q", path)
	}
	if _, err := zip.OpenReader(path); err != nil {
		t.Fatalf("not a zip: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("dir holds %d entries, want only the final file", len(entries))
	}
}

func TestSaveLeavesNothingBehindOnFailure(t *testing.T) {
	srv, _ := cdn(t, map[string]string{"/b": "TAMPERED"})
	f := file(srv, "base.apk", "/b", "TAMPERED", apk.Base)
	f.SHA256 = sum("ORIGINAL")
	rel := &apk.Release{Package: "com.a.b", VersionCode: 1, Files: []apk.File{f}}
	dir := t.TempDir()
	if _, err := Save(context.Background(), srv.Client(), rel, dir, SaveOptions{}); !errors.Is(err, ErrChecksum) {
		t.Fatalf("err = %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("left %d files behind", len(entries))
	}
}
