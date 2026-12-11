// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"
)

// Defaults for Config's download limits.
const (
	DefaultMaxDownloads       = 64               // concurrent downloads, whole server
	DefaultMaxClientDownloads = 4                // concurrent downloads per client
	DefaultWriteStall         = 60 * time.Second // longest a write to a client may block
)

// busyRetryAfter is sent with 429/503 when no download slot is free. A slot
// frees when some download finishes, which cannot be predicted.
const busyRetryAfter = 10 * time.Second

// slots caps concurrent downloads, server-wide and per client. A client is
// whatever the rate limiter counts as one: an IP (IPv6: a /64) or an API key.
type slots struct {
	max, perClient int

	mu       sync.Mutex
	total    int
	byClient map[string]int
}

func newSlots(max, perClient int) *slots {
	return &slots{max: max, perClient: perClient, byClient: map[string]int{}}
}

// acquire takes a slot for client. It returns a release func, or the status
// to answer with: 429 if the client is at its cap, 503 if the server is.
func (s *slots) acquire(client string) (release func(), status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byClient[client] >= s.perClient {
		return nil, http.StatusTooManyRequests
	}
	if s.total >= s.max {
		return nil, http.StatusServiceUnavailable
	}
	s.total++
	s.byClient[client]++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.total--
			if s.byClient[client]--; s.byClient[client] <= 0 {
				delete(s.byClient, client)
			}
		})
	}, 0
}

// clientIDKey carries the client id chosen by gate to the handlers.
type clientIDKey struct{}

func withClientID(r *http.Request, id string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), clientIDKey{}, id))
}

func clientID(r *http.Request) string {
	id, _ := r.Context().Value(clientIDKey{}).(string)
	return id
}

// deadliner is the part of http.ResponseController that stallWriter needs.
type deadliner interface{ SetWriteDeadline(time.Time) error }

// stallWriter gives every Write to the client its own deadline, d from now.
// A client that keeps reading, however slowly, is never cut off; one that
// stops reading makes a Write block until the deadline, which fails it and
// frees the download's slot and its upstream connection.
//
// Deadlines are wall-clock times for the network stack, so in production
// now is time.Now.
type stallWriter struct {
	w   io.Writer
	dl  deadliner
	d   time.Duration
	now func() time.Time
}

func (s *stallWriter) Write(p []byte) (int, error) {
	// Errors mean the writer does not support deadlines (for example
	// httptest.ResponseRecorder); the write then simply has none.
	_ = s.dl.SetWriteDeadline(s.now().Add(s.d))
	return s.w.Write(p)
}

// clear removes the deadline, so it does not apply to later responses on a
// kept-alive connection.
func (s *stallWriter) clear() { _ = s.dl.SetWriteDeadline(time.Time{}) }
