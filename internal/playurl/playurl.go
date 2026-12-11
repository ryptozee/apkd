// SPDX-License-Identifier: GPL-3.0-or-later

// Package playurl turns user input (a Google Play link, a market:// URI or a
// bare package name) into a validated Android package name.
package playurl

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// ErrInvalid is returned for any input that is not a recognisable app reference.
var ErrInvalid = errors.New("playurl: not a valid Google Play app link or package name")

// Android package name: ≥2 dot-separated segments, each starting with a letter,
// containing only letters, digits and underscores.
var pkgRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)

// Parse returns the package name referenced by in.
func Parse(in string) (string, error) {
	s := strings.TrimSpace(in)
	if s == "" {
		return "", ErrInvalid
	}
	if !strings.Contains(s, "/") && !strings.Contains(s, ":") {
		return validPkg(s)
	}

	if strings.HasPrefix(s, "play.google.com/") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", ErrInvalid
	}

	switch {
	case u.Scheme == "market" && u.Host == "details":
		// market://details?id=pkg
	case (u.Scheme == "https" || u.Scheme == "http") && strings.EqualFold(u.Host, "play.google.com"):
		if strings.TrimSuffix(u.Path, "/") != "/store/apps/details" {
			return "", ErrInvalid
		}
	default:
		return "", ErrInvalid
	}
	return validPkg(u.Query().Get("id"))
}

func validPkg(p string) (string, error) {
	if !pkgRe.MatchString(p) {
		return "", ErrInvalid
	}
	return p, nil
}
