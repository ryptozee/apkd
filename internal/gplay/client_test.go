// SPDX-License-Identifier: GPL-3.0-or-later

package gplay

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/device"
	"github.com/ryptozee/apkd/internal/playpb"
)

var _ apk.Resolver = (*Client)(nil)

// fakeTS is an in-memory auth.TokenSource that records every call.
type fakeTS struct {
	mu       sync.Mutex
	err      error
	profiles []device.Profile
	reports  []error
}

func (f *fakeTS) Session(_ context.Context, p device.Profile) (auth.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.profiles = append(f.profiles, p)
	if f.err != nil {
		return auth.Session{}, f.err
	}
	s := testSession()
	s.Profile = p
	return s, nil
}

func (f *fakeTS) Report(s auth.Session, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s.GSFID != testSession().GSFID {
		panic("report for an unknown session")
	}
	f.reports = append(f.reports, err)
}

func newTestClient(stub *playStub, ts auth.TokenSource) *Client {
	return New(ts, stub.srv.Client(), WithBaseURL(stub.srv.URL), WithClock(fixedClock), WithUUID(fixedUUID))
}

func okStub(t *testing.T) *playStub {
	stub := newStub(t)
	stub.respond("/fdfe/getItems", 200, loadFixture(t, "getitems_com.example.app.pb"))
	stub.respond("/fdfe/delivery", 200, loadFixture(t, "delivery_com.example.app_42.pb"))
	return stub
}

func TestResolveBuildsARelease(t *testing.T) {
	stub := okStub(t)
	ts := &fakeTS{}
	rel, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{})
	if err != nil {
		t.Fatal(err)
	}

	cookie := http.Header{"Cookie": {"AuthCookie=secret-cookie"}}
	want := &apk.Release{
		Package:     "com.example.app",
		Title:       "Example App",
		Developer:   "Example Developer",
		VersionName: "4.2.0",
		VersionCode: 42,
		Files: []apk.File{
			{Name: "base.apk", Type: apk.Base, Size: 1000, SHA256: baseSHA256Hex, URL: "https://play.googleapis.com/download/by-token/download?token=base", Header: cookie},
			{Name: "split_config.arm64_v8a.apk", Type: apk.Split, Size: 200, SHA256: splitSHA256Hex, URL: "https://play.googleapis.com/download/by-token/download?token=abi", Header: cookie},
			{Name: "split_config.xxhdpi.apk", Type: apk.Split, Size: 30, URL: "https://play.googleapis.com/download/by-token/download?token=dpi", Header: cookie},
			{Name: "main.42.com.example.app.obb", Type: apk.OBB, Size: 5000, URL: "https://play.googleapis.com/download/by-token/download?token=main", Header: cookie},
			{Name: "patch.40.com.example.app.obb", Type: apk.OBB, Size: 700, URL: "https://play.googleapis.com/download/by-token/download?token=patch", Header: cookie},
		},
	}
	if !reflect.DeepEqual(rel, want) {
		t.Fatalf("release\n got %+v\nwant %+v", rel, want)
	}
	rel.Files[0].Header.Set("Cookie", "x")
	if rel.Files[1].Header.Get("Cookie") != "AuthCookie=secret-cookie" {
		t.Fatal("files must not share one Header map")
	}

	def := device.Default()
	if len(ts.profiles) != 1 || ts.profiles[0].Key() != def.Key() {
		t.Fatalf("Session profiles = %v", ts.profiles)
	}
	if !reflect.DeepEqual(ts.reports, []error{nil, nil}) {
		t.Fatalf("reports = %v", ts.reports)
	}
}

func TestResolveRequestShapes(t *testing.T) {
	stub := okStub(t)
	ts := &fakeTS{}
	if _, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{}); err != nil {
		t.Fatal(err)
	}
	if len(stub.reqs) != 2 {
		t.Fatalf("%d requests", len(stub.reqs))
	}
	p := device.Default()

	items := stub.reqs[0]
	if items.method != "POST" || items.path != "/fdfe/getItems" {
		t.Fatalf("details %s %s", items.method, items.path)
	}
	del := stub.reqs[1]
	if del.method != "GET" || del.path != "/fdfe/delivery" {
		t.Fatalf("delivery %s %s", del.method, del.path)
	}

	for _, r := range []recorded{items, del} {
		for k, want := range map[string]string{
			"User-Agent":          p.DalvikUserAgent(),
			"Accept-Language":     "en-US",
			"X-Dfe-Userlanguages": "en-US",
		} {
			if got := r.header.Get(k); got != want {
				t.Errorf("%s %s = %q, want %q", r.path, k, got, want)
			}
		}
		rh := decodeRH(t, r.header.Get("X-Ps-Rh"))
		if rh.GetUserAgent().GetAndroidId() != 0x3f00000000000abc || rh.GetUuid().GetUuid() != fixedUUID() {
			t.Errorf("%s x-ps-rh = %v", r.path, rh)
		}
		// Without the device config token Play ignores the uploaded device
		// configuration and targets the catalog entry for the device model.
		if got := r.header.Get("X-Dfe-Device-Config-Token"); got != "config-token" {
			t.Errorf("%s X-DFE-Device-Config-Token = %q", r.path, got)
		}
		for _, k := range []string{"Authorization", "X-Dfe-Device-Id", "X-Dfe-Device-Checkin-Consistency-Token", "Cookie"} {
			if r.header.Get(k) != "" {
				t.Errorf("%s must not send %s on the anonymous lane", r.path, k)
			}
		}
	}

	if got := items.header.Get("X-Dfe-Item-Field-Mask"); got != itemFieldMask() {
		t.Errorf("field mask = %q", got)
	}
	if got := items.header.Get("Content-Type"); got != "application/x-protobuf" {
		t.Errorf("getItems Content-Type = %q", got)
	}
	ir := &playpb.ItemRequest{}
	if err := proto.Unmarshal(items.body, ir); err != nil {
		t.Fatal(err)
	}
	if len(ir.GetItems()) != 1 || ir.GetItems()[0].GetInfo().GetIdentifier().GetId() != "com.example.app" {
		t.Errorf("ItemRequest = %v", ir)
	}

	if del.header.Get("X-Dfe-Item-Field-Mask") != "" {
		t.Error("delivery must not send the item field mask")
	}
	wantQ := map[string][]string{"doc": {"com.example.app"}, "vc": {"42"}, "ot": {"1"}}
	if !reflect.DeepEqual(del.query, wantQ) {
		t.Errorf("delivery query = %v", del.query)
	}
	if len(del.body) != 0 {
		t.Error("delivery GET must have no body")
	}
}

func TestResolveAppliesDeviceOptions(t *testing.T) {
	stub := okStub(t)
	ts := &fakeTS{}
	opt := apk.Options{ABI: "armeabi-v7a", SDK: 30, DPI: "xhdpi"}
	if _, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", opt); err != nil {
		t.Fatal(err)
	}
	want, _ := device.Default().With(opt)
	if len(ts.profiles) != 1 || ts.profiles[0].Key() != want.Key() {
		t.Fatalf("Session profile key = %v, want %v", ts.profiles[0].Key(), want.Key())
	}
	if got := ts.profiles[0].Props; got["Platforms"] != "armeabi-v7a,armeabi" || got["Screen.Density"] != "320" {
		t.Fatalf("Session profile Platforms=%q Screen.Density=%q", got["Platforms"], got["Screen.Density"])
	}
	if ua := stub.reqs[0].header.Get("User-Agent"); !strings.Contains(ua, "Android 30;") {
		t.Errorf("UA = %q", ua)
	}
	// Play picks ABI and density splits from the configuration uploaded
	// under this token; both calls must carry it.
	for _, r := range stub.reqs {
		if got := r.header.Get("X-Dfe-Device-Config-Token"); got != "config-token" {
			t.Errorf("%s X-DFE-Device-Config-Token = %q", r.path, got)
		}
	}
}

func TestResolveRejectsImpossibleOptionsWithoutASession(t *testing.T) {
	stub := newStub(t)
	ts := &fakeTS{}
	_, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{ABI: "arm64-v8a", SDK: 19})
	if !errors.Is(err, apk.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if len(ts.profiles) != 0 || len(stub.reqs) != 0 {
		t.Fatal("no session or request expected")
	}
}

func TestResolveUsesRequestedVersion(t *testing.T) {
	stub := okStub(t)
	ts := &fakeTS{}
	rel, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{VersionCode: 40})
	if err != nil {
		t.Fatal(err)
	}
	if got := stub.reqs[1].query["vc"]; !reflect.DeepEqual(got, []string{"40"}) {
		t.Fatalf("vc = %v", got)
	}
	// The fixture's served_version_code is 42, the latest. Play reports the
	// latest there even when it serves the older build that was asked for,
	// so a pinned version code is kept, and the latest version's name does
	// not describe it.
	if rel.VersionCode != 40 || rel.VersionName != "" {
		t.Fatalf("version %d %q", rel.VersionCode, rel.VersionName)
	}
	if rel.Files[3].Name != "main.40.com.example.app.obb" {
		t.Fatalf("main obb = %q", rel.Files[3].Name)
	}
}

func TestResolveLatestUsesServedVersion(t *testing.T) {
	stub := newStub(t)
	items := itemsFixture()
	items.Item[0].Metadata.GenericMetadata.VersionInfo.VersionCode = 41
	stub.respond("/fdfe/getItems", 200, mustMarshal(t, items))
	stub.respond("/fdfe/delivery", 200, loadFixture(t, "delivery_com.example.app_42.pb"))
	rel, err := newTestClient(stub, &fakeTS{}).Resolve(context.Background(), "com.example.app", apk.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rel.VersionCode != 42 || rel.VersionName != "" {
		t.Fatalf("version %d %q", rel.VersionCode, rel.VersionName)
	}
}

func TestResolveRefusedPinnedVersionIsNotFound(t *testing.T) {
	for _, status := range []int32{2, 9} {
		d := &playpb.PlayResponse{Payload: &playpb.PlayPayload{DeliveryResponse: &playpb.DeliveryResponse{Status: status}}}
		stub := newStub(t)
		stub.respond("/fdfe/getItems", 200, loadFixture(t, "getitems_com.example.app.pb"))
		stub.respond("/fdfe/delivery", 200, mustMarshal(t, d))
		ts := &fakeTS{}
		_, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{VersionCode: 7})
		if !errors.Is(err, apk.ErrNotFound) {
			t.Errorf("status %d: err = %v, want ErrNotFound", status, err)
		}
		if err != nil && !strings.Contains(err.Error(), "version 7") {
			t.Errorf("status %d: error should name the version: %v", status, err)
		}
		if !reflect.DeepEqual(ts.reports, []error{nil, nil}) {
			t.Errorf("status %d: reports = %v", status, ts.reports)
		}
	}
}

func TestResolveOmitsEmptyDeviceConfigToken(t *testing.T) {
	stub := okStub(t)
	ts := tokenlessTS{}
	if _, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, r := range stub.reqs {
		if _, ok := r.header["X-Dfe-Device-Config-Token"]; ok {
			t.Errorf("%s sends an empty X-DFE-Device-Config-Token", r.path)
		}
	}
}

// tokenlessTS hands out sessions without a device config token.
type tokenlessTS struct{}

func (tokenlessTS) Session(_ context.Context, p device.Profile) (auth.Session, error) {
	s := testSession()
	s.Profile = p
	s.DeviceConfigToken = ""
	return s, nil
}

func (tokenlessTS) Report(auth.Session, error) {}

func TestResolveBlanksVersionNameForOlderVersions(t *testing.T) {
	stub := newStub(t)
	stub.respond("/fdfe/getItems", 200, loadFixture(t, "getitems_com.example.app.pb"))
	d := deliveryFixture()
	d.Payload.DeliveryResponse.AppDelivery.ServedVersionCode = 0
	stub.respond("/fdfe/delivery", 200, mustMarshal(t, d))
	rel, err := newTestClient(stub, &fakeTS{}).Resolve(context.Background(), "com.example.app", apk.Options{VersionCode: 40})
	if err != nil {
		t.Fatal(err)
	}
	if rel.VersionCode != 40 || rel.VersionName != "" {
		t.Fatalf("version %d %q", rel.VersionCode, rel.VersionName)
	}
	if rel.Files[3].Name != "main.40.com.example.app.obb" {
		t.Fatalf("main obb = %q", rel.Files[3].Name)
	}
}

func TestResolveDetailsOutcomes(t *testing.T) {
	text := func(s string) *playpb.ItemResponse_Text { return &playpb.ItemResponse_Text{Data: s} }
	paid := itemsFixture()
	paid.Item[0].Metadata.RegionalMetadata.Price.OfferWrapper.Offer[0].Amount.Money.Micros = 990000
	noOffer := itemsFixture()
	noOffer.Item[0].Metadata.RegionalMetadata.Price = nil
	devFallback := itemsFixture()
	devFallback.Item[0].Metadata.GenericMetadata.DeveloperTag = nil
	devInfo := itemsFixture()
	devInfo.Item[0].Metadata.GenericMetadata.DeveloperTag = nil
	devInfo.Item[0].Metadata.GenericMetadata.DeveloperName = nil
	devInfo.Item[0].Metadata.GenericMetadata.DeveloperInfo = &playpb.ItemResponse_DeveloperInfo{
		Metadata: &playpb.ItemResponse_DeveloperInfoMetadata{Name: "Info Name"},
	}
	blankPkg := itemsFixture()
	blankPkg.Item[0].Metadata.PackageName = text("")
	otherPkg := itemsFixture()
	otherPkg.Item[0].Metadata.PackageName = text("com.other")
	noVersion := itemsFixture()
	noVersion.Item[0].Metadata.GenericMetadata.VersionInfo = nil

	tests := []struct {
		name      string
		items     *playpb.ItemResponse
		wantErr   error
		developer string
	}{
		{"no items", &playpb.ItemResponse{}, apk.ErrNotFound, ""},
		{"blank package", blankPkg, apk.ErrNotFound, ""},
		{"other package", otherPkg, apk.ErrNotFound, ""},
		{"paid", paid, apk.ErrUnavailable, ""},
		{"no version for this device", noVersion, apk.ErrUnavailable, ""},
		{"no offer lets delivery decide", noOffer, nil, "Example Developer"},
		{"developer_name fallback", devFallback, nil, "Google Commerce Ltd"},
		{"developer_info fallback", devInfo, nil, "Info Name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := newStub(t)
			stub.respond("/fdfe/getItems", 200, mustMarshal(t, tt.items))
			stub.respond("/fdfe/delivery", 200, loadFixture(t, "delivery_com.example.app_42.pb"))
			ts := &fakeTS{}
			rel, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if len(stub.reqs) != 1 {
					t.Fatalf("delivery must not be called; %d requests", len(stub.reqs))
				}
				if !reflect.DeepEqual(ts.reports, []error{nil}) {
					t.Fatalf("a well-formed answer must report success; reports = %v", ts.reports)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if rel.Developer != tt.developer {
				t.Fatalf("developer = %q", rel.Developer)
			}
		})
	}
}

func TestResolveDeliveryStatuses(t *testing.T) {
	tests := []struct {
		status int32
		want   error
	}{
		{2, apk.ErrUnavailable},
		{3, apk.ErrUnavailable},
		{7, apk.ErrNotFound},
		{9, apk.ErrUnavailable},
	}
	for _, tt := range tests {
		d := &playpb.PlayResponse{Payload: &playpb.PlayPayload{DeliveryResponse: &playpb.DeliveryResponse{Status: tt.status}}}
		stub := newStub(t)
		stub.respond("/fdfe/getItems", 200, loadFixture(t, "getitems_com.example.app.pb"))
		stub.respond("/fdfe/delivery", 200, mustMarshal(t, d))
		ts := &fakeTS{}
		_, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{})
		if !errors.Is(err, tt.want) {
			t.Errorf("status %d: err = %v, want %v", tt.status, err, tt.want)
		}
		if !reflect.DeepEqual(ts.reports, []error{nil, nil}) {
			t.Errorf("status %d: reports = %v", tt.status, ts.reports)
		}
	}
}

func TestResolveRejectsBadDeliveries(t *testing.T) {
	mutate := map[string]func(*playpb.AppDelivery){
		"http base":       func(a *playpb.AppDelivery) { a.DownloadUrl = "http://play.googleapis.com/x" },
		"http split":      func(a *playpb.AppDelivery) { a.SplitDelivery[0].DownloadUrl = "http://cdn/x" },
		"http obb":        func(a *playpb.AppDelivery) { a.ExtraFiles[0].DownloadUrl = "ftp://cdn/x" },
		"no host":         func(a *playpb.AppDelivery) { a.DownloadUrl = "https:///x" },
		"no base url":     func(a *playpb.AppDelivery) { a.DownloadUrl = "" },
		"empty split url": func(a *playpb.AppDelivery) { a.SplitDelivery[1].DownloadUrl = "" },
		"bad hash":        func(a *playpb.AppDelivery) { a.Sha256Hash = "!!!" },
		"short hash":      func(a *playpb.AppDelivery) { a.Sha256Hash = "AAAA" },
	}
	for name, m := range mutate {
		t.Run(name, func(t *testing.T) {
			d := deliveryFixture()
			m(d.Payload.DeliveryResponse.AppDelivery)
			stub := newStub(t)
			stub.respond("/fdfe/getItems", 200, loadFixture(t, "getitems_com.example.app.pb"))
			stub.respond("/fdfe/delivery", 200, mustMarshal(t, d))
			_, err := newTestClient(stub, &fakeTS{}).Resolve(context.Background(), "com.example.app", apk.Options{})
			if err == nil {
				t.Fatal("expected an error")
			}
			if errors.Is(err, apk.ErrNotFound) || errors.Is(err, apk.ErrUnavailable) {
				t.Fatalf("a malformed answer is a Play error, not %v", err)
			}
			if strings.Contains(err.Error(), "secret-cookie") || strings.Contains(err.Error(), "token=") {
				t.Fatalf("error leaks secrets: %v", err)
			}
		})
	}
}

func TestResolveUnknownDeliveryStatusIsAPlayError(t *testing.T) {
	for _, status := range []int32{0, 5} {
		d := &playpb.PlayResponse{Payload: &playpb.PlayPayload{DeliveryResponse: &playpb.DeliveryResponse{Status: status}}}
		stub := newStub(t)
		stub.respond("/fdfe/getItems", 200, loadFixture(t, "getitems_com.example.app.pb"))
		stub.respond("/fdfe/delivery", 200, mustMarshal(t, d))
		_, err := newTestClient(stub, &fakeTS{}).Resolve(context.Background(), "com.example.app", apk.Options{})
		if err == nil || errors.Is(err, apk.ErrNotFound) || errors.Is(err, apk.ErrUnavailable) {
			t.Errorf("status %d: err = %v", status, err)
		}
	}
}

func TestResolveNoCookiesMeansNoHeader(t *testing.T) {
	d := deliveryFixture()
	d.Payload.DeliveryResponse.AppDelivery.Cookies = nil
	stub := newStub(t)
	stub.respond("/fdfe/getItems", 200, loadFixture(t, "getitems_com.example.app.pb"))
	stub.respond("/fdfe/delivery", 200, mustMarshal(t, d))
	rel, err := newTestClient(stub, &fakeTS{}).Resolve(context.Background(), "com.example.app", apk.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rel.Files {
		if f.Header.Get("Cookie") != "" {
			t.Fatalf("%s has a cookie", f.Name)
		}
	}
}

func TestResolveMultipleCookies(t *testing.T) {
	d := deliveryFixture()
	d.Payload.DeliveryResponse.AppDelivery.Cookies = []*playpb.HttpCookie{{Name: "a", Value: "1"}, {Name: "b", Value: "2"}}
	stub := newStub(t)
	stub.respond("/fdfe/getItems", 200, loadFixture(t, "getitems_com.example.app.pb"))
	stub.respond("/fdfe/delivery", 200, mustMarshal(t, d))
	rel, err := newTestClient(stub, &fakeTS{}).Resolve(context.Background(), "com.example.app", apk.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := rel.Files[0].Header.Get("Cookie"); got != "a=1; b=2" {
		t.Fatalf("Cookie = %q", got)
	}
}

func TestResolveSingleAPK(t *testing.T) {
	d := deliveryFixture()
	a := d.Payload.DeliveryResponse.AppDelivery
	a.SplitDelivery, a.ExtraFiles, a.Cookies = nil, nil, nil
	stub := newStub(t)
	stub.respond("/fdfe/getItems", 200, loadFixture(t, "getitems_com.example.app.pb"))
	stub.respond("/fdfe/delivery", 200, mustMarshal(t, d))
	rel, err := newTestClient(stub, &fakeTS{}).Resolve(context.Background(), "com.example.app", apk.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rel.Files) != 1 || rel.Files[0].Name != "base.apk" {
		t.Fatalf("files = %+v", rel.Files)
	}
}

func TestResolveMapsHTTPErrorsAndReportsThem(t *testing.T) {
	tests := []struct {
		name          string
		items, deliv  int
		want          error
		reportsWanted int
	}{
		{"details 401", 401, 200, auth.ErrUnauthorized, 1},
		{"details 403", 403, 200, auth.ErrUnauthorized, 1},
		{"details 429", 429, 200, auth.ErrRateLimited, 1},
		{"delivery 401", 200, 401, auth.ErrUnauthorized, 2},
		{"delivery 429", 200, 429, auth.ErrRateLimited, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := newStub(t)
			var items, deliv []byte
			if tt.items == 200 {
				items = loadFixture(t, "getitems_com.example.app.pb")
			}
			if tt.deliv == 200 {
				deliv = loadFixture(t, "delivery_com.example.app_42.pb")
			}
			stub.respond("/fdfe/getItems", tt.items, items)
			stub.respond("/fdfe/delivery", tt.deliv, deliv)
			ts := &fakeTS{}
			_, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{})
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if len(ts.reports) != tt.reportsWanted {
				t.Fatalf("reports = %v", ts.reports)
			}
			if last := ts.reports[len(ts.reports)-1]; !errors.Is(last, tt.want) {
				t.Fatalf("last report = %v, want %v", last, tt.want)
			}
			for _, r := range ts.reports[:len(ts.reports)-1] {
				if r != nil {
					t.Fatalf("earlier successful call reported %v", r)
				}
			}
		})
	}
}

func TestResolveServerErrorIsAPlayError(t *testing.T) {
	stub := newStub(t)
	stub.respond("/fdfe/getItems", 500, []byte("boom"))
	ts := &fakeTS{}
	_, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{})
	if err == nil || errors.Is(err, auth.ErrUnauthorized) || errors.Is(err, auth.ErrRateLimited) || errors.Is(err, apk.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if len(ts.reports) != 1 || ts.reports[0] == nil {
		t.Fatalf("reports = %v", ts.reports)
	}
}

func TestResolveSessionErrorIsReturned(t *testing.T) {
	stub := newStub(t)
	boom := errors.New("pool exhausted")
	ts := &fakeTS{err: boom}
	_, err := newTestClient(stub, ts).Resolve(context.Background(), "com.example.app", apk.Options{})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if len(stub.reqs) != 0 || len(ts.reports) != 0 {
		t.Fatal("no Play call and no report expected")
	}
}

func TestResolveHonoursContext(t *testing.T) {
	stub := okStub(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newTestClient(stub, &fakeTS{}).Resolve(ctx, "com.example.app", apk.Options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestDecodeHash(t *testing.T) {
	for in, want := range map[string]string{
		"":             "",
		baseSHA256B64:  baseSHA256Hex,
		splitSHA256B64: splitSHA256Hex,
		"n4bQgYhMfWWaL+qgxVrQFaO/TxsrC4Is0V1sFbDwCgg":  baseSHA256Hex,
		"n4bQgYhMfWWaL-qgxVrQFaO_TxsrC4Is0V1sFbDwCgg=": baseSHA256Hex,
		strings.ToUpper(baseSHA256Hex):                 baseSHA256Hex,
	} {
		got, err := decodeSHA256(in)
		if err != nil || got != want {
			t.Errorf("decodeSHA256(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}
