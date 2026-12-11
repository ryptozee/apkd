// SPDX-License-Identifier: GPL-3.0-or-later
//
// The X-DFE-Encoded-Targets and X-DFE-Phenotype values and the short header
// values of dfeHeaders (client id am-android-google, network type 4,
// timeoutMs=4000) are copied from gplayapi's net/DfeSigner.kt
// (SPDX-FileCopyrightText: 2026 Aurora OSS, GPL-3.0-or-later).

package gplay

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/device"
	"github.com/ryptozee/apkd/internal/playpb"
)

// Registrar registers anonymous devices with Google Play. It implements
// auth.Registrar.
type Registrar struct {
	t   transport
	cfg config
}

// NewRegistrar returns a Registrar. A nil client means http.DefaultClient.
func NewRegistrar(client *http.Client, opts ...Option) *Registrar {
	cfg := newConfig(opts)
	return &Registrar{t: newTransport(client, cfg.base), cfg: cfg}
}

// Register checks p in (POST /checkin), then uploads its device
// configuration (POST /fdfe/uploadDeviceConfig). locale is BCP 47; "" means
// en-US. The returned Session has Expires unset.
func (r *Registrar) Register(ctx context.Context, p device.Profile, locale string) (auth.Session, error) {
	if locale == "" {
		locale = defaultLocale
	}
	s := auth.Session{Profile: p, Locale: locale}

	body, err := proto.Marshal(p.CheckinRequest(locale, r.cfg.now()))
	if err != nil {
		return auth.Session{}, err
	}
	ci := &playpb.AndroidCheckinResponse{}
	err = r.t.call(ctx, request{
		op:     "checkin",
		method: http.MethodPost,
		path:   "/checkin",
		host:   legacyHost,
		header: http.Header{
			"App":          {"com.google.android.gms"},
			"User-Agent":   {p.PlayUserAgent()},
			"Content-Type": {"application/x-protobuffer"},
		},
		body: body,
	}, ci)
	if err != nil {
		return auth.Session{}, err
	}
	if ci.GetAndroidId() == 0 {
		return auth.Session{}, errors.New("play checkin: no android id in response")
	}
	s.GSFID = strconv.FormatUint(ci.GetAndroidId(), 16)
	s.CheckinConsistencyToken = ci.GetDeviceCheckinConsistencyToken()

	body, err = proto.Marshal(&playpb.UploadDeviceConfigRequest{DeviceConfiguration: p.DeviceConfig()})
	if err != nil {
		return auth.Session{}, err
	}
	up := &playpb.ResponseWrapper{}
	err = r.t.call(ctx, request{
		op:     "uploadDeviceConfig",
		method: http.MethodPost,
		path:   "/fdfe/uploadDeviceConfig",
		host:   legacyHost,
		header: dfeHeaders(s),
		body:   body,
	}, up)
	if err != nil {
		return auth.Session{}, err
	}
	s.DeviceConfigToken = up.GetPayload().GetUploadDeviceConfigResponse().GetUploadDeviceConfigToken()
	if s.DeviceConfigToken == "" {
		return auth.Session{}, errors.New("play uploadDeviceConfig: no device config token in response")
	}
	return s, nil
}

// Opaque constants Play's client sends on X-DFE-signed requests.
const (
	dfeEncodedTargets = "CAESN/qigQYC2AMBFfUbyA7SM5Ij/CvfBoIDgxHqGP8R3xzIBvoQtBKFDZ4HAY4FrwSVMasHBO0O2Q8akgYRAQECAQO7AQEpKZ0CnwECAwRrAQYBr9PPAoK7sQMBAQMCBAkIDAgBAwEDBAICBAUZEgMEBAMLAQEBBQEBAcYBARYED+cBfS8CHQEKkAEMMxcBIQoUDwYHIjd3DQ4MFk0JWGYZEREYAQOLAYEBFDMIEYMBAgICAgICOxkCD18LGQKEAcgDBIQBAgGLARkYCy8oBTJlBCUocxQn0QUBDkkGxgNZQq0BZSbeAmIDgAEBOgGtAaMCDAOQAZ4BBIEBKUtQUYYBQscDDxPSARA1oAEHAWmnAsMB2wFyywGLAxol+wImlwOOA80CtwN26A0WjwJVbQEJPAH+BRDeAfkHK/ABASEBCSAaHQemAzkaRiu2Ad8BdXeiAwEBGBUBBN4LEIABK4gB2AFLfwECAdoENq0CkQGMBsIBiQEtiwGgA1zyAUQ4uwS8AwhsvgPyAcEDF27vApsBHaICGhl3GSKxAR8MC6cBAgItmQYG9QIeywLvAeYBDArLAh8HASI4ELICDVmVBgsY/gHWARtcAsMBpALiAdsBA7QBpAJmIArpByn0AyAKBwHTARIHAX8D+AMBcRIBBbEDmwUBMacCHAciNp0BAQF0OgQLJDuSAh54kwFSP0eeAQQ4M5EBQgMEmwFXywFo0gFyWwMcapQBBugBPUW2AVgBKmy3AR6PAbMBGQxrUJECvQR+8gFoWDsYgQNwRSczBRXQAgtRswEW0ALMAREYAUEBIG6yATYCRE8OxgER8gMBvQEDRkwLc8MBTwHZAUOnAXiiBakDIbYBNNcCIUmuArIBSakBrgFHKs0EgwV/G3AD0wE6LgECtQJ4xQFwFbUCjQPkBS6vAQqEAUZF3QIM9wEhCoYCQhXsBCyZArQDugIziALWAdIBlQHwBdUErQE6qQaSA4EEIvYBHir9AQVLmgMCApsCKAwHuwgrENsBAjNYswEVmgIt7QJnN4wDEnta+wGfAcUBxgEtEFXQAQWdAUAeBcwBAQM7rAEJATJ0LENrdh73A6UBhAE+qwEeASxLZUMhDREuH0CGARbd7K0GlQo"
	dfePhenotype      = "H4sIAAAAAAAAAB3OO3KjMAAA0KRNuWXukBkBQkAJ2MhgAZb5u2GCwQZbCH_EJ77QHmgvtDtbv-Z9_H63zXXU0NVPB1odlyGy7751Q3CitlPDvFd8lxhz3tpNmz7P92CFw73zdHU2Ie0Ad2kmR8lxhiErTFLt3RPGfJQHSDy7Clw10bg8kqf2owLokN4SecJTLoSwBnzQSd652_MOf2d1vKBNVedzg4ciPoLz2mQ8efGAgYeLou-l-PXn_7Sna1MfhHuySxt-4esulEDp8Sbq54CPPKjpANW-lkU2IZ0F92LBI-ukCKSptqeq1eXU96LD9nZfhKHdtjSWwJqUm_2r6pMHOxk01saVanmNopjX3YxQafC4iC6T55aRbC8nTI98AF_kItIQAJb5EQxnKTO7TZDWnr01HVPxelb9A2OWX6poidMWl16K54kcu_jhXw-JSBQkVcD_fPsLSZu6joIBAAA"
)

// dfeHeaders are the X-DFE-* headers of uploadDeviceConfig. The anonymous
// lane has no auth token, so the bearer is blank, as Play's client sends it.
func dfeHeaders(s auth.Session) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+s.AuthToken)
	h.Set("User-Agent", s.Profile.PlayUserAgent())
	h.Set("X-DFE-Device-Id", s.GSFID)
	h.Set("Accept-Language", s.Locale)
	h.Set("X-DFE-Encoded-Targets", dfeEncodedTargets)
	h.Set("X-DFE-Phenotype", dfePhenotype)
	h.Set("X-DFE-Client-Id", "am-android-google")
	h.Set("X-DFE-Network-Type", "4")
	h.Set("X-DFE-Content-Filters", "")
	h.Set("X-Limit-Ad-Tracking-Enabled", "false")
	h.Set("X-Ad-Id", "")
	h.Set("X-DFE-UserLanguages", strings.ReplaceAll(s.Locale, "-", "_"))
	h.Set("X-DFE-Request-Params", "timeoutMs=4000")
	h.Set("Content-Type", "application/x-protobuf")
	if s.CheckinConsistencyToken != "" {
		h.Set("X-DFE-Device-Checkin-Consistency-Token", s.CheckinConsistencyToken)
	}
	if s.DeviceConfigToken != "" {
		h.Set("X-DFE-Device-Config-Token", s.DeviceConfigToken)
	}
	if mcc := s.Profile.Props["SimOperator"]; mcc != "" {
		h.Set("X-DFE-MCCMNC", mcc)
	}
	return h
}
