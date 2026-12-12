// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/apksig"
	"github.com/ryptozee/apkd/internal/download"
	"github.com/ryptozee/apkd/internal/options"
	"github.com/ryptozee/apkd/internal/playurl"
)

// downloadJob is one `apkd -download` run.
type downloadJob struct {
	link, dir string
	opt       apk.Options      // device targeting (-abi, -sdk, -dpi, -vc)
	version   string           // apkd version, recorded in the manifest
	now       func() time.Time // clock for the manifest and timings
	verbose   io.Writer        // -v: per-file CDN lines; nil is quiet
}

// downloadCommand resolves job.link via r, saves the app into job.dir and
// writes its manifest beside it. Progress goes to stderr; the saved path
// alone goes to stdout, so it can be piped.
//
// The manifest is written only after the download is verified and in
// place. If writing it fails, the download is kept, its path is still
// printed, and the error is returned.
func downloadCommand(ctx context.Context, r apk.Resolver, cdn *http.Client, job downloadJob, stdout, stderr io.Writer) error {
	pkg, err := playurl.Parse(job.link)
	if err != nil {
		return fmt.Errorf("%q is not a Google Play app link or package name", job.link)
	}
	dev, err := options.Target(job.opt)
	if err != nil {
		return err
	}
	if job.now == nil {
		job.now = time.Now
	}
	fmt.Fprintf(stderr, "resolving %s ...\n", pkg)
	rel, err := r.Resolve(ctx, pkg, job.opt)
	if err != nil {
		// Most resolver errors already name the package; prefix it only
		// when they do not, so it is printed once.
		if strings.Contains(err.Error(), pkg) {
			return err
		}
		return fmt.Errorf("%s: %w", pkg, err)
	}
	var size int64
	for _, f := range rel.Files {
		size += f.Size
	}
	fmt.Fprintf(stderr, "%s %s (%d) by %s: %d file(s), %.1f MB\n",
		printable(rel.Title), printable(rel.VersionName), rel.VersionCode, printable(rel.Developer), len(rel.Files), float64(size)/1e6)
	if cdn == nil {
		cdn = http.DefaultClient
	}
	saved, err := download.Save(ctx, cdn, rel, job.dir, download.SaveOptions{Verbose: job.verbose, Now: job.now})
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, saved.Path)

	m := download.NewManifest(rel, saved, dev, job.version, job.now())
	mpath := download.ManifestPath(saved.Path)
	if err := download.WriteManifest(mpath, m); err != nil {
		return fmt.Errorf("saved %s, but writing its manifest failed: %w", saved.Path, err)
	}
	fmt.Fprintf(stderr, "manifest: %s\n", mpath)
	// Android refuses to install splits signed differently from the base,
	// so a mismatch is reported as an error; the manifest lists each file's
	// signer for a closer look.
	signer, err := saved.Signer()
	if err != nil {
		return fmt.Errorf("saved %s, but %w (see each file's signer in %s)", saved.Path, err, mpath)
	}
	reportSigner(stderr, signer)
	return nil
}

// printable replaces control characters, so text taken from Google Play or
// from inside an APK cannot send escape sequences to the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

// reportSigner prints who signed the download.
func reportSigner(w io.Writer, s *apksig.Signer) {
	if s == nil {
		fmt.Fprintln(w, "signed by: unknown (no v2/v3 signing block)")
		return
	}
	for _, c := range s.Certificates {
		subject := printable(c.Subject)
		if subject == "" {
			subject = "unparsed certificate"
		}
		fmt.Fprintf(w, "signed by: %s (%s), certificate SHA-256 %s\n", subject, s.Scheme, c.SHA256)
	}
}
