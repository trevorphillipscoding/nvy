package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trevorphillipscoding/nvy/internal/env"
	"github.com/trevorphillipscoding/nvy/internal/state"
)

// setupInstalledTool creates a fake installed runtime under NVY_DIR, registers
// its shim, and (optionally) sets it as the global version. It chdirs to a clean
// temp directory so a stray .<tool>-version file in the real cwd can't leak into
// resolution during the test.
func setupInstalledTool(t *testing.T, tool, version string, binaries ...string) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("NVY_DIR", base)
	t.Chdir(t.TempDir()) // clean cwd with no version-pin files

	binDir := env.RuntimeBinDir(tool, version)
	if err := os.MkdirAll(binDir, 0750); err != nil {
		t.Fatal(err)
	}
	for _, b := range binaries {
		if err := os.WriteFile(filepath.Join(binDir, b), []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := state.RegisterShims(tool, binaries); err != nil {
		t.Fatal(err)
	}
	if err := state.SetGlobal(tool, version); err != nil {
		t.Fatal(err)
	}
}

// captureStdout runs fn with os.Stdout redirected and returns what it wrote.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	fn()
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

func TestRunWhich_ResolvesToInstalledPath(t *testing.T) {
	setupInstalledTool(t, "go", "1.22.1", "go", "gofmt")

	out := captureStdout(t, func() {
		if err := runWhich(nil, []string{"go"}); err != nil {
			t.Fatalf("runWhich: %v", err)
		}
	})

	want := env.RuntimeBinDir("go", "1.22.1") + "/go"
	if strings.TrimSpace(out) != want {
		t.Errorf("runWhich(go) = %q; want %q", strings.TrimSpace(out), want)
	}
}

func TestRunWhich_UnregisteredBinary(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())
	if err := runWhich(nil, []string{"nope"}); err == nil {
		t.Error("expected error for unregistered binary, got nil")
	}
}

func TestCurrentLine_GlobalSource(t *testing.T) {
	setupInstalledTool(t, "go", "1.22.1", "go")

	cwd, _ := os.Getwd()
	line, configured := currentLine("go", cwd)
	if !configured {
		t.Fatal("expected go to be configured")
	}
	if !strings.Contains(line, "1.22.1") || !strings.Contains(line, "global") {
		t.Errorf("currentLine = %q; want it to mention 1.22.1 and global", line)
	}
}

func TestCurrentLine_LocalOverridesGlobal(t *testing.T) {
	setupInstalledTool(t, "go", "1.22.1", "go")

	// Pin a directory-local version equal to the installed one so resolution
	// still succeeds, but the source should now read as local.
	cwd, _ := os.Getwd()
	if err := os.WriteFile(filepath.Join(cwd, ".go-version"), []byte("1.22.1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	line, configured := currentLine("go", cwd)
	if !configured {
		t.Fatal("expected go to be configured")
	}
	if !strings.Contains(line, "local") {
		t.Errorf("currentLine = %q; want it to report a local source", line)
	}
}

func TestCurrentLine_Unconfigured(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())
	t.Chdir(t.TempDir())
	if _, configured := currentLine("go", "."); configured {
		t.Error("expected go to be unconfigured with empty state")
	}
}
