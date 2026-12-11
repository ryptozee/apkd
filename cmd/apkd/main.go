// SPDX-License-Identifier: GPL-3.0-or-later

// Command apkd downloads APKs from Google Play: `apkd -download <link>`
// saves one app (plus a <file>.json provenance manifest), and plain `apkd`
// runs the HTTP API.
//
// Configuration comes from flags or APKD_* environment variables; run
// `apkd -h` for the list. It listens on 127.0.0.1:8080 by default.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/gplay"
	"github.com/ryptozee/apkd/internal/server"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(os.Stderr, err)
			return
		}
		fmt.Fprintln(os.Stderr, "apkd:", err)
		os.Exit(1)
	}
}

// run parses configuration, then either downloads one app (-download) or
// serves the API until ctx is cancelled.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, logw io.Writer) error {
	cfg, err := parseConfig(args, getenv)
	if err != nil {
		return err
	}
	if cfg.showVersion {
		_, err := fmt.Fprintln(stdout, "apkd", buildVersion())
		return err
	}
	if cfg.download != "" {
		return downloadMode(ctx, cfg, downloadDeps{
			google:  server.NewHTTPClient(cfg.google),
			cdn:     server.NewHTTPClient(cfg.cdn),
			now:     time.Now,
			version: buildVersion(),
		}, stdout, logw)
	}
	var keys []string
	if cfg.keysFile != "" {
		if keys, err = loadKeys(cfg.keysFile); err != nil {
			return err
		}
	}
	ln, err := net.Listen("tcp", cfg.addr)
	if err != nil {
		return err
	}
	return serve(ctx, cfg, keys, ln, logw)
}

// downloadDeps are download mode's outside connections.
type downloadDeps struct {
	google, cdn *http.Client     // Google Play API; Play CDN
	play        []gplay.Option   // extra Google Play client options
	now         func() time.Time // clock for timings and the manifest
	version     string           // recorded in the manifest
}

// downloadMode runs `apkd -download`. With -v, the Google Play steps and
// each CDN fetch are logged to stderr.
func downloadMode(ctx context.Context, cfg config, d downloadDeps, stdout, stderr io.Writer) error {
	google := d.google
	job := downloadJob{link: cfg.download, dir: cfg.dir, opt: cfg.opt, version: d.version, now: d.now}
	if cfg.verbose {
		google = verboseClient(google, stderr, d.now)
		job.verbose = stderr
	}
	pool := auth.NewPool(newRegistrar(google, d.play...), auth.Config{SessionsPerProfile: 1, TTL: cfg.sessionTTL, Locale: cfg.locale})
	return downloadCommand(ctx, newResolver(pool, google, d.play...), d.cdn, job, stdout, stderr)
}

// serve builds the API on ln and shuts it down gracefully when ctx ends.
func serve(ctx context.Context, cfg config, keys []string, ln net.Listener, logw io.Writer) error {
	defer ln.Close()
	logger := slog.New(slog.NewTextHandler(logw, nil))

	googleClient := server.NewHTTPClient(cfg.google)
	cdnClient := server.NewHTTPClient(cfg.cdn)
	pool := auth.NewPool(newRegistrar(googleClient), auth.Config{
		SessionsPerProfile: cfg.sessions,
		TTL:                cfg.sessionTTL,
		Locale:             cfg.locale,
	})
	h := server.New(newResolver(pool, googleClient), cdnClient, server.Config{
		Anonymous:          cfg.anon,
		Keyed:              cfg.keyed,
		Keys:               keys,
		RequireKey:         cfg.requireKey,
		TrustedProxies:     cfg.trusted,
		MaxClients:         cfg.maxClients,
		MaxDownloads:       cfg.maxDownloads,
		MaxClientDownloads: cfg.maxClientDownloads,
		WriteStall:         cfg.writeStall,
		ResolveTimeout:     cfg.resolveTimeout,
		Logger:             logger,
	})
	srv := server.NewHTTPServer(ln.Addr().String(), h, cfg.server)

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	// Log the key count only, never the keys.
	logger.Info("listening", "addr", ln.Addr().String(), "api_keys", len(keys), "require_key", cfg.requireKey,
		"trusted_proxies", len(cfg.trusted))

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	logger.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), cfg.shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		srv.Close()
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
