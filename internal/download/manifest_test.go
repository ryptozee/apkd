// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/options"
)

// fakeClock advances by step on every call.
func fakeClock(start time.Time, step time.Duration) func() time.Time {
	t := start
	return func() time.Time {
		now := t
		t = t.Add(step)
		return now
	}
}

func TestFormat(t *testing.T) {
	one := &apk.Release{Files: []apk.File{{Name: "base.apk"}}}
	two := &apk.Release{Files: []apk.File{{Name: "base.apk"}, {Name: "split_x.apk"}}}
	if Format(one) != "apk" || Format(two) != "apks" {
		t.Fatalf("Format = %q / %q", Format(one), Format(two))
	}
}

func TestSaveReportsDigestsOfWrittenBytes(t *testing.T) {
	srv, _ := cdn(t, map[string]string{"/b": "BASE", "/o": "OBBDATA"})
	obb := file(srv, "main.9.com.a.b.obb", "/o", "OBBDATA", apk.OBB)
	obb.SHA256, obb.Size = "", 0 // Play sends neither for OBBs
	rel := &apk.Release{Package: "com.a.b", VersionCode: 9, Files: []apk.File{
		file(srv, "base.apk", "/b", "BASE", apk.Base), obb,
	}}
	saved, err := Save(context.Background(), srv.Client(), rel, t.TempDir(), SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []FileSum{
		{Name: "base.apk", Type: apk.Base, Size: 4, SHA256: sum("BASE")},
		{Name: "main.9.com.a.b.obb", Type: apk.OBB, Size: 7, SHA256: sum("OBBDATA")},
	}
	if len(saved.Files) != len(want) {
		t.Fatalf("files = %+v", saved.Files)
	}
	for i := range want {
		if saved.Files[i] != want[i] {
			t.Errorf("file %d = %+v, want %+v", i, saved.Files[i], want[i])
		}
	}
}

func TestSaveReportsTheSingleAPK(t *testing.T) {
	srv, _ := cdn(t, map[string]string{"/b": "BASE"})
	rel := &apk.Release{Package: "com.a.b", VersionCode: 9, Files: []apk.File{file(srv, "base.apk", "/b", "BASE", apk.Base)}}
	saved, err := Save(context.Background(), srv.Client(), rel, t.TempDir(), SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := FileSum{Name: "base.apk", Type: apk.Base, Size: 4, SHA256: sum("BASE")}
	if len(saved.Files) != 1 || saved.Files[0] != want {
		t.Fatalf("files = %+v, want [%+v]", saved.Files, want)
	}
}

func TestSaveLogsEachCDNFetchWithoutURL(t *testing.T) {
	srv, _ := cdn(t, map[string]string{"/dl/secret-path-token": "BASE", "/dl/split-path-token": "SPLIT"})
	base := file(srv, "base.apk", "/dl/secret-path-token", "BASE", apk.Base)
	base.URL += "?token=signed-query-value"
	base.Header = http.Header{"Cookie": {"AuthCookie=cdn-cookie-value"}}
	rel := &apk.Release{Package: "com.a.b", VersionCode: 9, Files: []apk.File{
		base, file(srv, "split_config.xxhdpi.apk", "/dl/split-path-token", "SPLIT", apk.Split),
	}}
	var log bytes.Buffer
	opts := SaveOptions{Verbose: &log, Now: fakeClock(time.Unix(0, 0), 250*time.Millisecond)}
	if _, err := Save(context.Background(), srv.Client(), rel, t.TempDir(), opts); err != nil {
		t.Fatal(err)
	}
	out := log.String()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("want one line per file, got:\n%s", out)
	}
	for i, want := range []string{"base.apk", "split_config.xxhdpi.apk"} {
		if !strings.Contains(lines[i], want) || !strings.Contains(lines[i], "200") || !strings.Contains(lines[i], "ms") {
			t.Errorf("line %d = %q, want name, status and duration", i, lines[i])
		}
	}
	if !strings.Contains(lines[0], "4 B") || !strings.Contains(lines[1], "5 B") {
		t.Errorf("byte counts missing:\n%s", out)
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	for _, secret := range []string{host, "127.0.0.1", "secret-path-token", "split-path-token", "/dl/", "signed-query-value", "token=", "cdn-cookie-value", "AuthCookie"} {
		if strings.Contains(out, secret) {
			t.Errorf("verbose output leaks %q:\n%s", secret, out)
		}
	}
}

func TestSaveLogsFailedCDNFetchWithoutURL(t *testing.T) {
	srv, _ := cdn(t, nil) // everything 403
	rel := &apk.Release{Package: "com.a.b", VersionCode: 1, Files: []apk.File{
		file(srv, "base.apk", "/dl/secret-path-token?token=signed", "X", apk.Base),
	}}
	var log bytes.Buffer
	_, err := Save(context.Background(), srv.Client(), rel, t.TempDir(), SaveOptions{Verbose: &log})
	if !errors.Is(err, ErrFetchFailed) {
		t.Fatalf("err = %v", err)
	}
	out := log.String()
	if !strings.Contains(out, "base.apk") || !strings.Contains(out, "403") {
		t.Fatalf("want the file and status logged: %q", out)
	}
	if strings.Contains(out, "secret-path-token") || strings.Contains(out, "127.0.0.1") {
		t.Fatalf("leaks the URL: %q", out)
	}
}

func testManifest() Manifest {
	rel := &apk.Release{Package: "com.a.b", Title: "AB", Developer: "Dev", VersionName: "1.2", VersionCode: 9,
		Files: []apk.File{
			{Name: "base.apk", Type: apk.Base, URL: "https://cdn.example/secret", Header: http.Header{"Cookie": {"c=v"}}},
			{Name: "split_x.apk", Type: apk.Split, URL: "https://cdn.example/secret2"},
		}}
	saved := &Saved{Files: []FileSum{
		{Name: "base.apk", Type: apk.Base, Size: 4, SHA256: sum("BASE")},
		{Name: "split_x.apk", Type: apk.Split, Size: 5, SHA256: sum("SPLIT")},
	}}
	dev := options.Device{Profile: "px_9a", ABI: []string{"arm64-v8a"}, SDK: 35, Density: 420}
	at := time.Date(2026, 12, 10, 9, 30, 0, 123, time.FixedZone("X", 3600))
	return NewManifest(rel, saved, dev, "v0.1.0", at)
}

func TestManifestJSONShapeIsStable(t *testing.T) {
	got, err := json.MarshalIndent(testManifest(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "manifestVersion": 1,
  "package": "com.a.b",
  "versionCode": 9,
  "versionName": "1.2",
  "title": "AB",
  "developer": "Dev",
  "format": "apks",
  "device": {
    "profile": "px_9a",
    "abi": [
      "arm64-v8a"
    ],
    "sdk": 35,
    "density": 420
  },
  "downloadedAt": "2026-12-10T08:30:00Z",
  "apkdVersion": "v0.1.0",
  "files": [
    {
      "name": "base.apk",
      "type": "base",
      "size": 4,
      "sha256": "` + sum("BASE") + `"
    },
    {
      "name": "split_x.apk",
      "type": "split",
      "size": 5,
      "sha256": "` + sum("SPLIT") + `"
    }
  ]
}`
	if string(got) != want {
		t.Fatalf("manifest JSON:\n%s\nwant:\n%s", got, want)
	}
}

func TestWriteManifestIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "com.a.b_9.apks.json")
	if err := WriteManifest(path, testManifest()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var back Manifest
	if err := json.Unmarshal(b, &back); err != nil || back.Package != "com.a.b" || len(back.Files) != 2 {
		t.Fatalf("read back %+v (%v)", back, err)
	}
	if !bytes.HasSuffix(b, []byte("}\n")) {
		t.Errorf("manifest should end with a newline")
	}
	for _, s := range []string{"cdn.example", "secret", "Cookie", "url"} {
		if bytes.Contains(b, []byte(s)) {
			t.Errorf("manifest contains %q", s)
		}
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v", fi.Mode())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("dir holds %d entries, want only the manifest", len(entries))
	}
}
