package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/trevorphillipscoding/nvy/internal/env"
	"github.com/trevorphillipscoding/nvy/internal/semver"
	"github.com/trevorphillipscoding/nvy/plugins"
)

var versionsInstalledOnly bool

var versionsCmd = &cobra.Command{
	Use:   "versions <tool>",
	Short: "List versions available to install for a tool",
	Long: `List every version a tool can install, newest first.

This queries the runtime's release index over the network, so it complements
"nvy list" (which shows only what is already installed). Versions you already
have are marked with "*".

Examples:
  nvy versions go
  nvy versions node
  nvy versions node --installed   # filter to just what's installed`,
	Args: cobra.ExactArgs(1),
	RunE: runVersions,
}

func init() {
	versionsCmd.Flags().BoolVar(&versionsInstalledOnly, "installed", false,
		"show only versions that are already installed")
}

func runVersions(_ *cobra.Command, args []string) error {
	p, err := plugins.Get(args[0])
	if err != nil {
		return err
	}
	tool := p.Name()

	available, err := p.AvailableVersions(env.OS(), env.Arch())
	if err != nil {
		return fmt.Errorf("fetching available %s versions: %w", tool, err)
	}
	if len(available) == 0 {
		fmt.Printf("no versions available for %s\n", tool)
		return nil
	}
	semver.SortStringsDesc(available)

	// Build a lookup of installed versions so we can mark them. A missing runtime
	// directory just means nothing is installed yet — not an error.
	installed := map[string]bool{}
	if vs, err := env.InstalledVersions(tool); err == nil {
		for _, v := range vs {
			installed[v] = true
		}
	}

	fmt.Printf("%s  (* = installed)\n", tool)
	for _, v := range available {
		if versionsInstalledOnly && !installed[v] {
			continue
		}
		prefix := "  "
		if installed[v] {
			prefix = "* "
		}
		fmt.Printf("  %s%s\n", prefix, v)
	}
	return nil
}
