// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ryptozee/apkd/internal/apk"
)

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// fetchOverHTTP runs h on a real listener, so an aborted response looks to
// the client exactly as it would in production.
func fetchOverHTTP(t *testing.T, h http.Handler, target string) (*http.Response, []byte, error) {
	t.Helper()
	front := httptest.NewServer(h)
	t.Cleanup(front.Close)
	resp, err := http.Get(front.URL + target)
	if err != nil {
		return &http.Response{}, nil, err // aborted before the headers went out
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp, body, err
}

func TestDownloadChecksumMismatchSingleAPKNeverDeliversFile(t *testing.T) {
	tampered := strings.Repeat("X", 100<<10) // larger than one copy buffer
	c := cdn(t, map[string]string{"/base": tampered}, nil)
	fr := &fakeResolver{rel: release(apk.File{
		Name: "base.apk", Type: apk.Base, Size: int64(len(tampered)), URL: c.URL + "/base",
		SHA256: sha("the genuine file"),
	})}

	_, body, err := fetchOverHTTP(t, New(fr, c.Client(), Config{}), "/api/download?url=com.a.b")

	if err == nil {
		t.Fatalf("client read %d bytes without error; want the transfer aborted", len(body))
	}
	if len(body) >= len(tampered) {
		t.Fatalf("client received all %d bytes of the unverified file", len(body))
	}
}

func TestDownloadChecksumMismatchInBundleAborts(t *testing.T) {
	c := cdn(t, map[string]string{"/base": "BASE", "/split": "TAMPERED"}, nil)
	fr := &fakeResolver{rel: release(
		apk.File{Name: "base.apk", Type: apk.Base, URL: c.URL + "/base", SHA256: sha("BASE")},
		apk.File{Name: "split_config.xxhdpi.apk", Type: apk.Split, URL: c.URL + "/split", SHA256: sha("GENUINE")},
	)}

	_, body, err := fetchOverHTTP(t, New(fr, c.Client(), Config{}), "/api/download?url=com.a.b")

	if err == nil {
		t.Fatalf("client read a %d-byte zip without error; want the transfer aborted", len(body))
	}
}

func TestDownloadVerifiedSingleAPKArrivesWhole(t *testing.T) {
	genuine := strings.Repeat("G", 100<<10)
	c := cdn(t, map[string]string{"/base": genuine}, nil)
	fr := &fakeResolver{rel: release(apk.File{
		Name: "base.apk", Type: apk.Base, Size: int64(len(genuine)), URL: c.URL + "/base",
		SHA256: sha(genuine),
	})}

	resp, body, err := fetchOverHTTP(t, New(fr, c.Client(), Config{}), "/api/download?url=com.a.b")

	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(body, []byte(genuine)) {
		t.Fatalf("status %d, %d bytes, err %v; want the whole verified file", resp.StatusCode, len(body), err)
	}
}

func TestHoldbackWriterWithholdsTailUntilReleased(t *testing.T) {
	var out bytes.Buffer
	hw := newHoldback(&out, 4)
	io.WriteString(hw, "abc")
	io.WriteString(hw, "defgh")
	if out.String() != "abcd" {
		t.Fatalf("before release wrote %q, want %q (last 4 bytes held)", out.String(), "abcd")
	}
	if err := hw.release(); err != nil {
		t.Fatal(err)
	}
	if out.String() != "abcdefgh" {
		t.Fatalf("after release wrote %q", out.String())
	}
}

func TestAbortedDownloadIsLoggedWithFixedReason(t *testing.T) {
	var buf lockedBuffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	c := cdn(t, map[string]string{"/base": "TAMPERED"}, nil)
	fr := &fakeResolver{rel: release(apk.File{
		Name: "base.apk", Type: apk.Base, URL: c.URL + "/base?token=signed-url-token", SHA256: sha("GENUINE"),
	})}

	fetchOverHTTP(t, New(fr, c.Client(), Config{Logger: logger}), "/api/download?url=com.a.b")

	out := buf.String()
	if strings.Contains(out, "signed-url-token") || strings.Contains(out, "127.0.0.1:") {
		t.Fatalf("log carries upstream detail:\n%s", out)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(strings.SplitN(out, "\n", 2)[0]), &line); err != nil {
		t.Fatalf("no JSON log line for the aborted request: %v\n%q", err, out)
	}
	if line["path"] != "/api/download" || line["aborted"] != "checksum mismatch" {
		t.Fatalf("log line = %v; want path /api/download, aborted \"checksum mismatch\"", line)
	}
}

// lockedBuffer is a bytes.Buffer safe to write from server goroutines and
// read from the test.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
