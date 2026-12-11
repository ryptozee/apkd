// SPDX-License-Identifier: GPL-3.0-or-later

package gplay

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/auth"
)

// DefaultBaseURL is the anonymous lane's host.
const DefaultBaseURL = "https://play.googleapis.com"

// legacyHost is sent as Host on check-in and uploadDeviceConfig, as Play's
// client does, even though the request goes to play.googleapis.com.
const legacyHost = "android.clients.google.com"

const defaultLocale = "en-US"

// maxResponse caps how much of a Play response is read.
const maxResponse = 16 << 20

// Option configures a Registrar or Client.
type Option func(*config)

type config struct {
	base string
	now  func() time.Time
	uuid func() string
}

// WithBaseURL points requests at another host (tests). Default DefaultBaseURL.
func WithBaseURL(u string) Option {
	return func(c *config) { c.base = strings.TrimRight(u, "/") }
}

// WithClock sets the clock used for check-in and x-ps-rh timestamps.
func WithClock(now func() time.Time) Option { return func(c *config) { c.now = now } }

// WithUUID sets the per-request UUID source of x-ps-rh.
func WithUUID(f func() string) Option { return func(c *config) { c.uuid = f } }

func newConfig(opts []Option) config {
	c := config{base: DefaultBaseURL}
	for _, o := range opts {
		o(&c)
	}
	if c.now == nil {
		c.now = time.Now
	}
	return c
}

// transport sends protobuf requests and maps HTTP failures.
type transport struct {
	client *http.Client
	base   string
}

func newTransport(c *http.Client, base string) transport {
	if c == nil {
		c = http.DefaultClient
	}
	return transport{client: c, base: base}
}

// HTTPError is a non-2xx answer from Play. 401/403 wrap auth.ErrUnauthorized
// and 429 wraps auth.ErrRateLimited.
type HTTPError struct {
	Op     string // e.g. "getItems"
	Status int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("play %s: HTTP %d", e.Op, e.Status)
}

func (e *HTTPError) Unwrap() error {
	switch e.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return auth.ErrUnauthorized
	case http.StatusTooManyRequests:
		return auth.ErrRateLimited
	}
	return nil
}

type request struct {
	op     string
	method string
	path   string // may include a query
	host   string // Host override; "" keeps the URL's host
	header http.Header
	body   []byte
}

// do sends r and returns the response body of a 2xx answer.
func (t transport) do(ctx context.Context, r request) ([]byte, error) {
	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, t.base+r.path, body)
	if err != nil {
		return nil, fmt.Errorf("play %s: %w", r.op, err)
	}
	for k, v := range r.header {
		req.Header[k] = v
	}
	if r.host != "" {
		req.Host = r.host
	}
	resp, err := t.client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("play %s: %w", r.op, ctxErr)
		}
		return nil, fmt.Errorf("play %s: request failed: %w", r.op, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, &HTTPError{Op: r.op, Status: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, fmt.Errorf("play %s: reading response: %w", r.op, err)
	}
	if len(data) > maxResponse {
		return nil, fmt.Errorf("play %s: response too large", r.op)
	}
	return data, nil
}

// call sends r and unmarshals a 2xx answer into out.
func (t transport) call(ctx context.Context, r request, out proto.Message) error {
	data, err := t.do(ctx, r)
	if err != nil {
		return err
	}
	if err := proto.Unmarshal(data, out); err != nil {
		return fmt.Errorf("play %s: malformed response: %v", r.op, err)
	}
	return nil
}
