// SPDX-License-Identifier: GPL-3.0-or-later

package gplay

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/device"
	"github.com/ryptozee/apkd/internal/playpb"
)

var _ auth.Registrar = (*Registrar)(nil)

func mustMarshal(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type recorded struct {
	method, path, host string
	query              map[string][]string
	header             http.Header
	body               []byte
}

// playStub serves queued responses per path and records every request.
type playStub struct {
	t        *testing.T
	srv      *httptest.Server
	handlers map[string]func(w http.ResponseWriter, r *http.Request)
	reqs     []recorded
}

func newStub(t *testing.T) *playStub {
	s := &playStub{t: t, handlers: map[string]func(http.ResponseWriter, *http.Request){}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.reqs = append(s.reqs, recorded{r.Method, r.URL.Path, r.Host, r.URL.Query(), r.Header.Clone(), body})
		h, ok := s.handlers[r.URL.Path]
		if !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		h(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *playStub) respond(path string, status int, body []byte) {
	s.handlers[path] = func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write(body)
	}
}

func checkinOK(t *testing.T) []byte {
	return mustMarshal(t, &playpb.AndroidCheckinResponse{
		AndroidId:                     proto.Uint64(0x3f00000000000abc),
		DeviceCheckinConsistencyToken: proto.String("consistency-token"),
	})
}

func uploadOK(t *testing.T) []byte {
	return mustMarshal(t, &playpb.ResponseWrapper{Payload: &playpb.WrapperPayload{
		UploadDeviceConfigResponse: &playpb.UploadDeviceConfigResponse{UploadDeviceConfigToken: proto.String("config-token")},
	}})
}

func newTestRegistrar(s *playStub) *Registrar {
	return NewRegistrar(s.srv.Client(), WithBaseURL(s.srv.URL), WithClock(fixedClock), WithUUID(fixedUUID))
}

func TestRegisterChecksInAndUploadsDeviceConfig(t *testing.T) {
	stub := newStub(t)
	stub.respond("/checkin", 200, checkinOK(t))
	stub.respond("/fdfe/uploadDeviceConfig", 200, uploadOK(t))

	p := device.Default()
	sess, err := newTestRegistrar(stub).Register(context.Background(), p, "en-US")
	if err != nil {
		t.Fatal(err)
	}

	if sess.GSFID != "3f00000000000abc" || sess.CheckinConsistencyToken != "consistency-token" ||
		sess.DeviceConfigToken != "config-token" || sess.Locale != "en-US" ||
		sess.Profile.Key() != p.Key() || sess.AuthToken != "" || !sess.Expires.IsZero() {
		t.Fatalf("session = %+v", sess)
	}

	if len(stub.reqs) != 2 {
		t.Fatalf("%d requests", len(stub.reqs))
	}

	ci := stub.reqs[0]
	if ci.method != "POST" || ci.path != "/checkin" {
		t.Fatalf("checkin %s %s", ci.method, ci.path)
	}
	if ci.host != "android.clients.google.com" {
		t.Errorf("checkin Host = %q", ci.host)
	}
	for k, want := range map[string]string{
		"User-Agent":   p.PlayUserAgent(),
		"Content-Type": "application/x-protobuffer",
		"App":          "com.google.android.gms",
	} {
		if got := ci.header.Get(k); got != want {
			t.Errorf("checkin %s = %q, want %q", k, got, want)
		}
	}
	if ci.header.Get("Device") != "" {
		t.Error("checkin must not send a device header before a GSF id exists")
	}
	gotReq := &playpb.AndroidCheckinRequest{}
	if err := proto.Unmarshal(ci.body, gotReq); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(gotReq, p.CheckinRequest("en-US", fixedNow)) {
		t.Errorf("checkin body differs from device.CheckinRequest")
	}

	up := stub.reqs[1]
	if up.method != "POST" || up.path != "/fdfe/uploadDeviceConfig" {
		t.Fatalf("upload %s %s", up.method, up.path)
	}
	if up.host != "android.clients.google.com" {
		t.Errorf("upload Host = %q", up.host)
	}
	for k, want := range map[string]string{
		"User-Agent":                             p.PlayUserAgent(),
		"Content-Type":                           "application/x-protobuf",
		"Authorization":                          "Bearer",
		"X-Dfe-Device-Id":                        "3f00000000000abc",
		"Accept-Language":                        "en-US",
		"X-Dfe-Userlanguages":                    "en_US",
		"X-Dfe-Device-Checkin-Consistency-Token": "consistency-token",
		"X-Dfe-Client-Id":                        "am-android-google",
		"X-Dfe-Network-Type":                     "4",
		"X-Dfe-Mccmnc":                           "38",
		"X-Dfe-Request-Params":                   "timeoutMs=4000",
	} {
		if got := strings.TrimSpace(up.header.Get(k)); got != want {
			t.Errorf("upload %s = %q, want %q", k, got, want)
		}
	}
	for _, k := range []string{"X-Dfe-Encoded-Targets", "X-Dfe-Phenotype"} {
		if up.header.Get(k) == "" {
			t.Errorf("upload %s missing", k)
		}
	}
	if up.header.Get("X-Dfe-Device-Config-Token") != "" {
		t.Error("upload must not send a device config token before one exists")
	}
	gotUp := &playpb.UploadDeviceConfigRequest{}
	if err := proto.Unmarshal(up.body, gotUp); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(gotUp.GetDeviceConfiguration(), p.DeviceConfig()) {
		t.Error("upload body differs from device.DeviceConfig")
	}
}

func TestRegisterCarriesRequestedTargeting(t *testing.T) {
	stub := newStub(t)
	stub.respond("/checkin", 200, checkinOK(t))
	stub.respond("/fdfe/uploadDeviceConfig", 200, uploadOK(t))

	p, err := device.Default().With(apk.Options{ABI: "armeabi-v7a", DPI: "xhdpi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newTestRegistrar(stub).Register(context.Background(), p, "en-US"); err != nil {
		t.Fatal(err)
	}
	ci := &playpb.AndroidCheckinRequest{}
	if err := proto.Unmarshal(stub.reqs[0].body, ci); err != nil {
		t.Fatal(err)
	}
	up := &playpb.UploadDeviceConfigRequest{}
	if err := proto.Unmarshal(stub.reqs[1].body, up); err != nil {
		t.Fatal(err)
	}
	for name, cfg := range map[string]*playpb.DeviceConfigurationProto{
		"checkin": ci.GetDeviceConfiguration(),
		"upload":  up.GetDeviceConfiguration(),
	} {
		if got := cfg.GetNativePlatform(); !reflect.DeepEqual(got, []string{"armeabi-v7a", "armeabi"}) {
			t.Errorf("%s native platforms = %v", name, got)
		}
		if got := cfg.GetScreenDensity(); got != 320 {
			t.Errorf("%s screen density = %d", name, got)
		}
	}
	for _, r := range stub.reqs {
		if ua := r.header.Get("User-Agent"); !strings.Contains(ua, "supportedAbis=armeabi-v7a;armeabi)") {
			t.Errorf("%s User-Agent = %q", r.path, ua)
		}
	}
}

func TestRegisterDefaultsLocale(t *testing.T) {
	stub := newStub(t)
	stub.respond("/checkin", 200, checkinOK(t))
	stub.respond("/fdfe/uploadDeviceConfig", 200, uploadOK(t))
	sess, err := newTestRegistrar(stub).Register(context.Background(), device.Default(), "")
	if err != nil {
		t.Fatal(err)
	}
	if sess.Locale != "en-US" {
		t.Fatalf("locale = %q", sess.Locale)
	}
}

func TestRegisterMapsHTTPErrors(t *testing.T) {
	tests := []struct {
		name     string
		checkin  int
		upload   int
		want     error
		requests int
	}{
		{"checkin 429", 429, 200, auth.ErrRateLimited, 1},
		{"checkin 401", 401, 200, auth.ErrUnauthorized, 1},
		{"upload 403", 200, 403, auth.ErrUnauthorized, 2},
		{"upload 429", 200, 429, auth.ErrRateLimited, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := newStub(t)
			ck := checkinOK(t)
			if tt.checkin != 200 {
				ck = nil
			}
			stub.respond("/checkin", tt.checkin, ck)
			up := uploadOK(t)
			if tt.upload != 200 {
				up = nil
			}
			stub.respond("/fdfe/uploadDeviceConfig", tt.upload, up)
			_, err := newTestRegistrar(stub).Register(context.Background(), device.Default(), "en-US")
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if len(stub.reqs) != tt.requests {
				t.Fatalf("%d requests, want %d", len(stub.reqs), tt.requests)
			}
		})
	}
}

func TestRegisterRejectsEmptyAnswers(t *testing.T) {
	t.Run("no android id", func(t *testing.T) {
		stub := newStub(t)
		stub.respond("/checkin", 200, mustMarshal(t, &playpb.AndroidCheckinResponse{}))
		if _, err := newTestRegistrar(stub).Register(context.Background(), device.Default(), "en-US"); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("no config token", func(t *testing.T) {
		stub := newStub(t)
		stub.respond("/checkin", 200, checkinOK(t))
		stub.respond("/fdfe/uploadDeviceConfig", 200, nil)
		if _, err := newTestRegistrar(stub).Register(context.Background(), device.Default(), "en-US"); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("garbage", func(t *testing.T) {
		stub := newStub(t)
		stub.respond("/checkin", 200, []byte{0xff, 0xff, 0xff})
		if _, err := newTestRegistrar(stub).Register(context.Background(), device.Default(), "en-US"); err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestRegisterHonoursContext(t *testing.T) {
	stub := newStub(t)
	stub.respond("/checkin", 200, checkinOK(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newTestRegistrar(stub).Register(ctx, device.Default(), "en-US")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestRegisterErrorsDoNotLeakSecrets(t *testing.T) {
	stub := newStub(t)
	stub.respond("/checkin", 200, checkinOK(t))
	stub.respond("/fdfe/uploadDeviceConfig", 500, []byte("server said consistency-token"))
	_, err := newTestRegistrar(stub).Register(context.Background(), device.Default(), "en-US")
	if err == nil {
		t.Fatal("expected error")
	}
	for _, secret := range []string{"3f00000000000abc", "consistency-token"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaks %q: %v", secret, err)
		}
	}
}
