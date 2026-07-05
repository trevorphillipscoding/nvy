// Package php implements the nvy plugin for PHP.
//
// PHP is unusual among the built-in runtimes: php.net ships source tarballs
// only (which would need a full build toolchain), while the static-php-cli
// project (https://dl.static-php.dev) publishes ready-to-run, self-contained
// static `php` binaries — but with no checksums of any kind alongside them.
//
// This plugin therefore discovers versions from static-php-cli's directory
// listing at runtime and downloads the matching CLI binary. Because upstream
// publishes no checksum, the DownloadSpec sets SkipChecksum: install then relies
// on the fetch package's strict HTTPS/TLS enforcement rather than content
// pinning (and prints a clear notice).
package php

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"github.com/trevorphillipscoding/nvy/internal/semver"
	"github.com/trevorphillipscoding/nvy/plugins"
)

const distBase = "https://dl.static-php.dev/static-php-cli/common"

// listingURL is a var so tests can override it with an httptest server.
// ?format=json makes the directory index return a machine-readable file list.
var listingURL = distBase + "/?format=json"

// assetPattern matches a CLI tarball filename, capturing version, os, and arch.
// Example: php-8.3.32-cli-linux-x86_64.tar.gz
var assetPattern = regexp.MustCompile(`^php-(\d+\.\d+\.\d+)-cli-(linux|macos)-(x86_64|aarch64)\.tar\.gz$`)

func init() {
	plugins.Register(New())
}

type phpPlugin struct{}

// New returns the PHP plugin. Called by init(); exposed for testing.
func New() plugins.Plugin { return &phpPlugin{} }

func (p *phpPlugin) Name() string { return "php" }

func (p *phpPlugin) Aliases() []string { return nil }

// AvailableVersions lists every static-php-cli CLI build for the given platform.
// Ordering is handled centrally by internal/semver, so the collection order here
// doesn't matter.
func (p *phpPlugin) AvailableVersions(goos, goarch string) ([]string, error) {
	token, err := platformToken(goos, goarch)
	if err != nil {
		return nil, err
	}

	names, err := fetchListing()
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	versions := make([]string, 0)
	for _, name := range names {
		m := assetPattern.FindStringSubmatch(name)
		if m == nil || m[2]+"-"+m[3] != token {
			continue
		}
		if _, err := semver.ParseVersion(m[1]); err != nil {
			continue
		}
		if !seen[m[1]] {
			seen[m[1]] = true
			versions = append(versions, m[1])
		}
	}
	if len(versions) == 0 {
		return nil, fmt.Errorf("php plugin: no versions found for %s/%s", goos, goarch)
	}
	return versions, nil
}

// Resolve builds the download spec for a static-php-cli CLI binary.
//
// Naming convention:
//
//	php-<version>-cli-<os>-<arch>.tar.gz  ← archive is a bare `php` executable
//
// Example: php-8.3.32-cli-linux-x86_64.tar.gz
func (p *phpPlugin) Resolve(version, goos, goarch string) (*plugins.DownloadSpec, error) {
	token, err := platformToken(goos, goarch)
	if err != nil {
		return nil, err
	}

	v, err := semver.ParseVersion(version)
	if err != nil {
		return nil, fmt.Errorf("php plugin: %w", err)
	}

	filename := fmt.Sprintf("php-%s-cli-%s.tar.gz", v, token)

	return &plugins.DownloadSpec{
		URL:           fmt.Sprintf("%s/%s", distBase, filename),
		SkipChecksum:  true,  // static-php-cli publishes no checksum; integrity via HTTPS/TLS
		ExtractSubdir: "bin", // archive is a bare `php` binary — place it under bin/
	}, nil
}

// fetchListing returns the file names in static-php-cli's common directory.
func fetchListing() ([]string, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(listingURL)
	if err != nil {
		return nil, fmt.Errorf("php plugin: fetching version listing: %w", err)
	}
	body, err := plugins.ReadAPIBody(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("php plugin: reading version listing: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("php plugin: version listing returned %s", resp.Status)
	}

	var entries []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(body, &entries); err != nil {
		return nil, fmt.Errorf("php plugin: parsing version listing JSON: %w", err)
	}

	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name
	}
	return names, nil
}

// platformToken maps GOOS/GOARCH to the "<os>-<arch>" token static-php-cli uses
// in its filenames (e.g. linux/amd64 → "linux-x86_64").
func platformToken(goos, goarch string) (string, error) {
	var os string
	switch goos {
	case "linux":
		os = "linux"
	case "darwin":
		os = "macos"
	default:
		return "", fmt.Errorf("php plugin: unsupported OS %q (supported: linux, darwin)", goos)
	}

	var arch string
	switch goarch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	default:
		return "", fmt.Errorf("php plugin: unsupported architecture %q (supported: amd64, arm64)", goarch)
	}

	return os + "-" + arch, nil
}
