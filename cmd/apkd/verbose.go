// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/ryptozee/apkd/internal/download"
)

// stepName names a Google Play request by its path. Unknown paths get a
// fixed label rather than the path itself.
func stepName(path string) string {
	switch path {
	case "/checkin":
		return "check-in"
	case "/fdfe/uploadDeviceConfig":
		return "device config"
	case "/fdfe/getItems":
		return "details"
	case "/fdfe/delivery":
		return "delivery"
	}
	return "google play"
}

// stepLogger is the -v RoundTripper for the Google-facing client. Per
// request it logs the method, step name, status and time to response
// headers. It never logs the host, query string, headers or bodies: they
// carry the GSF id, tokens and cookies.
type stepLogger struct {
	next http.RoundTripper
	now  func() time.Time
	mu   sync.Mutex
	w    io.Writer
}

func (l *stepLogger) RoundTrip(req *http.Request) (*http.Response, error) {
	start := l.now()
	resp, err := l.next.RoundTrip(req)
	took := download.Duration(l.now().Sub(start))
	step := stepName(req.URL.Path)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil {
		// The error is not quoted: dial errors name the host.
		fmt.Fprintf(l.w, "apkd: %-4s %3s %7s  %s: failed\n", req.Method, "---", took, step)
		return nil, err
	}
	fmt.Fprintf(l.w, "apkd: %-4s %3d %7s  %s\n", req.Method, resp.StatusCode, took, step)
	return resp, nil
}

// verboseClient returns a copy of c whose requests are logged to w.
func verboseClient(c *http.Client, w io.Writer, now func() time.Time) *http.Client {
	out := *c
	next := c.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	if now == nil {
		now = time.Now
	}
	out.Transport = &stepLogger{next: next, now: now, w: w}
	return &out
}
