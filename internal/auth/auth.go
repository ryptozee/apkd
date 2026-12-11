// SPDX-License-Identifier: GPL-3.0-or-later

// Package auth provides Google Play sessions to the Play client.
//
// APKd uses Play's ANONYMOUS lane by default. A device checks in at
// play.googleapis.com and uploads its config, then calls getItems and
// delivery signed with an x-ps-rh header. It needs no Google account, AAS
// token or dispenser. An account lane may come later; AuthToken is reserved
// for it.
//
// The types here are the boundary between the session pool (Pool, in this
// package) and the Play client (internal/gplay), which implements Registrar
// and consumes TokenSource.
package auth

import (
	"context"
	"errors"
	"time"

	"github.com/ryptozee/apkd/internal/device"
)

// Session is everything a Play request needs to be signed as a registered device.
type Session struct {
	Profile                 device.Profile
	Locale                  string    // BCP 47, e.g. "en-US"
	GSFID                   string    // Android/GSF id from check-in, lowercase hex
	DeviceConfigToken       string    // from fdfe/uploadDeviceConfig
	CheckinConsistencyToken string    // from check-in
	AuthToken               string    // empty on the anonymous lane
	Expires                 time.Time // set by the pool (anonymous sessions: ~8h)
}

// Registrar registers a device with Google Play: check-in, then
// uploadDeviceConfig. It returns a Session with Expires unset. Implemented by
// internal/gplay. It speaks the wire protocol and holds no pool logic.
type Registrar interface {
	Register(ctx context.Context, p device.Profile, locale string) (Session, error)
}

// TokenSource hands out sessions for a device profile and learns from results.
// Implemented by the pool in this package.
type TokenSource interface {
	// Session returns a live session for p, registering a new device if needed.
	Session(ctx context.Context, p device.Profile) (Session, error)
	// Report tells the source how a request made with s went. nil means
	// success. ErrUnauthorized drops s. ErrRateLimited backs s off. Other
	// errors are ignored.
	Report(s Session, err error)
}

// Errors the Play client wraps (errors.Is) so the pool can react.
var (
	ErrUnauthorized = errors.New("play: session rejected (401/403)")
	ErrRateLimited  = errors.New("play: rate limited (429)")
)
