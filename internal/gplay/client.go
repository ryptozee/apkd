// SPDX-License-Identifier: GPL-3.0-or-later

package gplay

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/device"
	"github.com/ryptozee/apkd/internal/playpb"
)

// Client resolves Play apps on the anonymous lane. It implements apk.Resolver.
type Client struct {
	ts     auth.TokenSource
	t      transport
	signer signer
}

// New returns a Client that takes sessions from ts. A nil client means
// http.DefaultClient.
func New(ts auth.TokenSource, client *http.Client, opts ...Option) *Client {
	cfg := newConfig(opts)
	return &Client{ts: ts, t: newTransport(client, cfg.base), signer: newSigner(cfg.now, cfg.uuid)}
}

// details is what APKd reads from getItems.
type details struct {
	title, developer, versionName string
	versionCode                   int
	paid                          bool
}

// Resolve looks pkg up and returns its deliverable files for the device
// described by opt.
func (c *Client) Resolve(ctx context.Context, pkg string, opt apk.Options) (*apk.Release, error) {
	p, err := device.Default().With(opt)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", apk.ErrUnavailable, err)
	}
	s, err := c.ts.Session(ctx, p)
	if err != nil {
		return nil, err
	}

	d, err := c.details(ctx, s, pkg)
	c.ts.Report(s, playFailure(err))
	if err != nil {
		return nil, err
	}
	if d.paid {
		return nil, fmt.Errorf("%w: %s is a paid app", apk.ErrUnavailable, pkg)
	}

	vc := opt.VersionCode
	if vc == 0 {
		vc = d.versionCode
	}
	if vc == 0 {
		return nil, fmt.Errorf("%w: Play offers no version of %s for this device", apk.ErrUnavailable, pkg)
	}

	ad, err := c.delivery(ctx, s, pkg, vc, opt.VersionCode != 0)
	c.ts.Report(s, playFailure(err))
	if err != nil {
		return nil, err
	}
	// served_version_code carries the latest version code even when Play
	// serves the older build a pinned request asked for, so it only refines
	// an unpinned request.
	if served := int(ad.GetServedVersionCode()); served != 0 && opt.VersionCode == 0 {
		vc = served
	}
	files, err := releaseFiles(pkg, vc, ad)
	if err != nil {
		return nil, err
	}

	rel := &apk.Release{
		Package:     pkg,
		Title:       d.title,
		Developer:   d.developer,
		VersionCode: vc,
		Files:       files,
	}
	if vc == d.versionCode {
		rel.VersionName = d.versionName
	}
	return rel, nil
}

// playFailure is what Report hears: a well-formed "not found" or
// "unavailable" answer is still a successful Play call.
func playFailure(err error) error {
	if errors.Is(err, apk.ErrNotFound) || errors.Is(err, apk.ErrUnavailable) {
		return nil
	}
	return err
}

func (c *Client) anonHeaders(s auth.Session) (http.Header, error) {
	rh, err := c.signer.psrh(s)
	if err != nil {
		return nil, err
	}
	locale := s.Locale
	if locale == "" {
		locale = defaultLocale
	}
	h := http.Header{}
	h.Set("User-Agent", s.Profile.DalvikUserAgent())
	h.Set("Accept-Language", locale)
	h.Set("X-DFE-UserLanguages", locale)
	h.Set("X-PS-RH", rh)
	// Without this token Play ignores the configuration uploaded at
	// registration and targets the stock configuration of the device model
	// named in x-ps-rh (a Pixel 9a gets arm64-v8a and xxhdpi splits whatever
	// ABI or density was uploaded). With it, getItems and delivery follow the
	// uploaded native platforms and screen density.
	if s.DeviceConfigToken != "" {
		h.Set("X-DFE-Device-Config-Token", s.DeviceConfigToken)
	}
	return h, nil
}

// details calls POST /fdfe/getItems for one package.
func (c *Client) details(ctx context.Context, s auth.Session, pkg string) (*details, error) {
	h, err := c.anonHeaders(s)
	if err != nil {
		return nil, err
	}
	h.Set("X-DFE-Item-Field-Mask", itemFieldMask())
	h.Set("Content-Type", "application/x-protobuf")
	body, err := proto.Marshal(&playpb.ItemRequest{Items: []*playpb.ItemRequest_ItemWrapper{{
		Info: &playpb.ItemRequest_Info{Identifier: &playpb.ItemRequest_Identifier{Id: pkg}},
	}}})
	if err != nil {
		return nil, err
	}
	resp := &playpb.ItemResponse{}
	if err := c.t.call(ctx, request{op: "getItems", method: http.MethodPost, path: "/fdfe/getItems", header: h, body: body}, resp); err != nil {
		return nil, err
	}

	var m *playpb.ItemResponse_MetadataWrapper
	for _, it := range resp.GetItem() {
		if it.GetMetadata().GetPackageName().GetData() == pkg {
			m = it.GetMetadata()
			break
		}
	}
	if m == nil {
		return nil, fmt.Errorf("%w: %s", apk.ErrNotFound, pkg)
	}
	g, r := m.GetGenericMetadata(), m.GetRegionalMetadata()
	d := &details{
		title:       r.GetAppName().GetData(),
		versionName: g.GetVersionInfo().GetVersionString(),
		versionCode: int(g.GetVersionInfo().GetVersionCode()),
		developer:   g.GetDeveloperTag().GetName(),
	}
	if d.developer == "" {
		d.developer = g.GetDeveloperName().GetData()
	}
	if d.developer == "" {
		d.developer = g.GetDeveloperInfo().GetMetadata().GetName()
	}
	// No offer at all is left to delivery (status 3 catches paid apps).
	if offers := r.GetPrice().GetOfferWrapper().GetOffer(); len(offers) > 0 {
		d.paid = offers[0].GetAmount().GetMoney().GetMicros() > 0
	}
	return d, nil
}

// delivery calls GET /fdfe/delivery and maps its status. pinned says vc was
// asked for by the caller rather than taken from getItems.
//
// Play's anonymous lane serves older version codes it still holds. It
// answers status 2 both for a version code it does not have (never
// published, retired, or newer than the latest) and for a build the device
// cannot run. For a pinned version that answer maps to apk.ErrNotFound, as
// the requested version is what is missing; for the latest version it maps
// to apk.ErrUnavailable.
func (c *Client) delivery(ctx context.Context, s auth.Session, pkg string, vc int, pinned bool) (*playpb.AppDelivery, error) {
	h, err := c.anonHeaders(s)
	if err != nil {
		return nil, err
	}
	q := url.Values{"doc": {pkg}, "vc": {strconv.Itoa(vc)}, "ot": {"1"}}
	resp := &playpb.PlayResponse{}
	if err := c.t.call(ctx, request{op: "delivery", method: http.MethodGet, path: "/fdfe/delivery?" + q.Encode(), header: h}, resp); err != nil {
		return nil, err
	}
	dr := resp.GetPayload().GetDeliveryResponse()
	switch st := dr.GetStatus(); st {
	case 1:
		return dr.GetAppDelivery(), nil
	case 2, 9:
		if pinned {
			return nil, fmt.Errorf("%w: Google Play does not serve version %d of %s to this device (delivery status %d)", apk.ErrNotFound, vc, pkg, st)
		}
		return nil, fmt.Errorf("%w: %s %d is not supported on this device (delivery status %d)", apk.ErrUnavailable, pkg, vc, st)
	case 3:
		return nil, fmt.Errorf("%w: %s is not purchased (paid app)", apk.ErrUnavailable, pkg)
	case 7:
		return nil, fmt.Errorf("%w: %s was removed from Google Play", apk.ErrNotFound, pkg)
	default:
		return nil, fmt.Errorf("play delivery: unexpected status %d", st)
	}
}

// releaseFiles maps a delivery to APKd files: base.apk, split_<name>.apk,
// main|patch.<vc>.<pkg>.obb.
func releaseFiles(pkg string, vc int, ad *playpb.AppDelivery) ([]apk.File, error) {
	if ad.GetDownloadUrl() == "" {
		return nil, errors.New("play delivery: no base APK in response")
	}
	var cookies []string
	for _, ck := range ad.GetCookies() {
		cookies = append(cookies, ck.GetName()+"="+ck.GetValue())
	}
	header := func() http.Header {
		h := http.Header{}
		if len(cookies) > 0 {
			h.Set("Cookie", strings.Join(cookies, "; "))
		}
		return h
	}

	var files []apk.File
	add := func(name string, typ apk.FileType, size int64, rawURL, sha string) error {
		if err := checkCDN(rawURL); err != nil {
			return fmt.Errorf("play delivery: %s: %w", name, err)
		}
		hexSum, err := decodeSHA256(sha)
		if err != nil {
			return fmt.Errorf("play delivery: %s: %w", name, err)
		}
		files = append(files, apk.File{Name: name, Type: typ, Size: size, SHA256: hexSum, URL: rawURL, Header: header()})
		return nil
	}

	if err := add("base.apk", apk.Base, ad.GetDownloadSize(), ad.GetDownloadUrl(), ad.GetSha256Hash()); err != nil {
		return nil, err
	}
	for _, sp := range ad.GetSplitDelivery() {
		if err := add("split_"+sp.GetName()+".apk", apk.Split, sp.GetDownloadSize(), sp.GetDownloadUrl(), sp.GetSha256()); err != nil {
			return nil, err
		}
	}
	for _, ex := range ad.GetExtraFiles() {
		kind := "patch"
		if ex.GetFileType() == 0 {
			kind = "main"
		}
		// An OBB is named for the version that uploaded it.
		obbVC := int64(vc)
		if ex.GetVersionCode() != 0 {
			obbVC = ex.GetVersionCode()
		}
		name := fmt.Sprintf("%s.%d.%s.obb", kind, obbVC, pkg)
		if err := add(name, apk.OBB, ex.GetSize(), ex.GetDownloadUrl(), ""); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// checkCDN accepts only absolute https URLs. The URL itself is never put in
// errors: it carries a download token.
func checkCDN(raw string) error {
	if raw == "" {
		return errors.New("no download URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("download URL is not https")
	}
	return nil
}

// decodeSHA256 turns Play's base64 (standard or URL-safe, padded or not)
// SHA-256 into lowercase hex. A 64-digit hex value passes through.
func decodeSHA256(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if len(s) == 64 {
		if b, err := hex.DecodeString(s); err == nil {
			return hex.EncodeToString(b), nil
		}
	}
	norm := strings.TrimRight(strings.NewReplacer("-", "+", "_", "/").Replace(s), "=")
	b, err := base64.RawStdEncoding.DecodeString(norm)
	if err != nil || len(b) != 32 {
		return "", errors.New("malformed sha256")
	}
	return hex.EncodeToString(b), nil
}
