// Package state manages nvy's persistent state.
//
// global.json  — active global version per tool:  {"versions": {"go": "1.22.1"}}
// owners.json  — which tool owns each binary:     {"go": "go", "gofmt": "go", "node": "node"}
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/trevorphillipscoding/nvy/internal/env"
)

// globalState is the in-memory representation of global.json.
type globalState struct {
	Versions map[string]string `json:"versions"`
}

// SetGlobal writes tool → version into global.json.
func SetGlobal(tool, version string) error {
	return withLock(func() error {
		s, err := load()
		if err != nil {
			return err
		}
		s.Versions[tool] = version
		return save(s)
	})
}

// GetGlobal returns the currently active global version for tool, and whether one is set.
//
// A missing state file legitimately means "nothing set" and returns ("", false).
// A corrupt/unreadable file is different: silently returning ("", false) would make
// a broken install look like an unconfigured one ("go: command not found" with no
// hint why). We can't change the signature without churning every caller, so we
// warn to stderr and still report "not set".
func GetGlobal(tool string) (version string, ok bool) {
	s, err := load()
	if err != nil {
		warnCorruptState(env.GlobalStatePath(), err)
		return "", false
	}
	v, ok := s.Versions[tool]
	return v, ok
}

// AllGlobals returns the full tool → version map.
func AllGlobals() (map[string]string, error) {
	s, err := load()
	if err != nil {
		return nil, err
	}
	// Return a copy so callers can't mutate internal state.
	out := make(map[string]string, len(s.Versions))
	for k, v := range s.Versions {
		out[k] = v
	}
	return out, nil
}

// DeleteGlobal removes tool from global.json. It is a no-op if tool has no entry.
func DeleteGlobal(tool string) error {
	return withLock(func() error {
		s, err := load()
		if err != nil {
			return err
		}
		delete(s.Versions, tool)
		return save(s)
	})
}

// ── Owner tracking ───────────────────────────────────────────────────────────
// owners.json maps binary name → canonical plugin name.
// e.g. {"go": "go", "gofmt": "go", "node": "node", "npm": "node"}
// Updated each time "nvy global" is run.

type ownerState struct {
	Owners map[string]string `json:"owners"`
}

// ShimConflict records a binary whose ownership was reassigned from one tool to
// another during RegisterShims — i.e. two runtimes ship a binary with the same
// name (e.g. both provide "python"). The binary now resolves to the newly
// registered tool, shadowing the previous owner. Callers surface these so the
// takeover is visible instead of silent.
type ShimConflict struct {
	Binary        string // the colliding binary name, e.g. "python"
	PreviousOwner string // the tool that owned it before, e.g. "python"
}

// RegisterShims records that each binary in binaries belongs to tool.
// Existing entries for other tools are preserved; only this tool's entries are updated.
//
// It returns any conflicts: binaries that were previously owned by a *different*
// tool and have now been re-pointed to tool. Re-registering a binary the same
// tool already owned is not a conflict.
func RegisterShims(tool string, binaries []string) ([]ShimConflict, error) {
	var conflicts []ShimConflict
	err := withLock(func() error {
		s, err := loadOwners()
		if err != nil {
			return err
		}
		// Recompute from scratch each attempt so a lock retry can't accumulate
		// duplicate conflict entries.
		conflicts = conflicts[:0]
		for _, b := range binaries {
			if prev, ok := s.Owners[b]; ok && prev != tool {
				conflicts = append(conflicts, ShimConflict{Binary: b, PreviousOwner: prev})
			}
			s.Owners[b] = tool
		}
		return saveOwners(s)
	})
	if err != nil {
		return nil, err
	}
	return conflicts, nil
}

// UnregisterShims removes all binaries owned by tool from owners.json.
// Returns the list of binary names removed.
func UnregisterShims(tool string) ([]string, error) {
	var removed []string
	err := withLock(func() error {
		s, err := loadOwners()
		if err != nil {
			return err
		}
		for bin, owner := range s.Owners {
			if owner == tool {
				removed = append(removed, bin)
				delete(s.Owners, bin)
			}
		}
		if len(removed) == 0 {
			return nil
		}
		return saveOwners(s)
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

// LookupShim returns the tool name that owns binary, e.g. "npm" → "node".
// Like GetGlobal, a corrupt owners.json is surfaced to stderr rather than silently
// masquerading as "no such shim".
func LookupShim(binary string) (tool string, ok bool) {
	s, err := loadOwners()
	if err != nil {
		warnCorruptState(ownersPath(), err)
		return "", false
	}
	t, ok := s.Owners[binary]
	return t, ok
}

// warnCorruptState prints a one-line diagnostic to stderr when a state file exists
// but can't be read or parsed. Best-effort: it never alters control flow.
func warnCorruptState(path string, err error) {
	fmt.Fprintf(os.Stderr, "nvy: warning: state file %s is unreadable (%v); treating as unset\n", path, err)
}

func ownersPath() string { return env.StateDir() + "/owners.json" }

func loadOwners() (*ownerState, error) {
	data, err := os.ReadFile(ownersPath())
	if errors.Is(err, os.ErrNotExist) {
		return &ownerState{Owners: map[string]string{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading owners: %w", err)
	}
	var s ownerState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parsing owners: %w", err)
	}
	if s.Owners == nil {
		s.Owners = map[string]string{}
	}
	return &s, nil
}

func saveOwners(s *ownerState) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(ownersPath()), 0700); err != nil {
		return err
	}
	tmp := ownersPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, ownersPath()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ── Global versions ──────────────────────────────────────────────────────────

// load reads global.json. Returns an empty state if the file does not yet exist.
func load() (*globalState, error) {
	data, err := os.ReadFile(env.GlobalStatePath())
	if errors.Is(err, os.ErrNotExist) {
		return &globalState{Versions: map[string]string{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading state: %w", err)
	}

	var s globalState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parsing state: %w", err)
	}
	if s.Versions == nil {
		s.Versions = map[string]string{}
	}
	return &s, nil
}

// save writes global.json atomically using a temp file + rename.
func save(s *globalState) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding state: %w", err)
	}

	path := env.GlobalStatePath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("creating state dir: %w", err)
	}

	// Write to a temp file first, then rename for atomicity.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return fmt.Errorf("writing state: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("committing state: %w", err)
	}
	return nil
}
