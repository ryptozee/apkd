// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/gplay"
	"github.com/ryptozee/apkd/internal/playpb"
)

func TestStepName(t *testing.T) {
	cases := map[string]string{
		"/checkin":                 "check-in",
		"/fdfe/uploadDeviceConfig": "device config",
		"/fdfe/getItems":           "details",
		"/fdfe/delivery":           "delivery",
		"/fdfe/somethingElse":      "google play",
		"/secret/path/token":       "google play",
	}
	for path, want := range cases {
		if got := stepName(path); got != want {
			t.Errorf("stepName(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestStepLoggerLogsStatusAndTiming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	var log bytes.Buffer
	clock := tick(time.Unix(0, 0), 125*time.Millisecond)
	c := verboseClient(srv.Client(), &log, clock)
	resp, err := c.Get(srv.URL + "/fdfe/delivery?doc=com.a.b&vc=7")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	got := log.String()
	if !strings.Contains(got, "delivery") || !strings.Contains(got, "GET") || !strings.Contains(got, "429") || !strings.Contains(got, "125ms") {
		t.Fatalf("log = %q", got)
	}
	if strings.Contains(got, "doc=") || strings.Contains(got, "com.a.b") || strings.Contains(got, "127.0.0.1") {
		t.Fatalf("log leaks the query or host: %q", got)
	}

	// A transport failure logs a fixed word, not the dial error (which names the host).
	log.Reset()
	srv.Close()
	if _, err := c.Get(srv.URL + "/checkin"); err == nil {
		t.Fatal("want a connection error")
	}
	if got := log.String(); !strings.Contains(got, "check-in") || !strings.Contains(got, "failed") || strings.Contains(got, "127.0.0.1") {
		t.Fatalf("failure log = %q", got)
	}
}

// tick is a fake clock that advances by step on every reading.
func tick(start time.Time, step time.Duration) func() time.Time {
	var mu sync.Mutex
	t := start
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now := t
		t = t.Add(step)
		return now
	}
}

// Secrets the fake Google Play and CDN hand out or receive. None may reach
// -v output, stdout, or the manifest.
const (
	gsfID            uint64 = 0x3f00000000c0ffee
	consistencyToken        = "consistency-token-SECRET1"
	deviceConfigTok         = "device-config-token-SECRET2"
	googleCookie            = "google-cookie-SECRET3"
	authHeaderValue         = "Bearer auth-header-SECRET4"
	cdnCookie               = "cdn-cookie-SECRET5"
	cdnPath                 = "/dl/by-token/cdn-path-SECRET6"
	cdnQuery                = "token=cdn-query-SECRET7"
)

func marshal(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestVerboseDownloadNeverLeaksSecrets drives a whole -download -v run
// against a fake Google Play and a fake TLS CDN that put tokens, cookies,
// the GSF id and signed URLs in headers, bodies and URLs, then checks that
// none of them appears in what apkd prints or writes.
func TestVerboseDownloadNeverLeaksSecrets(t *testing.T) {
	const base, split = "BASE-APK-BYTES", "SPLIT-APK-BYTES"
	var mu sync.Mutex
	seen := map[string]string{} // what the fakes actually received
	record := func(k, v string) {
		mu.Lock()
		defer mu.Unlock()
		seen[k] = v
	}

	cdn := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record("cdn cookie", r.Header.Get("Cookie"))
		record("cdn query", r.URL.RawQuery)
		w.Header().Set("Set-Cookie", "cdnsession="+cdnCookie)
		switch r.URL.Path {
		case cdnPath + "/base":
			io.WriteString(w, base)
		case cdnPath + "/split":
			io.WriteString(w, split)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdn.Close()

	text := func(s string) *playpb.ItemResponse_Text { return &playpb.ItemResponse_Text{Data: s} }
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "NID="+googleCookie)
		w.Header().Set("Authorization", authHeaderValue)
		w.Header().Set("X-PS-RH", "response-"+consistencyToken)
		switch r.URL.Path {
		case "/checkin":
			w.Write(marshal(t, &playpb.AndroidCheckinResponse{
				AndroidId: proto.Uint64(gsfID), DeviceCheckinConsistencyToken: proto.String(consistencyToken),
			}))
		case "/fdfe/uploadDeviceConfig":
			w.Write(marshal(t, &playpb.ResponseWrapper{Payload: &playpb.WrapperPayload{
				UploadDeviceConfigResponse: &playpb.UploadDeviceConfigResponse{UploadDeviceConfigToken: proto.String(deviceConfigTok)},
			}}))
		case "/fdfe/getItems":
			record("x-ps-rh", r.Header.Get("X-PS-RH"))
			w.Write(marshal(t, &playpb.ItemResponse{Item: []*playpb.ItemResponse_Item{{Metadata: &playpb.ItemResponse_MetadataWrapper{
				PackageName:      text("com.a.b"),
				RegionalMetadata: &playpb.ItemResponse_RegionalMetadata{AppName: text("AB")},
				GenericMetadata: &playpb.ItemResponse_GenericMetadata{
					VersionInfo:  &playpb.ItemResponse_VersionInfo{VersionCode: 958, VersionString: "9.5.8"},
					DeveloperTag: &playpb.ItemResponse_Tag{Name: "Dev"},
				},
			}}}}))
		case "/fdfe/delivery":
			record("delivery query", r.URL.RawQuery)
			w.Write(marshal(t, &playpb.PlayResponse{Payload: &playpb.PlayPayload{DeliveryResponse: &playpb.DeliveryResponse{
				Status: 1,
				AppDelivery: &playpb.AppDelivery{
					DownloadUrl: cdn.URL + cdnPath + "/base?" + cdnQuery,
					Sha256Hash:  sha(base),
					SplitDelivery: []*playpb.SplitDelivery{{
						Name: "config.xxhdpi", DownloadUrl: cdn.URL + cdnPath + "/split?" + cdnQuery, Sha256: sha(split),
					}},
					Cookies:           []*playpb.HttpCookie{{Name: "AuthCookie", Value: cdnCookie}},
					ServedVersionCode: 958,
				},
			}}}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer google.Close()

	cfg, err := parseConfig([]string{"-download", "com.a.b", "-dir", t.TempDir(), "-v"}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	deps := downloadDeps{
		google:  google.Client(),
		cdn:     cdn.Client(),
		play:    []gplay.Option{gplay.WithBaseURL(google.URL)},
		now:     tick(time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC), 40*time.Millisecond),
		version: "v0.0.0-test",
	}
	if err := downloadMode(context.Background(), cfg, deps, &stdout, &stderr); err != nil {
		t.Fatalf("download failed: %v\nstderr:\n%s", err, stderr.String())
	}
	saved := strings.TrimSpace(stdout.String())
	manifest, err := os.ReadFile(saved + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(saved) != "com.a.b_958.apks" {
		t.Fatalf("saved %q", saved)
	}

	// The fakes must really have exchanged the secrets, or the checks below prove nothing.
	psrh := seen["x-ps-rh"]
	if psrh == "" || !strings.Contains(seen["cdn cookie"], cdnCookie) || seen["cdn query"] != cdnQuery || seen["delivery query"] == "" {
		t.Fatalf("fakes did not see the expected traffic: %q", seen)
	}

	log := stderr.String()
	t.Logf("stderr with -v:\n%s", log)
	for _, step := range []string{"check-in", "device config", "details", "delivery", "cdn base.apk", "cdn split_config.xxhdpi.apk"} {
		if !strings.Contains(log, step) {
			t.Errorf("-v output lacks step %q:\n%s", step, log)
		}
	}

	cdnHost := strings.TrimPrefix(cdn.URL, "https://")
	googleHost := strings.TrimPrefix(google.URL, "http://")
	secrets := []string{
		strconv.FormatUint(gsfID, 16), strconv.FormatUint(gsfID, 10),
		consistencyToken, deviceConfigTok, googleCookie, authHeaderValue, "auth-header-SECRET4",
		cdnCookie, "AuthCookie", cdnPath, "cdn-path-SECRET6", cdnQuery, "cdn-query-SECRET7",
		psrh, cdnHost, googleHost, "127.0.0.1", "https://", "http://",
		seen["delivery query"], "doc=", "?",
	}
	for name, out := range map[string]string{"stderr": log, "stdout": stdout.String(), "manifest": string(manifest)} {
		for _, s := range secrets {
			if s != "" && strings.Contains(out, s) {
				t.Errorf("%s leaks %q:\n%s", name, s, out)
			}
		}
	}
}
