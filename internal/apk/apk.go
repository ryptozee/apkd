// SPDX-License-Identifier: GPL-3.0-or-later

// Package apk holds APKd's domain types: what a resolved Play release looks
// like, and the Resolver interface the Google Play client implements.
package apk

import (
	"context"
	"errors"
	"net/http"
)

// FileType classifies a deliverable file of a release.
type FileType string

const (
	Base  FileType = "base"  // base.apk
	Split FileType = "split" // config/feature split APK
	OBB   FileType = "obb"   // expansion file
)

// File is one downloadable artifact of a release.
type File struct {
	Name   string      `json:"name"` // e.g. base.apk, split_config.arm64_v8a.apk
	Type   FileType    `json:"type"`
	Size   int64       `json:"size"`
	SHA256 string      `json:"sha256,omitempty"`
	URL    string      `json:"-"` // Play CDN URL; never exposed to clients
	Header http.Header `json:"-"` // e.g. download auth cookie required by the CDN
}

// Release is a fully resolved, downloadable version of an app.
type Release struct {
	Package     string `json:"package"`
	Title       string `json:"title"`
	Developer   string `json:"developer"`
	VersionName string `json:"versionName"`
	VersionCode int    `json:"versionCode"`
	MinSDK      int    `json:"minSdk"`
	Files       []File `json:"files"`
}

// Options select which build Play delivers (device targeting).
type Options struct {
	ABI         string // arm64-v8a (default), armeabi-v7a, x86, x86_64
	SDK         int    // device API level; 0 = profile default
	DPI         string // ldpi..xxxhdpi; "" = profile default
	VersionCode int    // 0 = latest
}

// Resolver looks a package up on Google Play and returns its deliverables.
type Resolver interface {
	Resolve(ctx context.Context, pkg string, opt Options) (*Release, error)
}

var (
	ErrNotFound    = errors.New("app not found on Google Play")
	ErrUnavailable = errors.New("app not available for this device/region (or paid)")
)
