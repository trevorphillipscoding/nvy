#!/usr/bin/env bash
#
# local-test.sh — end-to-end smoke test for the nvy CLI.
#
# What it does:
#   1. Static checks : go build, go vet, go test -race, golangci-lint (if present)
#   2. Offline E2E   : drives every CLI command against an ISOLATED sandbox
#                      (NVY_DIR points at a temp dir, never your real ~/.nvy).
#                      Uses fabricated "fake" runtimes so it needs no network
#                      and is fully deterministic.
#   3. --full (opt-in): additionally performs a REAL network install of Go,
#                      activates it, execs it, and uninstalls it.
#
# Your real ~/.nvy is never read or modified. The sandbox is removed on exit.
#
# Usage:
#   scripts/local-test.sh            # static checks + offline E2E
#   scripts/local-test.sh --full     # also run the real network install test
#   scripts/local-test.sh --no-lint  # skip golangci-lint
#   NVY_TEST_GO=/path/to/go scripts/local-test.sh   # force a specific toolchain
#
set -uo pipefail

# ── Options ───────────────────────────────────────────────────────────────────
RUN_FULL=0
RUN_LINT=1
for arg in "$@"; do
	case "$arg" in
	--full) RUN_FULL=1 ;;
	--no-lint) RUN_LINT=0 ;;
	-h | --help)
		sed -n '2,30p' "$0" | sed 's/^#//'
		exit 0
		;;
	*)
		echo "unknown option: $arg (try --help)" >&2
		exit 2
		;;
	esac
done

# ── Locate the repo root (script lives in <repo>/scripts) ─────────────────────
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO"

# ── Colours (only when writing to a terminal) ─────────────────────────────────
if [ -t 1 ]; then
	RED=$'\033[31m'; GREEN=$'\033[32m'; YELLOW=$'\033[33m'; BOLD=$'\033[1m'; RESET=$'\033[0m'
else
	RED=; GREEN=; YELLOW=; BOLD=; RESET=
fi

PASSED=0
FAILED=0

section() { printf "\n${BOLD}== %s ==${RESET}\n" "$1"; }
pass() { printf "  ${GREEN}✓${RESET} %s\n" "$1"; PASSED=$((PASSED + 1)); }
fail() {
	printf "  ${RED}✗${RESET} %s\n" "$1"
	FAILED=$((FAILED + 1))
	if [ -s "$OUT" ]; then sed 's/^/      | /' "$OUT"; fi
}
skip() { printf "  ${YELLOW}∅${RESET} %s\n" "$1"; }

# ── Pick a Go toolchain that satisfies go.mod (needs >= 1.25) ──────────────────
# Preference: $NVY_TEST_GO → newest managed go under ~/.nvy → system go.
go_ok() { # arg: path to a go binary. Returns 0 if version >= 1.25.
	local v maj min rest
	v="$("$1" version 2>/dev/null | awk '{print $3}' | sed 's/^go//')" || return 1
	[ -n "$v" ] || return 1
	maj="${v%%.*}"; rest="${v#*.}"; min="${rest%%.*}"
	[ "$maj" -gt 1 ] 2>/dev/null && return 0
	[ "$maj" -eq 1 ] 2>/dev/null && [ "$min" -ge 25 ] 2>/dev/null && return 0
	return 1
}

pick_go() {
	if [ -n "${NVY_TEST_GO:-}" ] && go_ok "$NVY_TEST_GO"; then echo "$NVY_TEST_GO"; return 0; fi
	local d
	for d in $(ls -d "$HOME"/.nvy/runtimes/go/*/ 2>/dev/null | sort -Vr); do
		if go_ok "${d}bin/go"; then echo "${d}bin/go"; return 0; fi
	done
	local sys; sys="$(command -v go 2>/dev/null || true)"
	if [ -n "$sys" ] && go_ok "$sys"; then echo "$sys"; return 0; fi
	return 1
}

GO="$(pick_go)" || {
	echo "${RED}error:${RESET} no Go toolchain >= 1.25 found." >&2
	echo "  go.mod requires it. Set NVY_TEST_GO=/path/to/go or install one under ~/.nvy." >&2
	exit 1
}
export GOTOOLCHAIN=local
export PATH="$(dirname "$GO"):$PATH" # so golangci-lint uses the same toolchain
echo "${BOLD}nvy local test${RESET}  (go: $("$GO" version | awk '{print $3}'), repo: $REPO)"

# ── Isolated sandbox — the whole point: never touch the real ~/.nvy ───────────
SANDBOX="$(mktemp -d "${TMPDIR:-/tmp}/nvy-localtest.XXXXXX")"
# Canonicalise: a trailing slash in $TMPDIR can leave a "//" in the path, which
# the binary's filepath.Join collapses — normalise here so path assertions match.
SANDBOX="$(cd "$SANDBOX" && pwd)"
export NVY_DIR="$SANDBOX/root"
# The binary's base name MUST be "nvy": when invoked under any other name the
# program acts as a shim (that's how ~/.nvy/shims/go dispatches). Keep it in its
# own dir so the name is exactly "nvy".
NVY="$SANDBOX/bin/nvy"
mkdir -p "$SANDBOX/bin"
OUT="$SANDBOX/.last-output"
PROJECT="$SANDBOX/project" # clean cwd for version-file-sensitive commands
mkdir -p "$PROJECT"

cleanup() { rm -rf "$SANDBOX"; }
trap cleanup EXIT

# ── Assertion helpers ─────────────────────────────────────────────────────────
# Each runs a command capturing combined output to $OUT, then checks a condition.
run() { "$@" >"$OUT" 2>&1; } # preserves exit code

assert_ok() { # desc, cmd...
	local desc="$1"; shift
	if run "$@"; then pass "$desc"; else fail "$desc [exit $?]"; fi
}
assert_fail() { # desc, cmd...  (expects NON-zero exit)
	local desc="$1"; shift
	if run "$@"; then fail "$desc [expected failure but succeeded]"; else pass "$desc"; fi
}
assert_contains() { # desc, needle, cmd...
	local desc="$1" needle="$2"; shift 2
	run "$@" || true
	if grep -qF -- "$needle" "$OUT"; then pass "$desc"; else fail "$desc [output missing: '$needle']"; fi
}
assert_equals() { # desc, expected, cmd...
	local desc="$1" want="$2"; shift 2
	local got; got="$("$@" 2>/dev/null)"
	if [ "$got" = "$want" ]; then pass "$desc"; else printf '%s\n' "$got" >"$OUT"; fail "$desc [want '$want']"; fi
}

# fake_runtime <tool> <version> <bin1> [bin2...] — fabricate an installed runtime
# under the sandbox so state/shim commands can be tested with no network. Each
# fake binary is a shell script that echoes its own identity and args.
fake_runtime() {
	local tool="$1" version="$2"; shift 2
	local bindir="$NVY_DIR/runtimes/$tool/$version/bin" b
	mkdir -p "$bindir"
	for b in "$@"; do
		printf '#!/bin/sh\necho "fake-%s %s args: $*"\n' "$b" "$version" >"$bindir/$b"
		chmod +x "$bindir/$b"
	done
}

# ══════════════════════════════════════════════════════════════════════════════
# Phase 1 — Static checks
# ══════════════════════════════════════════════════════════════════════════════
section "Static checks"
assert_ok   "go build ./..."       "$GO" build ./...
assert_ok   "go vet ./..."         "$GO" vet ./...
assert_ok   "go test -race ./..."  "$GO" test -race ./...
if [ "$RUN_LINT" -eq 1 ]; then
	if command -v golangci-lint >/dev/null 2>&1; then
		assert_ok "golangci-lint run" golangci-lint run ./...
	else
		skip "golangci-lint not installed — skipping (install it or pass --no-lint)"
	fi
fi

# Build the binary we'll drive for the CLI tests.
if "$GO" build -o "$NVY" . ; then
	pass "built test binary"
else
	fail "building test binary — aborting CLI tests"
	printf "\nResults: ${GREEN}%d passed${RESET}, ${RED}%d failed${RESET}\n" "$PASSED" "$FAILED"
	exit 1
fi

# From here on, run inside the clean project dir so a stray .<tool>-version file
# in the repo can't leak into resolution.
cd "$PROJECT"

# ══════════════════════════════════════════════════════════════════════════════
# Phase 2 — Offline end-to-end CLI (fabricated runtimes, no network)
# ══════════════════════════════════════════════════════════════════════════════
section "CLI: empty state"
assert_contains "current: reports nothing configured" "no versions configured" "$NVY" current
assert_contains "list: reports none installed"        "none installed"         "$NVY" list
assert_fail     "which: errors when no shim exists"    "$NVY" which go

section "CLI: help & metadata"
assert_contains "help lists new commands (which)"    "which"    "$NVY" --help
assert_contains "help lists new commands (current)"  "current"  "$NVY" --help
assert_contains "help lists new commands (exec)"     "exec"     "$NVY" --help
assert_contains "help lists new commands (versions)" "versions" "$NVY" --help
assert_ok       "version flag works"                 "$NVY" --version

section "CLI: activate a (fake) runtime"
fake_runtime go 9.9.9 go gofmt
assert_contains "global: activates go 9.9.9"      "now using go 9.9.9" "$NVY" global go 9.9.9
assert_contains "list: shows go as global"        "global"             "$NVY" list
assert_contains "current: shows resolved version" "9.9.9"              "$NVY" current go
assert_contains "current: shows global source"    "global"             "$NVY" current go
assert_equals   "which: prints exact install path" "$NVY_DIR/runtimes/go/9.9.9/bin/go" "$NVY" which go

section "CLI: exec (resolves + runs the real binary)"
assert_contains "exec go: runs the resolved binary" "fake-go 9.9.9"        "$NVY" exec go version
assert_contains "exec passes args through"          "args: build ./..."    "$NVY" exec go build ./...
assert_contains "exec passes flags through"         "args: --version"      "$NVY" exec go --version

section "CLI: local pin overrides global"
assert_ok       "local: writes .go-version"        "$NVY" local go 9.9.9
assert_contains "current: source flips to local"   "local"  "$NVY" current go
rm -f "$PROJECT/.go-version"

section "CLI: cross-tool shim collision warning"
# node's fake runtime also ships a 'gofmt' — activating it must steal 'gofmt'
# from go and warn about the takeover instead of doing it silently. The takeover
# only happens on the FIRST activation, so inspect a single run's output.
fake_runtime node 9.9.9 node gofmt
run "$NVY" global node 9.9.9 || true
if grep -qF "now resolves to node" "$OUT"; then pass "global node: warns 'gofmt' now resolves to node"; else fail "collision warning missing"; fi
if grep -qF "was: go" "$OUT"; then pass "collision warning names the previous owner (go)"; else fail "collision warning missing 'was: go'"; fi

section "CLI: uninstall cleans up"
assert_contains "uninstall: removes go 9.9.9" "uninstalled go 9.9.9" "$NVY" uninstall go 9.9.9
assert_fail     "which go: fails after uninstall" "$NVY" which go

section "CLI: error handling"
assert_fail "install with no version"      "$NVY" install go
assert_fail "global with unknown runtime"  "$NVY" global definitelynotareal 1.0.0
assert_fail "exec with no binary"          "$NVY" exec
assert_fail "versions with unknown tool"   "$NVY" versions definitelynotareal

# ══════════════════════════════════════════════════════════════════════════════
# Phase 3 — Real network install (opt-in via --full)
# ══════════════════════════════════════════════════════════════════════════════
if [ "$RUN_FULL" -eq 1 ]; then
	section "Full: real network install of Go"
	# Discover the newest installable Go version from the live release index.
	TOP="$("$NVY" versions go 2>/dev/null | awk 'NR>1 {gsub(/[* ]/, ""); if ($0 != "") {print; exit}}')"
	if [ -z "$TOP" ]; then
		fail "versions go: could not fetch any version (network?)"
	else
		pass "versions go: newest available is $TOP"
		assert_contains "install go $TOP (download+verify+extract)" "installed go $TOP" "$NVY" install go "$TOP"
		assert_contains "global go $TOP"                            "now using go $TOP" "$NVY" global go "$TOP"
		assert_contains "exec go version → real Go banner"          "go version go$TOP" "$NVY" exec go version
		assert_contains "versions go: marks $TOP installed"         "* $TOP"            "$NVY" versions go
		assert_contains "uninstall go $TOP"                         "uninstalled go $TOP" "$NVY" uninstall go "$TOP"
	fi
else
	section "Full network install"
	skip "skipped — re-run with --full to download and install a real Go toolchain"
fi

# ── Summary ───────────────────────────────────────────────────────────────────
printf "\n${BOLD}Results:${RESET} ${GREEN}%d passed${RESET}, ${RED}%d failed${RESET}  (sandbox: %s, removed on exit)\n" \
	"$PASSED" "$FAILED" "$NVY_DIR"
[ "$FAILED" -eq 0 ]
