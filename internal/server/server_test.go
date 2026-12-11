// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/ryptozee/apkd/api"
	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/options"
)

type fakeResolver struct {
	rel    *apk.Release
	err    error
	gotPkg string
	gotOpt apk.Options
	calls  int
}

func (f *fakeResolver) Resolve(_ context.Context, pkg string, opt apk.Options) (*apk.Release, error) {
	f.calls++
	f.gotPkg, f.gotOpt = pkg, opt
	return f.rel, f.err
}

// cdn fakes Play's download CDN: serves path -> body, and records request headers.
func cdn(t *testing.T, files map[string]string, gotHeader *http.Header) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotHeader != nil {
			*gotHeader = r.Header.Clone()
		}
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func release(files ...apk.File) *apk.Release {
	return &apk.Release{
		Package: "com.a.b", Title: "AB", Developer: "Dev",
		VersionName: "1.2.3", VersionCode: 42, MinSDK: 24, Files: files,
	}
}

// ---------- /api/info ----------

func TestInfoReturnsReleaseJSON(t *testing.T) {
	fr := &fakeResolver{rel: release(apk.File{Name: "base.apk", Type: apk.Base, Size: 5, URL: "https://secret.cdn/x"})}
	h := New(fr, http.DefaultClient, Config{})

	rec := get(t, h, "/api/info?url=https://play.google.com/store/apps/details?id%3Dcom.a.b%26hl%3Den")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if fr.gotPkg != "com.a.b" {
		t.Fatalf("resolver got pkg %q", fr.gotPkg)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
	if strings.Contains(rec.Body.String(), "secret.cdn") {
		t.Fatal("CDN URL leaked in info response")
	}
	var got struct {
		apk.Release
		Format   string `json:"format"`
		Download string `json:"download"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Package != "com.a.b" || got.VersionCode != 42 || len(got.Files) != 1 {
		t.Fatalf("unexpected body: %+v", got)
	}
	if got.Format != "apk" {
		t.Fatalf("format = %q, want apk", got.Format)
	}
	if got.Download != "/api/download?url=com.a.b" {
		t.Fatalf("download link = %q", got.Download)
	}
}

func TestInfoFormatIsAPKSWhenSplit(t *testing.T) {
	fr := &fakeResolver{rel: release(
		apk.File{Name: "base.apk", Type: apk.Base},
		apk.File{Name: "split_config.arm64_v8a.apk", Type: apk.Split},
	)}
	rec := get(t, New(fr, http.DefaultClient, Config{}), "/api/info?url=com.a.b")
	var got struct{ Format string }
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Format != "apks" {
		t.Fatalf("format = %q, want apks", got.Format)
	}
}

func TestInfoPassesDeviceOptions(t *testing.T) {
	fr := &fakeResolver{rel: release(apk.File{Name: "base.apk", Type: apk.Base})}
	rec := get(t, New(fr, http.DefaultClient, Config{}), "/api/info?url=com.a.b&abi=armeabi-v7a&sdk=30&dpi=xxhdpi&vc=7")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	want := apk.Options{ABI: "armeabi-v7a", SDK: 30, DPI: "xxhdpi", VersionCode: 7}
	if fr.gotOpt != want {
		t.Fatalf("opts = %+v, want %+v", fr.gotOpt, want)
	}
}

func TestInfoDescribesTargetDevice(t *testing.T) {
	fr := &fakeResolver{rel: release(apk.File{Name: "base.apk", Type: apk.Base})}
	rec := get(t, New(fr, http.DefaultClient, Config{}), "/api/info?url=com.a.b&abi=armeabi-v7a&sdk=30&dpi=xxhdpi")
	var got struct {
		Device *options.Device `json:"device"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Device == nil {
		t.Fatalf("no device object (err %v): %s", err, rec.Body)
	}
	want, _ := options.Target(apk.Options{ABI: "armeabi-v7a", SDK: 30, DPI: "xxhdpi"})
	if !reflect.DeepEqual(*got.Device, want) || got.Device.SDK != 30 || got.Device.Density != 480 {
		t.Fatalf("device = %+v, want %+v", *got.Device, want)
	}
}

// Every field /api/info returns must be described in the OpenAPI Info schema.
func TestOpenAPIInfoSchemaListsEveryField(t *testing.T) {
	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(api.OpenAPI, &spec); err != nil {
		t.Fatal(err)
	}
	fr := &fakeResolver{rel: release(apk.File{Name: "base.apk", Type: apk.Base, Size: 1, SHA256: "ab"})}
	rec := get(t, New(fr, http.DefaultClient, Config{}), "/api/info?url=com.a.b")
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	check := func(schema string, fields map[string]json.RawMessage) {
		props := spec.Components.Schemas[schema].Properties
		for k := range fields {
			if _, ok := props[k]; !ok {
				t.Errorf("schema %s lacks %q", schema, k)
			}
		}
	}
	check("Info", body)
	var dev map[string]json.RawMessage
	if err := json.Unmarshal(body["device"], &dev); err != nil {
		t.Fatalf("device: %v", err)
	}
	check("Device", dev)
}

func TestInfoErrors(t *testing.T) {
	cases := []struct {
		name   string
		query  string
		err    error
		status int
	}{
		{"missing url", "", nil, 400},
		{"bad url", "url=https://evil.com/x", nil, 400},
		{"bad abi", "url=com.a.b&abi=mips", nil, 400},
		{"bad sdk", "url=com.a.b&sdk=abc", nil, 400},
		{"sdk out of range", "url=com.a.b&sdk=3", nil, 400},
		{"bad dpi", "url=com.a.b&dpi=huge", nil, 400},
		{"bad vc", "url=com.a.b&vc=-1", nil, 400},
		{"not found", "url=com.a.b", apk.ErrNotFound, 404},
		{"unavailable", "url=com.a.b", apk.ErrUnavailable, 422},
		{"upstream failure", "url=com.a.b", io.ErrUnexpectedEOF, 502},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fr := &fakeResolver{err: tc.err}
			rec := get(t, New(fr, http.DefaultClient, Config{}), "/api/info?"+tc.query)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.status, rec.Body)
			}
			var e struct{ Error string }
			if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Error == "" {
				t.Fatalf("want JSON {error}, got %s", rec.Body)
			}
			if tc.status == 400 && fr.calls != 0 {
				t.Fatal("resolver must not be called for invalid input")
			}
		})
	}
}

func TestCORSAndMethod(t *testing.T) {
	fr := &fakeResolver{rel: release(apk.File{Name: "base.apk", Type: apk.Base})}
	h := New(fr, http.DefaultClient, Config{})

	rec := get(t, h, "/api/info?url=com.a.b")
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("API must be open to any origin")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/info?url=com.a.b", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

// ---------- /api/download ----------

func TestDownloadSingleAPKStreamsFile(t *testing.T) {
	var hdr http.Header
	c := cdn(t, map[string]string{"/base": "APKBYTES"}, &hdr)
	fr := &fakeResolver{rel: release(apk.File{
		Name: "base.apk", Type: apk.Base, Size: 8, URL: c.URL + "/base",
		Header: http.Header{"Cookie": {"DownloadAuth=xyz"}},
	})}

	rec := get(t, New(fr, c.Client(), Config{}), "/api/download?url=com.a.b")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if rec.Body.String() != "APKBYTES" {
		t.Fatalf("body = %q", rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/vnd.android.package-archive" {
		t.Fatalf("content-type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="com.a.b_42.apk"` {
		t.Fatalf("content-disposition = %q", cd)
	}
	if hdr.Get("Cookie") != "DownloadAuth=xyz" {
		t.Fatalf("CDN auth header not forwarded, got %v", hdr)
	}
}

func TestDownloadSplitsAsAPKSZip(t *testing.T) {
	c := cdn(t, map[string]string{"/b": "BASE", "/s": "SPLIT", "/o": "OBB"}, nil)
	fr := &fakeResolver{rel: release(
		apk.File{Name: "base.apk", Type: apk.Base, URL: c.URL + "/b"},
		apk.File{Name: "split_config.arm64_v8a.apk", Type: apk.Split, URL: c.URL + "/s"},
		apk.File{Name: "main.42.com.a.b.obb", Type: apk.OBB, URL: c.URL + "/o"},
	)}

	rec := get(t, New(fr, c.Client(), Config{}), "/api/download?url=com.a.b")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="com.a.b_42.apks"` {
		t.Fatalf("content-disposition = %q", cd)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("not a zip: %v", err)
	}
	want := map[string]string{
		"base.apk":                   "BASE",
		"split_config.arm64_v8a.apk": "SPLIT",
		"main.42.com.a.b.obb":        "OBB",
	}
	if len(zr.File) != len(want) {
		t.Fatalf("zip has %d entries, want %d", len(zr.File), len(want))
	}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		if want[f.Name] != string(b) {
			t.Fatalf("entry %s = %q, want %q", f.Name, b, want[f.Name])
		}
	}
}

func TestDownloadUpstreamFailureIs502(t *testing.T) {
	c := cdn(t, map[string]string{}, nil) // every path 404s
	fr := &fakeResolver{rel: release(apk.File{Name: "base.apk", Type: apk.Base, URL: c.URL + "/gone"})}
	rec := get(t, New(fr, c.Client(), Config{}), "/api/download?url=com.a.b")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
}

func TestDownloadRejectsUnsafeEntryNames(t *testing.T) {
	c := cdn(t, map[string]string{"/b": "B", "/s": "S"}, nil)
	fr := &fakeResolver{rel: release(
		apk.File{Name: "base.apk", Type: apk.Base, URL: c.URL + "/b"},
		apk.File{Name: "../../evil.apk", Type: apk.Split, URL: c.URL + "/s"},
	)}
	rec := get(t, New(fr, c.Client(), Config{}), "/api/download?url=com.a.b")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 for path-traversal entry name", rec.Code)
	}
}
