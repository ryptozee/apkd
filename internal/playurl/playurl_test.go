// SPDX-License-Identifier: GPL-3.0-or-later

package playurl

import "testing"

func TestParse(t *testing.T) {
	valid := []struct {
		name, in, want string
	}{
		{"bare package", "com.whatsapp", "com.whatsapp"},
		{"bare with spaces", "  org.telegram.messenger  ", "org.telegram.messenger"},
		{"play url", "https://play.google.com/store/apps/details?id=com.spotify.music", "com.spotify.music"},
		{"play url extra params", "https://play.google.com/store/apps/details?id=com.spotify.music&hl=en&gl=US", "com.spotify.music"},
		{"id not first param", "https://play.google.com/store/apps/details?hl=en_US&id=com.instagram.android", "com.instagram.android"},
		{"trailing slash", "https://play.google.com/store/apps/details/?id=com.a.b", "com.a.b"},
		{"http scheme", "http://play.google.com/store/apps/details?id=com.a.b", "com.a.b"},
		{"no scheme", "play.google.com/store/apps/details?id=com.a.b", "com.a.b"},
		{"market scheme", "market://details?id=com.a.b", "com.a.b"},
		{"underscores and digits", "com.example_app2.v3", "com.example_app2.v3"},
		{"uppercase allowed", "com.Example.App", "com.Example.App"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.in)
			if err != nil {
				t.Fatalf("Parse(%q) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("Parse(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	invalid := []struct{ name, in string }{
		{"empty", ""},
		{"whitespace", "   "},
		{"single segment", "whatsapp"},
		{"starts with digit", "1com.app"},
		{"segment starts with digit", "com.1app"},
		{"empty segment", "com..app"},
		{"trailing dot", "com.app."},
		{"illegal char", "com.app-name"},
		{"non-play host", "https://evil.com/store/apps/details?id=com.a.b"},
		{"play url without id", "https://play.google.com/store/apps/details"},
		{"play url bad id", "https://play.google.com/store/apps/details?id=bad"},
		{"play non-app path", "https://play.google.com/store/movies/details?id=com.a.b"},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			if got, err := Parse(tc.in); err == nil {
				t.Fatalf("Parse(%q) = %q, want error", tc.in, got)
			}
		})
	}
}
