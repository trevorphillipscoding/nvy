package php

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trevorphillipscoding/nvy/internal/semver"
)

// listingServer starts an httptest server that returns names as a static-php-cli
// directory listing, and points listingURL at it for the duration of the test.
func listingServer(t *testing.T, names []string) {
	t.Helper()
	type entry struct {
		Name string `json:"name"`
	}
	entries := make([]entry, len(names))
	for i, n := range names {
		entries[i] = entry{Name: n}
	}
	body, _ := json.Marshal(entries)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	orig := listingURL
	listingURL = srv.URL
	t.Cleanup(func() { listingURL = orig })
}

func TestName(t *testing.T) {
	if got := New().Name(); got != "php" {
		t.Errorf("Name() = %q; want php", got)
	}
}

func TestPlatformToken(t *testing.T) {
	cases := []struct {
		goos, goarch string
		want         string
		wantErr      bool
	}{
		{"linux", "amd64", "linux-x86_64", false},
		{"linux", "arm64", "linux-aarch64", false},
		{"darwin", "amd64", "macos-x86_64", false},
		{"darwin", "arm64", "macos-aarch64", false},
		{"windows", "amd64", "", true},
		{"linux", "mips", "", true},
	}
	for _, c := range cases {
		got, err := platformToken(c.goos, c.goarch)
		if c.wantErr {
			if err == nil {
				t.Errorf("platformToken(%q, %q): expected error, got nil", c.goos, c.goarch)
			}
			continue
		}
		if err != nil {
			t.Errorf("platformToken(%q, %q): unexpected error: %v", c.goos, c.goarch, err)
			continue
		}
		if got != c.want {
			t.Errorf("platformToken(%q, %q) = %q; want %q", c.goos, c.goarch, got, c.want)
		}
	}
}

func TestResolve(t *testing.T) {
	p := New()
	spec, err := p.Resolve("8.3.32", "linux", "amd64")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.HasPrefix(spec.URL, "https://") {
		t.Errorf("URL must be HTTPS, got %q", spec.URL)
	}
	if !strings.Contains(spec.URL, "php-8.3.32-cli-linux-x86_64.tar.gz") {
		t.Errorf("URL should contain the platform filename, got %q", spec.URL)
	}
	if !spec.SkipChecksum {
		t.Error("SkipChecksum should be true (upstream publishes no checksum)")
	}
	if spec.SHA256 != "" || spec.ChecksumURL != "" {
		t.Errorf("no checksum should be set; got SHA256=%q ChecksumURL=%q", spec.SHA256, spec.ChecksumURL)
	}
	if spec.ExtractSubdir != "bin" {
		t.Errorf("ExtractSubdir = %q; want bin (archive is a bare binary)", spec.ExtractSubdir)
	}
	if spec.StripComponents != 0 {
		t.Errorf("StripComponents = %d; want 0", spec.StripComponents)
	}
}

func TestResolve_PartialVersionRejected(t *testing.T) {
	// Resolve always receives a full version; a bare "8.3" is invalid here.
	p := New()
	if _, err := p.Resolve("8.3", "linux", "amd64"); err == nil {
		t.Error("expected error for non-exact version 8.3, got nil")
	}
}

func TestResolve_UnsupportedPlatform(t *testing.T) {
	p := New()
	if _, err := p.Resolve("8.3.32", "windows", "amd64"); err == nil {
		t.Error("expected error for unsupported OS, got nil")
	}
}

func TestAvailableVersions_FiltersPlatformAndKind(t *testing.T) {
	listingServer(t, []string{
		"README.txt",
		"php-8.0.30-cli-linux-x86_64.tar.gz",
		"php-8.1.34-cli-linux-x86_64.tar.gz",
		"php-8.2.32-cli-linux-x86_64.tar.gz",
		"php-8.3.32-cli-linux-x86_64.tar.gz",
		"php-8.3.32-cli-macos-aarch64.tar.gz", // wrong platform → excluded
		"php-8.5.8-cli-linux-x86_64.tar.gz",
		"php-8.3.32-fpm-linux-x86_64.tar.gz", // fpm, not cli → excluded
	})

	p := New()
	versions, err := p.AvailableVersions("linux", "amd64")
	if err != nil {
		t.Fatalf("AvailableVersions: %v", err)
	}

	got := map[string]bool{}
	for _, v := range versions {
		got[v] = true
	}
	// All CLI builds for linux/amd64 are listed, including old lines.
	for _, want := range []string{"8.0.30", "8.1.34", "8.2.32", "8.3.32", "8.5.8"} {
		if !got[want] {
			t.Errorf("expected %s in available versions, got %v", want, versions)
		}
	}
	if len(versions) != 5 {
		t.Errorf("got %d versions; want 5 (linux/amd64 cli builds): %v", len(versions), versions)
	}

	// A partial request resolves to the newest matching patch.
	resolved, err := semver.Resolve("8.3", versions)
	if err != nil {
		t.Fatalf("Resolve 8.3: %v", err)
	}
	if resolved != "8.3.32" {
		t.Errorf("Resolve(8.3) = %q; want 8.3.32", resolved)
	}
}

func TestAvailableVersions_UnsupportedPlatform(t *testing.T) {
	p := New()
	if _, err := p.AvailableVersions("windows", "amd64"); err == nil {
		t.Error("expected error for unsupported platform, got nil")
	}
}

func TestAvailableVersions_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	orig := listingURL
	listingURL = srv.URL
	defer func() { listingURL = orig }()

	p := New()
	if _, err := p.AvailableVersions("linux", "amd64"); err == nil {
		t.Error("expected error on server 500, got nil")
	}
}

func TestAvailableVersions_BadJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()
	orig := listingURL
	listingURL = srv.URL
	defer func() { listingURL = orig }()

	p := New()
	if _, err := p.AvailableVersions("linux", "amd64"); err == nil {
		t.Error("expected error on bad JSON, got nil")
	}
}
