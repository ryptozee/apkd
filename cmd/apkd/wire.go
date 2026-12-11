// SPDX-License-Identifier: GPL-3.0-or-later

package main

// Wiring: the Google Play anonymous-lane client (internal/gplay) provides
// both the session Registrar (checkin + uploadDeviceConfig) and the
// apk.Resolver (getItems + delivery). Both share the Google-facing client
// built in main.go; CDN streaming uses a separate client with no total cap.

import (
	"net/http"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/gplay"
)

func newRegistrar(c *http.Client, opts ...gplay.Option) auth.Registrar {
	return gplay.NewRegistrar(c, opts...)
}

func newResolver(ts auth.TokenSource, c *http.Client, opts ...gplay.Option) apk.Resolver {
	return gplay.New(ts, c, opts...)
}
