package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/trevorphillipscoding/nvy/internal/shim"
	"github.com/trevorphillipscoding/nvy/internal/state"
	"github.com/trevorphillipscoding/nvy/plugins"
)

var currentCmd = &cobra.Command{
	Use:   "current [tool]",
	Short: "Show the active version for a tool (and where it came from)",
	Long: `Report which version is currently active and why.

Resolution order matches the shim: a .<tool>-version file (searched upward from
the current directory) wins over the global default set with "nvy global".

With no argument, every tool that has a version configured is listed.

Examples:
  nvy current          # all configured tools
  nvy current go
  nvy current node`,
	Args: cobra.MaximumNArgs(1),
	RunE: runCurrent,
}

func runCurrent(_ *cobra.Command, args []string) error {
	cwd, _ := os.Getwd()

	if len(args) == 1 {
		p, err := plugins.Get(args[0])
		if err != nil {
			return err
		}
		line, configured := currentLine(p.Name(), cwd)
		if !configured {
			return fmt.Errorf("no version configured for %s — set one: nvy global %s <version>", p.Name(), p.Name())
		}
		fmt.Println(line)
		return nil
	}

	// No tool given: report every tool that has a local or global setting.
	printed := false
	for _, name := range configuredTools(cwd) {
		if line, ok := currentLine(name, cwd); ok {
			fmt.Println(line)
			printed = true
		}
	}
	if !printed {
		fmt.Println("no versions configured — run: nvy global <tool> <version>")
	}
	return nil
}

// currentLine formats the active version for tool as a single display line and
// reports whether any version is configured at all. Source is shown so the user
// knows whether a directory-local pin is overriding their global default.
func currentLine(tool, cwd string) (line string, configured bool) {
	local := shim.FindLocalVersion(tool, cwd)
	_, hasGlobal := state.GetGlobal(tool)
	if local == "" && !hasGlobal {
		return "", false
	}

	source := "global"
	if local != "" {
		source = "local (." + tool + "-version)"
	}

	// ResolveVersion resolves the configured value against installed versions.
	// If it fails (configured but not installed), surface that rather than a path.
	resolved, err := shim.ResolveVersion(tool)
	if err != nil {
		return fmt.Sprintf("%-8s (%s) — not installed: %v", tool, source, err), true
	}
	return fmt.Sprintf("%-8s %s  (%s)", tool, resolved, source), true
}

// configuredTools returns the set of tools worth reporting in the no-arg case:
// every registered plugin plus any extra tool directory on disk that has a
// global or local version set. Order is stable (plugins first, then extras).
func configuredTools(cwd string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, p := range plugins.All() {
		add(p.Name())
	}
	for _, name := range extraToolsOnDisk(plugins.All()) {
		add(name)
	}
	// Include any tool that has a global entry but no plugin/dir (defensive).
	if globals, err := state.AllGlobals(); err == nil {
		for name := range globals {
			add(name)
		}
	}
	return out
}
