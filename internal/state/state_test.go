package state

import (
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/trevorphillipscoding/nvy/internal/env"
)

// TestSetGlobal_ConcurrentNoLostUpdates spawns many goroutines that each write a
// distinct tool. Without the state lock the load→mutate→save cycles interleave and
// writes are lost; with it, every entry must survive.
func TestSetGlobal_ConcurrentNoLostUpdates(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())

	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tool := fmt.Sprintf("tool%02d", i)
			if err := SetGlobal(tool, "1.0.0"); err != nil {
				t.Errorf("SetGlobal(%s): %v", tool, err)
			}
		}(i)
	}
	wg.Wait()

	all, err := AllGlobals()
	if err != nil {
		t.Fatalf("AllGlobals: %v", err)
	}
	if len(all) != n {
		t.Fatalf("expected %d tools after concurrent writes, got %d: %v", n, len(all), all)
	}
}

func TestSetAndGetGlobal(t *testing.T) {
	// Redirect ~/.nvy to a temp dir so tests don't touch real state.
	tmp := t.TempDir()
	t.Setenv("NVY_DIR", tmp)

	if err := SetGlobal("go", "1.22.1"); err != nil {
		t.Fatalf("SetGlobal: %v", err)
	}
	if err := SetGlobal("node", "20.11.1"); err != nil {
		t.Fatalf("SetGlobal: %v", err)
	}

	v, ok := GetGlobal("go")
	if !ok || v != "1.22.1" {
		t.Errorf("GetGlobal(go) = %q, %v; want 1.22.1, true", v, ok)
	}

	v, ok = GetGlobal("node")
	if !ok || v != "20.11.1" {
		t.Errorf("GetGlobal(node) = %q, %v; want 20.11.1, true", v, ok)
	}

	_, ok = GetGlobal("python")
	if ok {
		t.Error("GetGlobal for unset tool should return ok=false")
	}
}

func TestAllGlobals(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())

	if err := SetGlobal("go", "1.22.1"); err != nil {
		t.Fatal(err)
	}
	if err := SetGlobal("node", "20.0.0"); err != nil {
		t.Fatal(err)
	}

	all, err := AllGlobals()
	if err != nil {
		t.Fatalf("AllGlobals: %v", err)
	}
	if all["go"] != "1.22.1" {
		t.Errorf("expected go=1.22.1, got %s", all["go"])
	}
	if all["node"] != "20.0.0" {
		t.Errorf("expected node=20.0.0, got %s", all["node"])
	}
}

func TestLoadMissingFile(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())

	// Should not error when global.json doesn't exist yet.
	all, err := AllGlobals()
	if err != nil {
		t.Fatalf("AllGlobals on missing file: %v", err)
	}
	if len(all) != 0 {
		t.Errorf("expected empty state, got %v", all)
	}
}

func TestAtomicWrite(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())

	if err := SetGlobal("go", "1.22.1"); err != nil {
		t.Fatal(err)
	}

	// Verify the file was written.
	if _, err := os.Stat(env.GlobalStatePath()); err != nil {
		t.Fatalf("global.json not created: %v", err)
	}

	// Overwrite should work cleanly.
	if err := SetGlobal("go", "1.21.0"); err != nil {
		t.Fatalf("SetGlobal overwrite: %v", err)
	}
	v, _ := GetGlobal("go")
	if v != "1.21.0" {
		t.Errorf("expected 1.21.0 after overwrite, got %s", v)
	}
}

func TestDeleteGlobal(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())

	if err := SetGlobal("go", "1.22.1"); err != nil {
		t.Fatal(err)
	}
	if err := SetGlobal("node", "20.0.0"); err != nil {
		t.Fatal(err)
	}

	if err := DeleteGlobal("go"); err != nil {
		t.Fatalf("DeleteGlobal: %v", err)
	}

	_, ok := GetGlobal("go")
	if ok {
		t.Error("go should be absent after DeleteGlobal")
	}

	// node must still be present.
	v, ok := GetGlobal("node")
	if !ok || v != "20.0.0" {
		t.Errorf("node should still be set, got %q %v", v, ok)
	}
}

func TestDeleteGlobal_Noop(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())

	// Deleting a tool that was never set should not error.
	if err := DeleteGlobal("python"); err != nil {
		t.Errorf("DeleteGlobal on unset tool: %v", err)
	}
}

func TestRegisterAndLookupShims(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())

	if _, err := RegisterShims("go", []string{"go", "gofmt"}); err != nil {
		t.Fatalf("RegisterShims: %v", err)
	}

	tool, ok := LookupShim("go")
	if !ok || tool != "go" {
		t.Errorf("LookupShim(go) = %q, %v; want go, true", tool, ok)
	}

	tool, ok = LookupShim("gofmt")
	if !ok || tool != "go" {
		t.Errorf("LookupShim(gofmt) = %q, %v; want go, true", tool, ok)
	}

	_, ok = LookupShim("node")
	if ok {
		t.Error("LookupShim(node) should return false for unregistered binary")
	}
}

func TestUnregisterShims(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())

	if _, err := RegisterShims("go", []string{"go", "gofmt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterShims("node", []string{"node", "npm"}); err != nil {
		t.Fatal(err)
	}

	removed, err := UnregisterShims("go")
	if err != nil {
		t.Fatalf("UnregisterShims: %v", err)
	}
	if len(removed) != 2 {
		t.Errorf("expected 2 removed, got %d: %v", len(removed), removed)
	}
	if !slices.Contains(removed, "go") || !slices.Contains(removed, "gofmt") {
		t.Errorf("expected [go gofmt] in removed list, got %v", removed)
	}

	// go shims should be gone.
	if _, ok := LookupShim("go"); ok {
		t.Error("go shim should be removed")
	}
	if _, ok := LookupShim("gofmt"); ok {
		t.Error("gofmt shim should be removed")
	}

	// node shims should still be present.
	if tool, ok := LookupShim("node"); !ok || tool != "node" {
		t.Errorf("node shim should still be present, got %q %v", tool, ok)
	}
}

func TestRegisterShims_ReportsCollisions(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())

	// First tool claims "shared" and "onlyA".
	if _, err := RegisterShims("toolA", []string{"shared", "onlyA"}); err != nil {
		t.Fatal(err)
	}

	// Second tool also ships "shared" — that's a takeover — plus its own "onlyB".
	conflicts, err := RegisterShims("toolB", []string{"shared", "onlyB"})
	if err != nil {
		t.Fatalf("RegisterShims: %v", err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("expected exactly 1 conflict, got %d: %v", len(conflicts), conflicts)
	}
	if conflicts[0].Binary != "shared" || conflicts[0].PreviousOwner != "toolA" {
		t.Errorf("conflict = %+v; want {Binary:shared PreviousOwner:toolA}", conflicts[0])
	}

	// After the takeover, "shared" resolves to toolB.
	if owner, _ := LookupShim("shared"); owner != "toolB" {
		t.Errorf("LookupShim(shared) = %q; want toolB", owner)
	}

	// Re-registering the same binaries for the same tool is not a collision.
	conflicts, err = RegisterShims("toolB", []string{"shared", "onlyB"})
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 0 {
		t.Errorf("re-registering same tool should report no conflicts, got %v", conflicts)
	}
}

func TestUnregisterShims_Noop(t *testing.T) {
	t.Setenv("NVY_DIR", t.TempDir())

	// Unregistering a tool with no shims should return nil, nil.
	removed, err := UnregisterShims("python")
	if err != nil {
		t.Errorf("UnregisterShims on unregistered tool: %v", err)
	}
	if len(removed) != 0 {
		t.Errorf("expected empty removed list, got %v", removed)
	}
}
