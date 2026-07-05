package cmd

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/trevorphillipscoding/nvy/internal/archive"
	"github.com/trevorphillipscoding/nvy/internal/env"
	"github.com/trevorphillipscoding/nvy/internal/fetch"
	"github.com/trevorphillipscoding/nvy/plugins"
)

var installCmd = &cobra.Command{
	Use:   "install <tool> <version>",
	Short: "Download and install a runtime version",
	Long: `Download, verify, and install a runtime version.

Examples:
  nvy install go 1.22.1
  nvy install go@1.22.1
  nvy install node 20.11.1
  nvy install node@20.11.1

The runtime is installed to ~/.nvy/runtimes/<tool>/<version>/.
Run "nvy global <tool> <version>" afterwards to activate it.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: runInstall,
}

func runInstall(_ *cobra.Command, args []string) error {
	tool, rawVer, err := parseToolVersion(args)
	if err != nil {
		return err
	}

	p, err := plugins.Get(tool)
	if err != nil {
		return err
	}
	tool = p.Name() // normalise alias → canonical name (e.g. "golang" → "go")

	ver, err := resolveInstallVersion(p, rawVer)
	if err != nil {
		return fmt.Errorf("resolving version for %s %s: %w", tool, rawVer, err)
	}

	spec, err := p.Resolve(ver, env.OS(), env.Arch())
	if err != nil {
		return fmt.Errorf("resolving %s %s: %w", tool, ver, err)
	}

	installDir := env.RuntimeDir(tool, ver)
	if _, statErr := os.Stat(installDir); statErr == nil {
		fmt.Printf("already installed: %s %s\n", tool, ver)
		fmt.Printf("  location: %s\n", installDir)
		fmt.Printf("  to activate: nvy global %s %s\n", tool, ver)
		return nil
	}

	// Enforce HTTPS — belt-and-suspenders check on top of the fetch package's own check.
	if !strings.HasPrefix(spec.URL, "https://") {
		return fmt.Errorf("plugin returned a non-HTTPS URL (%s) — refusing to proceed", spec.URL)
	}

	// All work happens inside a temp dir under ~/.nvy/tmp/ so we stay on the
	// same filesystem as the final destination, enabling atomic os.Rename.
	tmpDir, err := env.MkTempDir()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	// A defer alone doesn't run if the user hits Ctrl-C mid-download, which would
	// leave the (potentially large) staging dir behind. Trap the interrupt, clean
	// up, and re-raise the default behaviour so the exit status is still correct.
	stopSignals := trapInterrupt(func() { _ = os.RemoveAll(tmpDir) })
	defer stopSignals()

	archivePath := filepath.Join(tmpDir, "archive.tar.gz")

	// ── Step 1: Download ────────────────────────────────────────────────────
	fmt.Printf("downloading %s %s\n", tool, ver)
	fmt.Printf("  from %s\n", spec.URL)
	if err := fetch.Download(spec.URL, archivePath); err != nil {
		return fmt.Errorf("download failed: %w", err)
	}

	// ── Step 2: Verify checksum ─────────────────────────────────────────────
	if spec.SkipChecksum {
		// The plugin opts out only when upstream publishes no checksum at all;
		// integrity then rests on fetch's strict HTTPS/TLS enforcement.
		fmt.Printf("no upstream checksum published — integrity verified via HTTPS/TLS only\n")
	} else {
		sha256, err := fetch.ResolveChecksum(spec.SHA256, spec.ChecksumURL, spec.ChecksumFilename)
		if err != nil {
			return fmt.Errorf("fetching checksum: %w", err)
		}
		fmt.Printf("verifying checksum\n")
		if err := fetch.VerifySHA256(archivePath, sha256); err != nil {
			return err
		}
		fmt.Printf("  checksum OK\n")
	}

	// ── Step 3: Extract ─────────────────────────────────────────────────────
	fmt.Printf("extracting\n")
	extractDir := filepath.Join(tmpDir, "extracted")
	// Some runtimes ship a bare binary with no bin/ directory; ExtractSubdir
	// redirects the payload under <install>/<subdir> so shims can find it.
	extractInto := extractDir
	if spec.ExtractSubdir != "" {
		extractInto = filepath.Join(extractDir, spec.ExtractSubdir)
	}
	if err := archive.ExtractTarGz(archivePath, extractInto, spec.StripComponents); err != nil {
		return fmt.Errorf("extraction failed: %w", err)
	}

	// ── Step 4: Atomic install ──────────────────────────────────────────────
	if err := env.AtomicInstall(extractDir, installDir); err != nil {
		return fmt.Errorf("install failed: %w", err)
	}

	fmt.Printf("installed %s %s\n", tool, ver)
	fmt.Printf("  run: nvy global %s %s\n", tool, ver)
	return nil
}

// trapInterrupt runs cleanup once if the process receives SIGINT or SIGTERM, then
// exits with the conventional 128+signal status. It returns a stop function that
// unregisters the handler; call it (via defer) so a normal return doesn't leave a
// goroutine or signal registration dangling.
func trapInterrupt(cleanup func()) (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig, ok := <-ch
		if !ok {
			return // channel closed by stop() — normal completion
		}
		cleanup()
		fmt.Fprintf(os.Stderr, "\ninterrupted (%s) — cleaned up staging files\n", sig)
		if s, ok := sig.(syscall.Signal); ok {
			os.Exit(128 + int(s))
		}
		os.Exit(1)
	}()
	return func() {
		signal.Stop(ch)
		close(ch)
	}
}
