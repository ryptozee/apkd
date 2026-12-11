// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"

	"github.com/ryptozee/apkd/internal/download"
)

// reqLog collects per-request fields for the access log. Handlers fill in
// what only they know (the parsed package) through the request context.
type reqLog struct {
	pkg     string
	aborted string // fixed reason a streaming response was cut off
}

type reqLogKey struct{}

func setLogPackage(r *http.Request, pkg string) {
	if l, ok := r.Context().Value(reqLogKey{}).(*reqLog); ok {
		l.pkg = pkg
	}
}

// setLogAbort records why a download was aborted mid-stream. Only a fixed
// reason is kept: the underlying error can name CDN hosts and addresses.
func setLogAbort(r *http.Request, err error) {
	l, ok := r.Context().Value(reqLogKey{}).(*reqLog)
	if !ok {
		return
	}
	switch {
	case errors.Is(err, download.ErrChecksum):
		l.aborted = "checksum mismatch"
	case errors.Is(err, os.ErrDeadlineExceeded):
		l.aborted = "client stalled"
	default:
		l.aborted = "stream failed"
	}
}

// logRequests writes one structured line per request. It deliberately logs
// only the path and the parsed package: never the query string (it may hold
// ?key=), headers (API keys, cookies) or upstream errors (GSF ids, tokens).
func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := s.cfg.Now()
		rl := &reqLog{}
		r = r.WithContext(context.WithValue(r.Context(), reqLogKey{}, rl))
		sw := &statusWriter{ResponseWriter: w}
		// Deferred so that a download aborted with http.ErrAbortHandler is
		// still logged before the panic reaches net/http.
		defer func() {
			if sw.status == 0 {
				sw.status = http.StatusOK
			}
			attrs := []slog.Attr{
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.String("package", rl.pkg),
				slog.Int("status", sw.status),
				slog.Int64("bytes", sw.bytes),
				slog.Duration("duration", s.cfg.Now().Sub(start)),
				slog.String("ip", clientIP(r, s.cfg.TrustedProxies)),
			}
			if rl.aborted != "" {
				attrs = append(attrs, slog.String("aborted", rl.aborted))
			}
			s.cfg.Logger.LogAttrs(r.Context(), slog.LevelInfo, "request", attrs...)
		}()
		next.ServeHTTP(sw, r)
	})
}

// statusWriter records the status code and body size of a response.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach Flush and friends.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Flush keeps streaming responses flushable through the wrapper.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
