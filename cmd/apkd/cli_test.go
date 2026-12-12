// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/apksig/apksigtest"
	"github.com/ryptozee/apkd/internal/download"
	"github.com/ryptozee/apkd/internal/options"
)

type fakeResolver struct {
	rel *apk.Release
	err error
	pkg string
	opt apk.Options
}

func (f *fakeResolver) Resolve(_ context.Context, pkg string, opt apk.Options) (*apk.Release, error) {
	f.pkg, f.opt = pkg, opt
	return f.rel, f.err
}

var testTime = time.Date(2026, 12, 10, 9, 30, 15, 0, time.UTC)

func fixedNow() time.Time { return testTime }

func TestParseConfigDownloadMode(t *testing.T) {
	c, err := parseConfig([]string{"-download", "https://play.google.com/store/apps/details?id=com.a.b", "-dir", "/tmp/x"}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.download != "https://play.google.com/store/apps/details?id=com.a.b" || c.dir != "/tmp/x" {
		t.Fatalf("download=%q dir=%q", c.download, c.dir)
	}
	c, err = parseConfig([]string{"-download", "com.a.b"}, env(nil))
	if err != nil || c.dir != "." {
		t.Fatalf("default dir = %q, err %v", c.dir, err)
	}
	if _, err := parseConfig([]string{"-dir", "/tmp/x"}, env(nil)); err == nil {
		t.Fatal("-dir without -download should be an error")
	}
}

func TestParseConfigDeviceFlags(t *testing.T) {
	c, err := parseConfig([]string{"-download", "com.a.b", "-abi", "x86_64", "-sdk", "30", "-dpi", "hdpi", "-vc", "5", "-v"}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if want := (apk.Options{ABI: "x86_64", SDK: 30, DPI: "hdpi", VersionCode: 5}); c.opt != want {
		t.Fatalf("opt = %+v, want %+v", c.opt, want)
	}
	if !c.verbose {
		t.Fatal("-v not set")
	}
	for _, flag := range [][]string{{"-abi", "x86"}, {"-sdk", "30"}, {"-dpi", "hdpi"}, {"-vc", "3"}, {"-v"}} {
		_, err := parseConfig(flag, env(nil))
		if err == nil || !strings.Contains(err.Error(), "-download") {
			t.Errorf("%v without -download: err = %v", flag, err)
		}
	}
	bad := map[string]string{
		"-abi": "mips", "-sdk": "19", "-dpi": "huge", "-vc": "0",
	}
	for f, v := range bad {
		_, err := parseConfig([]string{"-download", "com.a.b", f, v}, env(nil))
		var oe *options.Error
		if !errors.As(err, &oe) || !strings.HasPrefix(err.Error(), f+": must be") {
			t.Errorf("%s %s: err = %v", f, v, err)
		}
	}
}

// cdnServer serves body at any path and records nothing.
func cdnServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
	t.Cleanup(srv.Close)
	return srv
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestDownloadCommandSavesIntoDir(t *testing.T) {
	body := "APKBYTES"
	cdn := cdnServer(t, body)
	r := &fakeResolver{rel: &apk.Release{Package: "com.a.b", Title: "AB", VersionName: "1.0", VersionCode: 3,
		Files: []apk.File{{Name: "base.apk", Type: apk.Base, Size: int64(len(body)), SHA256: sha(body), URL: cdn.URL + "/x"}}}}

	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	job := downloadJob{link: "https://play.google.com/store/apps/details?id=com.a.b&hl=en", dir: dir, now: fixedNow}
	if err := downloadCommand(context.Background(), r, cdn.Client(), job, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if r.pkg != "com.a.b" {
		t.Fatalf("resolved %q", r.pkg)
	}
	want := filepath.Join(dir, "com.a.b_3.apk")
	if stdout.String() != want+"\n" {
		t.Fatalf("stdout = %q, want only the saved path", stdout.String())
	}
	if b, _ := os.ReadFile(want); string(b) != body {
		t.Fatalf("file = %q", b)
	}
	if !strings.Contains(stderr.String(), "AB") || !strings.Contains(stderr.String(), "1.0") {
		t.Fatalf("stderr should describe the app: %q", stderr.String())
	}
	raw, err := os.ReadFile(want + ".json")
	if err != nil {
		t.Fatalf("no manifest for a single APK: %v", err)
	}
	var m download.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	wantFile := download.FileSum{Name: "base.apk", Type: apk.Base, Size: int64(len(body)), SHA256: sha(body)}
	if m.Format != "apk" || len(m.Files) != 1 || m.Files[0] != wantFile {
		t.Fatalf("single-APK manifest: format %q, files %+v", m.Format, m.Files)
	}
}

func TestDownloadCommandPassesOptionsAndWritesManifest(t *testing.T) {
	cdn := cdnServer(t, "BYTES")
	r := &fakeResolver{rel: &apk.Release{Package: "com.a.b", Title: "AB", Developer: "Dev", VersionName: "2.0", VersionCode: 958,
		Files: []apk.File{
			{Name: "base.apk", Type: apk.Base, SHA256: sha("BYTES"), URL: cdn.URL + "/b?token=signed", Header: http.Header{"Cookie": {"k=cookie-v"}}},
			{Name: "split_config.x86_64.apk", Type: apk.Split, URL: cdn.URL + "/s"},
		}}}
	opt := apk.Options{ABI: "x86_64", SDK: 30, DPI: "hdpi"}
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	job := downloadJob{link: "com.a.b", dir: dir, opt: opt, version: "v9.9.9", now: fixedNow}
	if err := downloadCommand(context.Background(), r, cdn.Client(), job, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if r.opt != opt {
		t.Fatalf("resolver got %+v, want %+v", r.opt, opt)
	}
	path := filepath.Join(dir, "com.a.b_958.apks")
	if stdout.String() != path+"\n" {
		t.Fatalf("stdout = %q", stdout.String())
	}
	raw, err := os.ReadFile(path + ".json")
	if err != nil {
		t.Fatalf("no manifest: %v", err)
	}
	if !strings.Contains(stderr.String(), path+".json") {
		t.Errorf("stderr should name the manifest: %q", stderr.String())
	}
	var m download.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	dev, _ := options.Target(opt)
	if m.Package != "com.a.b" || m.VersionCode != 958 || m.VersionName != "2.0" || m.Title != "AB" || m.Developer != "Dev" ||
		m.Format != "apks" || m.APKdVersion != "v9.9.9" || m.DownloadedAt != "2026-12-10T09:30:15Z" || m.ManifestVersion != 1 {
		t.Fatalf("manifest = %+v", m)
	}
	if m.Device.Profile != dev.Profile || m.Device.SDK != 30 || m.Device.Density != 240 || m.Device.ABI[0] != "x86_64" {
		t.Fatalf("device = %+v, want %+v", m.Device, dev)
	}
	wantFiles := []download.FileSum{
		{Name: "base.apk", Type: apk.Base, Size: 5, SHA256: sha("BYTES")},
		{Name: "split_config.x86_64.apk", Type: apk.Split, Size: 5, SHA256: sha("BYTES")},
	}
	if len(m.Files) != 2 || m.Files[0] != wantFiles[0] || m.Files[1] != wantFiles[1] {
		t.Fatalf("files = %+v", m.Files)
	}
	for _, s := range []string{"token", "cookie-v", "127.0.0.1"} {
		if strings.Contains(string(raw), s) {
			t.Errorf("manifest leaks %q", s)
		}
	}
}

func TestDownloadCommandNoManifestWhenVerificationFails(t *testing.T) {
	cdn := cdnServer(t, "TAMPERED")
	r := &fakeResolver{rel: &apk.Release{Package: "com.a.b", VersionCode: 1,
		Files: []apk.File{{Name: "base.apk", Type: apk.Base, SHA256: sha("ORIGINAL"), URL: cdn.URL + "/b"}}}}
	dir := t.TempDir()
	err := downloadCommand(context.Background(), r, cdn.Client(), downloadJob{link: "com.a.b", dir: dir, now: fixedNow}, io.Discard, io.Discard)
	if !errors.Is(err, download.ErrChecksum) {
		t.Fatalf("err = %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left %d entries behind", len(entries))
	}
}

func TestDownloadCommandErrors(t *testing.T) {
	ctx := context.Background()
	job := downloadJob{link: "https://example.com/nope", dir: t.TempDir(), now: fixedNow}
	if err := downloadCommand(ctx, &fakeResolver{}, nil, job, io.Discard, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "Google Play") {
		t.Fatalf("bad link err = %v", err)
	}
	job.link = "com.a.b"
	err := downloadCommand(ctx, &fakeResolver{err: apk.ErrNotFound}, nil, job, io.Discard, io.Discard)
	if !errors.Is(err, apk.ErrNotFound) {
		t.Fatalf("not found err = %v", err)
	}
}

// Resolver errors usually name the package already; the CLI adds it only
// when they do not, so it appears exactly once either way.
func TestDownloadCommandNamesPackageOnce(t *testing.T) {
	ctx := context.Background()
	job := downloadJob{link: "com.a.b", dir: t.TempDir(), now: fixedNow}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"error names it", fmt.Errorf("%w: com.a.b", apk.ErrNotFound), "app not found on Google Play: com.a.b"},
		{"error does not", errors.New("play getItems: HTTP 500"), "com.a.b: play getItems: HTTP 500"},
	} {
		err := downloadCommand(ctx, &fakeResolver{err: tc.err}, nil, job, io.Discard, io.Discard)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: error chain lost: %v", tc.name, err)
		}
	}
}

// multiCDN serves path -> body.
func multiCDN(t *testing.T, files map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, files[r.URL.Path])
	}))
	t.Cleanup(srv.Close)
	return srv
}

func signedRelease(cdn *httptest.Server, base, split string) *apk.Release {
	return &apk.Release{Package: "com.a.b", Title: "AB", VersionCode: 3, Files: []apk.File{
		{Name: "base.apk", Type: apk.Base, Size: int64(len(base)), SHA256: sha(base), URL: cdn.URL + "/base"},
		{Name: "split_config.x86_64.apk", Type: apk.Split, Size: int64(len(split)), SHA256: sha(split), URL: cdn.URL + "/split"},
	}}
}

func TestDownloadCommandReportsSigner(t *testing.T) {
	c := apksigtest.Cert(t, "Example Dev")
	base, split := string(apksigtest.Signed(t, apksigtest.IDV3, c)), string(apksigtest.Signed(t, apksigtest.IDV2, c))
	cdn := multiCDN(t, map[string]string{"/base": base, "/split": split})
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	job := downloadJob{link: "com.a.b", dir: dir, now: fixedNow}
	if err := downloadCommand(context.Background(), &fakeResolver{rel: signedRelease(cdn, base, split)}, cdn.Client(), job, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	want := "signed by: CN=Example Dev,O=Example Org (v3), certificate SHA-256 " + apksigtest.Digest(c)
	if !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr lacks %q:\n%s", want, stderr.String())
	}
	raw, err := os.ReadFile(filepath.Join(dir, "com.a.b_3.apks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m download.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Signer == nil || m.Signer.Certificates[0].SHA256 != apksigtest.Digest(c) {
		t.Fatalf("manifest signer = %+v", m.Signer)
	}
}

func TestDownloadCommandFailsWhenSplitsAreSignedDifferently(t *testing.T) {
	base := string(apksigtest.Signed(t, apksigtest.IDV3, apksigtest.Cert(t, "Real Dev")))
	split := string(apksigtest.Signed(t, apksigtest.IDV3, apksigtest.Cert(t, "Someone Else")))
	cdn := multiCDN(t, map[string]string{"/base": base, "/split": split})
	dir := t.TempDir()
	var stdout bytes.Buffer
	job := downloadJob{link: "com.a.b", dir: dir, now: fixedNow}
	err := downloadCommand(context.Background(), &fakeResolver{rel: signedRelease(cdn, base, split)}, cdn.Client(), job, &stdout, io.Discard)
	if !errors.Is(err, download.ErrSignerMismatch) {
		t.Fatalf("err = %v, want ErrSignerMismatch", err)
	}
	path := filepath.Join(dir, "com.a.b_3.apks")
	if stdout.String() != path+"\n" {
		t.Fatalf("the download is kept and its path printed; stdout = %q", stdout.String())
	}
	if _, err := os.Stat(path + ".json"); err != nil {
		t.Fatalf("the manifest records the per-file signers even then: %v", err)
	}
}

func TestDownloadCommandNotesMissingSigner(t *testing.T) {
	body := "APKBYTES" // no signing block
	cdn := cdnServer(t, body)
	r := &fakeResolver{rel: &apk.Release{Package: "com.a.b", VersionCode: 3,
		Files: []apk.File{{Name: "base.apk", Type: apk.Base, Size: int64(len(body)), SHA256: sha(body), URL: cdn.URL + "/x"}}}}
	var stderr bytes.Buffer
	job := downloadJob{link: "com.a.b", dir: t.TempDir(), now: fixedNow}
	if err := downloadCommand(context.Background(), r, cdn.Client(), job, io.Discard, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "signed by: unknown (no v2/v3 signing block)") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

// Text from Play and from inside APKs is printed to a terminal, so control
// characters (escape sequences could rewrite the screen) are replaced.
func TestPrintableStripsControlCharacters(t *testing.T) {
	for in, want := range map[string]string{
		"GitHub":                        "GitHub",
		"Évian Café 日本":                 "Évian Café 日本",
		"evil\x1b[2Jtitle":              "evil?[2Jtitle",
		"line\nbreak\ttab\x00nul\u009b": "line?break?tab?nul?",
	} {
		if got := printable(in); got != want {
			t.Errorf("printable(%q) = %q, want %q", in, got, want)
		}
	}
}
