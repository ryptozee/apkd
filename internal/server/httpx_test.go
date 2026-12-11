// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ryptozee/apkd/internal/apk"
)

// stallUntilDone blocks a test handler until the client gives up or the test ends.
func stallUntilDone(t *testing.T) (stall func(r *http.Request), release func()) {
	done := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(done) }) }
	t.Cleanup(release)
	return func(r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}, release
}

func TestNewHTTPServerTimeouts(t *testing.T) {
	st := ServerTimeouts{ReadHeader: 1 * time.Second, Read: 2 * time.Second, Idle: 3 * time.Second}
	srv := NewHTTPServer("127.0.0.1:0", http.NotFoundHandler(), st)
	if srv.ReadHeaderTimeout != st.ReadHeader || srv.ReadTimeout != st.Read || srv.IdleTimeout != st.Idle {
		t.Fatalf("timeouts not applied: %+v", srv)
	}
	if srv.WriteTimeout != 0 {
		t.Fatal("WriteTimeout must be 0: downloads stream large files")
	}
	d := NewHTTPServer("x", http.NotFoundHandler(), ServerTimeouts{})
	if d.ReadHeaderTimeout <= 0 || d.ReadTimeout <= 0 || d.IdleTimeout <= 0 {
		t.Fatalf("defaults missing: %+v", d)
	}
}

func TestServerDropsSlowHeaderClient(t *testing.T) {
	srv := NewHTTPServer("", http.NotFoundHandler(), ServerTimeouts{ReadHeader: 50 * time.Millisecond})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\n") // never finish the headers
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	_, err = io.ReadAll(conn) // server must hang up (possibly after a 408)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatal("server never closed a slowloris connection")
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("server took too long to drop the connection")
	}
}

func TestClientResponseHeaderTimeout(t *testing.T) {
	stall, _ := stallUntilDone(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stall(r) }))
	defer up.Close()
	c := NewHTTPClient(ClientTimeouts{ResponseHeader: 50 * time.Millisecond})
	_, err := c.Get(up.URL)
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("err = %v, want response header timeout", err)
	}
}

func TestClientTLSHandshakeTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var conns []net.Conn
	var mu sync.Mutex
	go func() { // accept TCP, never speak TLS
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	defer func() {
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
	}()
	c := NewHTTPClient(ClientTimeouts{TLSHandshake: 50 * time.Millisecond})
	_, err = c.Get("https://" + ln.Addr().String() + "/")
	if err == nil || !strings.Contains(err.Error(), "handshake timeout") {
		t.Fatalf("err = %v, want TLS handshake timeout", err)
	}
}

func TestClientTransportSettings(t *testing.T) {
	ct := ClientTimeouts{Dial: 3 * time.Second, TLSHandshake: 4 * time.Second, ResponseHeader: 5 * time.Second, Total: 6 * time.Second}
	c := NewHTTPClient(ct)
	if c.Timeout != ct.Total {
		t.Fatalf("Timeout = %v", c.Timeout)
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport %T", c.Transport)
	}
	if tr.TLSHandshakeTimeout != ct.TLSHandshake || tr.ResponseHeaderTimeout != ct.ResponseHeader || tr.DialContext == nil {
		t.Fatalf("transport timeouts not applied")
	}
	if tr.Proxy == nil {
		t.Fatal("transport should honour proxy environment")
	}
}

func TestClientIdleReadAbortsStalledStream(t *testing.T) {
	stall, _ := stallUntilDone(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		io.WriteString(w, "partial")
		w.(http.Flusher).Flush()
		stall(r)
	}))
	defer up.Close()

	c := NewHTTPClient(ClientTimeouts{IdleRead: 100 * time.Millisecond})
	resp, err := c.Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	start := time.Now()
	b, err := io.ReadAll(resp.Body)
	if !errors.Is(err, ErrStreamStalled) {
		t.Fatalf("err = %v, want ErrStreamStalled", err)
	}
	if string(b) != "partial" {
		t.Fatalf("got %q", b)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("stall not aborted promptly")
	}
}

func TestClientIdleReadNoTotalCap(t *testing.T) {
	// A slow-but-steady stream must finish even though it takes longer than IdleRead in total.
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 5; i++ {
			io.WriteString(w, "x")
			w.(http.Flusher).Flush()
			time.Sleep(30 * time.Millisecond) // the upstream is slow; the logic under test is not sleeping
		}
	}))
	defer up.Close()
	c := NewHTTPClient(ClientTimeouts{IdleRead: 100 * time.Millisecond})
	resp, err := c.Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if b, err := io.ReadAll(resp.Body); err != nil || string(b) != "xxxxx" {
		t.Fatalf("got %q, %v", b, err)
	}
}

// fakeTimers records timers the idle reader arms so tests can fire them by hand.
type fakeTimers struct {
	mu     sync.Mutex
	active []*fakeTimer
	armed  int
}

type fakeTimer struct {
	f       func()
	stopped bool
}

func (t *fakeTimer) Stop() bool {
	was := !t.stopped
	t.stopped = true
	return was
}

func (ft *fakeTimers) afterFunc(_ time.Duration, f func()) stopper {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	ft.armed++
	t := &fakeTimer{f: f}
	ft.active = append(ft.active, t)
	return t
}

func (ft *fakeTimers) pending() int {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	n := 0
	for _, t := range ft.active {
		if !t.stopped {
			n++
		}
	}
	return n
}

type chunkReader struct {
	chunks []string
	onRead func()
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if c.onRead != nil {
		c.onRead()
	}
	if len(c.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.chunks[0])
	c.chunks = c.chunks[1:]
	return n, nil
}

func (c *chunkReader) Close() error { return nil }

func TestIdleReaderTimesOnlyInsideRead(t *testing.T) {
	ft := &fakeTimers{}
	var pendingDuringRead []int
	src := &chunkReader{chunks: []string{"a", "b", "c"}}
	src.onRead = func() { pendingDuringRead = append(pendingDuringRead, ft.pending()) }
	canceled := 0
	r := &idleReader{rc: src, idle: time.Second, cancel: func(error) { canceled++ }, afterFunc: ft.afterFunc}

	buf := make([]byte, 8)
	for i := 0; i < 3; i++ {
		if _, err := r.Read(buf); err != nil {
			t.Fatal(err)
		}
		// Between reads (e.g. while io.Copy blocks on a slow client, or while
		// another split streams first) no timer may be running.
		if ft.pending() != 0 {
			t.Fatalf("timer left armed between reads")
		}
	}
	for i, n := range pendingDuringRead {
		if n != 1 {
			t.Fatalf("read %d: %d timers armed during Read, want 1", i, n)
		}
	}
	if canceled != 0 {
		t.Fatal("cancelled without a stall")
	}
	r.Close()
	if canceled != 1 {
		t.Fatal("Close must release the request context")
	}
}

func TestIdleReaderFiredTimerYieldsStalled(t *testing.T) {
	ft := &fakeTimers{}
	var cause error
	src := &chunkReader{}
	r := &idleReader{rc: src, idle: time.Second, afterFunc: ft.afterFunc, cancel: func(err error) { cause = err }}
	src.onRead = func() { // the stall: timer fires while Read is blocked
		ft.mu.Lock()
		tm := ft.active[len(ft.active)-1]
		ft.mu.Unlock()
		tm.f()
		tm.stopped = true
	}
	src.chunks = nil
	_, err := r.Read(make([]byte, 1))
	if !errors.Is(err, ErrStreamStalled) || !errors.Is(cause, ErrStreamStalled) {
		t.Fatalf("err=%v cause=%v, want ErrStreamStalled", err, cause)
	}
}

func TestDownloadAbortsStalledCDN(t *testing.T) {
	stall, _ := stallUntilDone(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		io.WriteString(w, "head")
		w.(http.Flusher).Flush()
		stall(r)
	}))
	defer up.Close()
	fr := &fakeResolver{rel: release(apk.File{Name: "base.apk", Type: apk.Base, Size: 100, URL: up.URL + "/b"})}
	h := New(fr, NewHTTPClient(ClientTimeouts{IdleRead: 100 * time.Millisecond}), Config{})

	front := httptest.NewServer(h)
	defer front.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", front.URL+"/api/download?url=com.a.b", nil)
	// The failure may surface before the headers (nothing was flushed yet)
	// or while reading the body; either way the client must see it.
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		defer resp.Body.Close()
		_, err = io.ReadAll(bufio.NewReader(resp.Body))
	}
	if err == nil || ctx.Err() != nil {
		t.Fatalf("want truncated download aborted by idle timeout, got err=%v ctx=%v", err, ctx.Err())
	}
}
