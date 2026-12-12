// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"encoding/json"
	"io"
	"time"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/apksig"
	"github.com/ryptozee/apkd/internal/options"
)

// ManifestVersion is the current Manifest shape. It is bumped only for
// incompatible changes; new fields may be added without a bump.
const ManifestVersion = 1

// Manifest records where a download came from. The CLI writes it as
// <file>.json next to the download, e.g. com.example.app_42.apks.json.
// It holds no URLs, cookies or request headers.
//
// Fields:
//
//	manifestVersion  shape version, currently 1
//	package          Android package name
//	versionCode      version code Play delivered
//	versionName      version name ("" if Play did not report one)
//	title, developer store listing
//	format           "apk" (one file) or "apks" (zip of base + splits/OBBs)
//	signer           who signed the app, read from the APK signing block:
//	                 scheme ("v3.1", "v3" or "v2") and certificates, each
//	                 with sha256 (of the DER certificate) and subject. Left
//	                 out if the APKs have no v2/v3 block, or do not agree
//	device           profile Play was shown: name, abi (native platforms,
//	                 preferred first), sdk (API level), density (dpi)
//	downloadedAt     UTC time, RFC 3339
//	apkdVersion      version of apkd that wrote it
//	files            every file as written: name, type (base, split, obb),
//	                 size in bytes, the SHA-256 of those bytes (hex) and,
//	                 for APKs, their own signer
type Manifest struct {
	ManifestVersion int            `json:"manifestVersion"`
	Package         string         `json:"package"`
	VersionCode     int            `json:"versionCode"`
	VersionName     string         `json:"versionName"`
	Title           string         `json:"title"`
	Developer       string         `json:"developer"`
	Format          string         `json:"format"`
	Signer          *apksig.Signer `json:"signer,omitempty"`
	Device          options.Device `json:"device"`
	DownloadedAt    string         `json:"downloadedAt"`
	APKdVersion     string         `json:"apkdVersion"`
	Files           []FileSum      `json:"files"`
}

// NewManifest describes rel as saved, fetched for dev by apkd version at
// time at.
func NewManifest(rel *apk.Release, saved *Saved, dev options.Device, version string, at time.Time) Manifest {
	signer, _ := saved.Signer() // on a mismatch the per-file signers tell the story
	return Manifest{
		ManifestVersion: ManifestVersion,
		Package:         rel.Package,
		VersionCode:     rel.VersionCode,
		VersionName:     rel.VersionName,
		Title:           rel.Title,
		Developer:       rel.Developer,
		Format:          Format(rel),
		Signer:          signer,
		Device:          dev,
		DownloadedAt:    at.UTC().Truncate(time.Second).Format(time.RFC3339),
		APKdVersion:     version,
		Files:           saved.Files,
	}
}

// ManifestPath is where the manifest of the download at path goes.
func ManifestPath(path string) string { return path + ".json" }

// WriteManifest writes m as indented JSON to path, atomically (temp file and
// rename), so a manifest is either complete or absent.
func WriteManifest(path string, m Manifest) error {
	return writeAtomic(path, func(w io.Writer) error {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(m)
	})
}
