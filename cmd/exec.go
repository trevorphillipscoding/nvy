package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/trevorphillipscoding/nvy/internal/shim"
)

var execCmd = &cobra.Command{
	Use:   "exec <binary> [args...]",
	Short: "Run a managed binary through nvy without needing shims on PATH",
	Long: `Resolve a managed binary to the active version and run it directly.

This is the same resolution the shims perform, but invoked explicitly — handy
when ~/.nvy/shims is not on your PATH, or in scripts that want to pin behaviour
to nvy regardless of PATH order.

All arguments after the binary are passed through untouched, including flags:

  nvy exec go build ./...
  nvy exec node --version
  nvy exec python -c 'print(1)'`,
	// Pass every token after "exec" straight through so flags like --version are
	// handed to the target binary instead of being parsed by cobra.
	DisableFlagParsing: true,
	RunE:               runExec,
}

func runExec(cmd *cobra.Command, args []string) error {
	// With flag parsing disabled we must handle help ourselves.
	if len(args) == 0 {
		return fmt.Errorf("usage: nvy exec <binary> [args...]")
	}
	if args[0] == "-h" || args[0] == "--help" {
		return cmd.Help()
	}

	// shim.Run replaces this process via syscall.Exec on success and calls
	// os.Exit on failure, so control never returns past this point.
	shim.Run(args[0], args[1:])
	return nil
}
