// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"net/http"
	"testing"

	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/gplay"
)

// The binary must be wired to the real Google Play client, not a stub.
// Construction only; nothing here talks to Google.
func TestWireUsesGooglePlayClient(t *testing.T) {
	c := &http.Client{}
	if _, ok := newRegistrar(c).(*gplay.Registrar); !ok {
		t.Fatalf("newRegistrar = %T, want *gplay.Registrar", newRegistrar(c))
	}
	pool := auth.NewPool(newRegistrar(c), auth.Config{})
	if _, ok := newResolver(pool, c).(*gplay.Client); !ok {
		t.Fatalf("newResolver = %T, want *gplay.Client", newResolver(pool, c))
	}
}
