// SPDX-License-Identifier: GPL-3.0-or-later

// Package api embeds APKd's OpenAPI 3 description so the server can serve it
// at GET /openapi.json. Edit openapi.json; this file only embeds it.
package api

import _ "embed"

// OpenAPI is the OpenAPI 3 document for the public HTTP API, as JSON.
//
//go:embed openapi.json
var OpenAPI []byte
