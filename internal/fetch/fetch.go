// Package fetch handles secure file downloads and checksum verification.
//
// Security decisions:
//   - Only HTTPS URLs are accepted; plain HTTP is rejected outright.
//   - Redirects are followed but the final URL must also be HTTPS.
//   - SHA-256 is verified before the caller extracts anything.
//   - Downloads are streamed to disk (no full in-memory buffering of large archives).
package fetch

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// httpClient is a shared client with sane timeouts and TLS hardening.
// It does NOT follow redirects to HTTP — the custom CheckRedirect enforces HTTPS.
var httpClient = &http.Client{
	Timeout: 30 * time.Minute, // large binaries may be slow on constrained networks
	Transport: &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
		// Reasonable connection and response timeouts.
		ResponseHeaderTimeout: 60 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" {
			return fmt.Errorf("refusing HTTP redirect to %s — HTTPS required", req.URL)
		}
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		return nil
	},
}

// maxAttempts is the total number of tries (initial + retries) for a transient
// network failure. Downloads happen over arbitrary, sometimes flaky networks, so
// a couple of automatic retries meaningfully improves "works in any instance".
const maxAttempts = 3

// Download fetches url and writes the response body to destPath.
// It streams the download and displays a simple progress indicator.
// Only HTTPS URLs are accepted. Transient failures (connection resets, 5xx, 429)
// are retried with exponential backoff; 4xx and other permanent errors fail fast.
func Download(url, destPath string) error {
	if !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("refusing to download from non-HTTPS URL: %s", url)
	}
	return withRetry("download", func() (bool, error) {
		return downloadOnce(url, destPath)
	})
}

// downloadOnce performs a single download attempt. The bool reports whether a
// failure is worth retrying (network/mid-stream errors and 5xx/429 responses).
func downloadOnce(url, destPath string) (retriable bool, err error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return true, fmt.Errorf("GET %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return retriableStatus(resp.StatusCode), fmt.Errorf("GET %s: unexpected status %s", url, resp.Status)
	}

	f, err := os.Create(destPath)
	if err != nil {
		return false, fmt.Errorf("creating %s: %w", destPath, err)
	}
	defer func() { _ = f.Close() }()

	pw := &progressWriter{total: resp.ContentLength}
	if _, err := io.Copy(f, io.TeeReader(resp.Body, pw)); err != nil {
		return true, fmt.Errorf("downloading %s: %w", url, err)
	}
	pw.finish()
	return false, nil
}

// Bytes performs a GET request and returns the response body as bytes.
// Only HTTPS URLs are accepted. Transient failures are retried like Download.
func Bytes(url string) ([]byte, error) {
	if !strings.HasPrefix(url, "https://") {
		return nil, fmt.Errorf("refusing non-HTTPS URL: %s", url)
	}
	var out []byte
	err := withRetry("fetch", func() (bool, error) {
		data, retriable, err := bytesOnce(url)
		if err != nil {
			return retriable, err
		}
		out = data
		return false, nil
	})
	return out, err
}

func bytesOnce(url string) (data []byte, retriable bool, err error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, true, fmt.Errorf("GET %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, retriableStatus(resp.StatusCode), fmt.Errorf("GET %s: unexpected status %s", url, resp.Status)
	}

	// Limit to 1 MB to protect against unexpectedly large checksum files.
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, true, err
	}
	return b, false, nil
}

// retriableStatus reports whether an HTTP status code warrants a retry.
// Server-side (5xx) and rate-limit (429) responses are transient; 4xx are not.
func retriableStatus(code int) bool {
	return code == http.StatusTooManyRequests || (code >= 500 && code <= 599)
}

// withRetry runs attempt up to maxAttempts times with exponential backoff.
// attempt returns (retriable, err); it stops early on success or a permanent error.
func withRetry(label string, attempt func() (retriable bool, err error)) error {
	var lastErr error
	for i := 1; i <= maxAttempts; i++ {
		retriable, err := attempt()
		if err == nil {
			return nil
		}
		lastErr = err
		if !retriable || i == maxAttempts {
			break
		}
		backoff := time.Duration(1<<(i-1)) * time.Second
		fmt.Fprintf(os.Stderr, "  %s attempt %d/%d failed (%v); retrying in %s\n", label, i, maxAttempts, err, backoff)
		time.Sleep(backoff)
	}
	return lastErr
}

// VerifySHA256 computes the SHA-256 of the file at path and compares it to expected.
// expected must be a lowercase hex-encoded string.
func VerifySHA256(path, expected string) error {
	expected = strings.TrimSpace(strings.ToLower(expected))
	if len(expected) != 64 {
		return fmt.Errorf("invalid SHA-256 hash length: got %d chars, want 64", len(expected))
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening %s for verification: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("hashing %s: %w", path, err)
	}

	got := hex.EncodeToString(h.Sum(nil))
	if got != expected {
		return fmt.Errorf("SHA-256 mismatch:\n  expected: %s\n  got:      %s\n\nthe downloaded file may be corrupt or tampered with", expected, got)
	}
	return nil
}

// stdoutIsTTY reports whether stdout is an interactive terminal. When it isn't
// (CI logs, pipes, files), the carriage-return progress animation turns into
// thousands of junk lines, so we suppress the live updates and print one summary.
var stdoutIsTTY = isTerminal(os.Stdout)

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// progressWriter tracks bytes written and prints a compact progress line to stdout.
type progressWriter struct {
	total   int64 // -1 if unknown (no Content-Length header)
	written int64
}

func (pw *progressWriter) Write(p []byte) (int, error) {
	n := len(p)
	pw.written += int64(n)

	// Only animate on a real terminal; a pipe/file gets a single summary at finish.
	if !stdoutIsTTY {
		return n, nil
	}

	mb := float64(pw.written) / (1024 * 1024)
	if pw.total > 0 {
		pct := float64(pw.written) / float64(pw.total) * 100
		fmt.Printf("\r  %.1f / %.1f MB (%.0f%%)", mb, float64(pw.total)/(1024*1024), pct)
	} else {
		fmt.Printf("\r  %.1f MB", mb)
	}
	return n, nil
}

func (pw *progressWriter) finish() {
	if !stdoutIsTTY {
		// Non-interactive: emit one clean summary line instead of live updates.
		fmt.Printf("  downloaded %.1f MB\n", float64(pw.written)/(1024*1024))
		return
	}
	// Move to a new line after the progress output.
	fmt.Println()
}
