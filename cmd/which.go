package cmd

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/trevorphillipscoding/nvy/internal/env"
	"github.com/trevorphillipscoding/nvy/internal/shim"
	"github.com/trevorphillipscoding/nvy/internal/state"
)

var whichCmd = &cobra.Command{
	Use:   "which <binary>",
	Short: "Show the real path a shimmed binary resolves to",
	Long: `Print the absolute path that a managed binary currently resolves to.

This performs the exact same resolution the shim does when you run the binary
(local .<tool>-version, then the global default), so it answers "which version
would run right now, and where does it live on disk?".

Examples:
  nvy which go
  nvy which node`,
	Args: cobra.ExactArgs(1),
	RunE: runWhich,
}

func runWhich(_ *cobra.Command, args []string) error {
	binary := args[0]

	tool, ok := state.LookupShim(binary)
	if !ok {
		return fmt.Errorf("no shim registered for %q — run: nvy global <tool> <version>", binary)
	}

	version, err := shim.ResolveVersion(tool)
	if err != nil {
		return err
	}

	binPath := filepath.Join(env.RuntimeBinDir(tool, version), binary)
	if _, err := os.Stat(binPath); err != nil {
		return fmt.Errorf(
			"%s resolves to %s %s but %s is missing — run: nvy install %s %s",
			binary, tool, version, binPath, tool, version)
	}

	fmt.Println(binPath)
	return nil
}
