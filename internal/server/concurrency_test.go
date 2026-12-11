// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ryptozee/apkd/internal/apk"
)

// blockingCDN serves /slow only after release is closed (signalling on
// started when a request arrives) and /fast at once.
func blockingCDN(t *testing.T) (srv *httptest.Server, started chan struct{}, release func()) {
	t.Helper()
	started = make(chan struct{}, 16)
	gate := make(chan struct{})
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			started <- struct{}{}
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		io.WriteString(w, "APK")
	}))
	var released bool
	release = func() {
		if !released {
			released = true
			close(gate)
		}
	}
	t.Cleanup(func() { release(); srv.Close() })
	return srv, started, release
}

// pathResolver resolves "com.slow.app" to the CDN's /slow file and anything
// else to /fast.
func pathResolver(cdnURL string) resolverFunc {
	return func(_ context.Context, pkg string, _ apk.Options) (*apk.Release, error) {
		path := "/fast"
		if pkg == "com.slow.app" {
			path = "/slow"
		}
		return release(apk.File{Name: "base.apk", Type: apk.Base, URL: cdnURL + path}), nil
	}
}

// startDownload runs a download from remote in the background and waits
// until it is blocked inside the CDN fetch.
func startDownload(t *testing.T, h http.Handler, remote string, started chan struct{}) chan *httptest.ResponseRecorder {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/download?url=com.slow.app", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		done <- rec
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("download never reached the CDN")
	}
	return done
}

func TestDownloadsPerClientAreCapped(t *testing.T) {
	c, started, release := blockingCDN(t)
	h := New(pathResolver(c.URL), c.Client(), Config{MaxClientDownloads: 1, MaxDownloads: 10})

	first := startDownload(t, h, "198.51.100.1:1", started)

	rec := do(t, h, "/api/download?url=com.fast.app", "198.51.100.1:2")
	wantJSONError(t, rec, http.StatusTooManyRequests)
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 for too many downloads needs Retry-After")
	}
	if rec := do(t, h, "/api/info?url=com.fast.app", "198.51.100.1:3"); rec.Code != http.StatusOK {
		t.Fatalf("/api/info is not a download and must not be capped: %d", rec.Code)
	}
	if rec := do(t, h, "/api/download?url=com.fast.app", "198.51.100.2:1"); rec.Code != http.StatusOK {
		t.Fatalf("another client must not be affected: %d %s", rec.Code, rec.Body)
	}

	release()
	if rec := <-first; rec.Code != http.StatusOK {
		t.Fatalf("first download: %d", rec.Code)
	}
	if rec := do(t, h, "/api/download?url=com.fast.app", "198.51.100.1:2"); rec.Code != http.StatusOK {
		t.Fatalf("slot not released after the download finished: %d", rec.Code)
	}
}

func TestDownloadsServerWideAreCapped(t *testing.T) {
	c, started, release := blockingCDN(t)
	h := New(pathResolver(c.URL), c.Client(), Config{MaxClientDownloads: 5, MaxDownloads: 1})

	first := startDownload(t, h, "198.51.100.1:1", started)

	rec := do(t, h, "/api/download?url=com.fast.app", "198.51.100.2:1")
	wantJSONError(t, rec, http.StatusServiceUnavailable)
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("503 for a busy server needs Retry-After")
	}

	release()
	<-first
	if rec := do(t, h, "/api/download?url=com.fast.app", "198.51.100.2:1"); rec.Code != http.StatusOK {
		t.Fatalf("slot not released: %d", rec.Code)
	}
}

func TestDownloadSlotReleasedOnFailure(t *testing.T) {
	h := New(resolverFunc(func(context.Context, string, apk.Options) (*apk.Release, error) {
		return nil, apk.ErrNotFound
	}), http.DefaultClient, Config{MaxClientDownloads: 1, MaxDownloads: 1})
	for i := 0; i < 3; i++ {
		if rec := do(t, h, "/api/download?url=com.a.b", "198.51.100.1:1"); rec.Code != http.StatusNotFound {
			t.Fatalf("request %d: %d, want 404 each time (slot leaked?)", i, rec.Code)
		}
	}
}

func TestDownloadLimitDefaults(t *testing.T) {
	c := Config{}.withDefaults()
	if c.MaxDownloads != DefaultMaxDownloads || c.MaxClientDownloads != DefaultMaxClientDownloads || c.WriteStall != DefaultWriteStall {
		t.Fatalf("limits = %d, %d, %v", c.MaxDownloads, c.MaxClientDownloads, c.WriteStall)
	}
	if DefaultMaxDownloads <= 0 || DefaultMaxClientDownloads <= 0 || DefaultWriteStall <= 0 {
		t.Fatal("defaults must be positive")
	}
}

// fakeDeadline records write deadlines.
type fakeDeadline struct{ set []time.Time }

func (f *fakeDeadline) SetWriteDeadline(t time.Time) error {
	f.set = append(f.set, t)
	return nil
}

func TestStallWriterRenewsDeadlinePerWrite(t *testing.T) {
	clk := newClock()
	var fd fakeDeadline
	var out strings.Builder
	sw := &stallWriter{w: &out, dl: &fd, d: time.Minute, now: clk.Now}

	io.WriteString(sw, "a")
	clk.Advance(50 * time.Second)
	io.WriteString(sw, "b")
	sw.clear()

	start := newClock().Now()
	want := []time.Time{start.Add(time.Minute), start.Add(50*time.Second + time.Minute), {}}
	if len(fd.set) != len(want) {
		t.Fatalf("deadlines = %v, want %v", fd.set, want)
	}
	for i := range want {
		if !fd.set[i].Equal(want[i]) {
			t.Fatalf("deadline %d = %v, want %v", i, fd.set[i], want[i])
		}
	}
	if out.String() != "ab" {
		t.Fatalf("wrote %q", out.String())
	}
}

// A client that stops reading must not hold a download open forever. This
// test needs real sockets: the stall is the kernel's send buffer filling.
func TestDownloadAbortsClientThatStopsReading(t *testing.T) {
	cdnClosed := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(cdnClosed)
		chunk := make([]byte, 64<<10)
		for i := 0; i < 4096; i++ { // up to 256 MiB, far beyond socket buffers
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer up.Close()
	fr := &fakeResolver{rel: release(apk.File{Name: "base.apk", Type: apk.Base, URL: up.URL + "/b"})}
	var logs lockedBuffer
	h := New(fr, up.Client(), Config{WriteStall: 200 * time.Millisecond, Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	front := httptest.NewServer(h)
	defer front.Close()

	resp, err := http.Get(front.URL + "/api/download?url=com.a.b")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() // never read

	select {
	case <-cdnClosed:
	case <-time.After(10 * time.Second):
		t.Fatal("download still running 10s after the client stopped reading")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), `"aborted"`) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(strings.SplitN(logs.String(), "\n", 2)[0]), &line); err != nil {
		t.Fatalf("no log line: %v", err)
	}
	if line["aborted"] != "client stalled" {
		t.Fatalf("aborted = %v, want \"client stalled\"", line["aborted"])
	}
}
