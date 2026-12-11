// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// ServerTimeouts bound how long the HTTP server waits on clients. There is
// deliberately no total write timeout: downloads stream large files. Instead
// each write of a download has its own deadline (Config.WriteStall).
type ServerTimeouts struct {
	ReadHeader time.Duration // default 10s
	Read       time.Duration // whole request incl. body; default 30s
	Idle       time.Duration // keep-alive idle; default 120s
}

// NewHTTPServer returns an http.Server for h with the given timeouts.
func NewHTTPServer(addr string, h http.Handler, t ServerTimeouts) *http.Server {
	if t.ReadHeader <= 0 {
		t.ReadHeader = 10 * time.Second
	}
	if t.Read <= 0 {
		t.Read = 30 * time.Second
	}
	if t.Idle <= 0 {
		t.Idle = 120 * time.Second
	}
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: t.ReadHeader,
		ReadTimeout:       t.Read,
		IdleTimeout:       t.Idle,
		MaxHeaderBytes:    64 << 10,
	}
}

// ClientTimeouts configure an outbound client. Zero means "no limit" for
// Total and IdleRead and a default for the rest.
type ClientTimeouts struct {
	Dial           time.Duration // TCP connect; default 10s
	TLSHandshake   time.Duration // default 10s
	ResponseHeader time.Duration // wait for response headers; default 30s
	IdleRead       time.Duration // abort a body Read blocked this long; 0 = off
	Total          time.Duration // whole exchange (http.Client.Timeout); 0 = off
}

// ErrStreamStalled is returned by a response body that delivered no data for
// longer than ClientTimeouts.IdleRead.
var ErrStreamStalled = errors.New("upstream stream stalled")

// NewHTTPClient builds an http.Client with the given timeouts. For the Play
// CDN set IdleRead and leave Total zero, so large files can stream for as
// long as they keep moving.
func NewHTTPClient(t ClientTimeouts) *http.Client {
	if t.Dial <= 0 {
		t.Dial = 10 * time.Second
	}
	if t.TLSHandshake <= 0 {
		t.TLSHandshake = 10 * time.Second
	}
	if t.ResponseHeader <= 0 {
		t.ResponseHeader = 30 * time.Second
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: t.Dial, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   t.TLSHandshake,
		ResponseHeaderTimeout: t.ResponseHeader,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	c := &http.Client{Transport: tr, Timeout: t.Total}
	if t.IdleRead > 0 {
		c.Transport = &idleTransport{base: tr, idle: t.IdleRead}
	}
	return c
}

// idleTransport wraps response bodies so a Read that blocks longer than idle
// cancels the request.
type idleTransport struct {
	base http.RoundTripper
	idle time.Duration
}

func (t *idleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	resp, err := t.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel(nil)
		return nil, err
	}
	resp.Body = &idleReader{rc: resp.Body, idle: t.idle, cancel: cancel, afterFunc: realAfterFunc}
	return resp, nil
}

type stopper interface{ Stop() bool }

func realAfterFunc(d time.Duration, f func()) stopper { return time.AfterFunc(d, f) }

// idleReader times each Read individually: the timer runs only while a Read
// is blocked, never between Reads. A body that is opened early but read later
// (another split streams first), or a slow downstream client, is not a stall.
type idleReader struct {
	rc        io.ReadCloser
	idle      time.Duration
	cancel    context.CancelCauseFunc
	afterFunc func(time.Duration, func()) stopper
}

func (r *idleReader) Read(p []byte) (int, error) {
	fired := make(chan struct{})
	t := r.afterFunc(r.idle, func() {
		close(fired)
		r.cancel(ErrStreamStalled)
	})
	n, err := r.rc.Read(p)
	if !t.Stop() && err != nil {
		select {
		case <-fired:
			return n, fmt.Errorf("%w: no data for %v", ErrStreamStalled, r.idle)
		default:
		}
	}
	return n, err
}

func (r *idleReader) Close() error {
	r.cancel(nil)
	return r.rc.Close()
}
