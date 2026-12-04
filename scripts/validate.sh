#!/usr/bin/env bash
# Run Loom's CI-equivalent checks locally and preserve an auditable report.
# Usage: bash scripts/validate.sh
set -uo pipefail

ROOT="$(git rev-parse --show-toplevel 2>/dev/null)" || {
  echo "error: run this script from inside a Loom git checkout" >&2
  exit 2
}
cd "$ROOT"

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="${LOOM_VALIDATION_DIR:-$ROOT/.loom-validation/$STAMP}"
mkdir -p "$OUT_DIR"
SUMMARY="$OUT_DIR/summary.txt"
: > "$SUMMARY"

record() { printf '%s\n' "$*" | tee -a "$SUMMARY"; }

record "Loom validation report"
record "timestamp_utc=$STAMP"
record "repository=$ROOT"
record "git_sha=$(git rev-parse HEAD 2>/dev/null || echo unavailable)"
record "git_branch=$(git branch --show-current 2>/dev/null || echo detached)"
if git diff --quiet && git diff --cached --quiet; then
  record "working_tree=clean (untracked files may still exist)"
else
  record "working_tree=modified"
fi
record "go_version=$(go version 2>&1 || true)"
record "go_env_goos=$(go env GOOS 2>/dev/null || echo unavailable)"
record "go_env_goarch=$(go env GOARCH 2>/dev/null || echo unavailable)"
record "host=$(uname -srm 2>/dev/null || echo unavailable)"
record "output_dir=$OUT_DIR"
record ""

TOTAL=0
FAILED=0
run_check() {
  local name="$1"
  shift
  local log="$OUT_DIR/$name.log"
  TOTAL=$((TOTAL + 1))
  record "===== [$TOTAL] $name: $* ====="
  set +e
  "$@" 2>&1 | tee "$log"
  local rc=${PIPESTATUS[0]}
  set -e
  record "result=$name exit_code=$rc log=$log"
  record ""
  if [[ "$rc" -ne 0 ]]; then FAILED=$((FAILED + 1)); fi
}

check_gofmt() {
  local files
  files="$(git ls-files '*.go')"
  if [[ -z "$files" ]]; then
    echo "No tracked Go files found."
    return 0
  fi
  # Repository paths are expected not to contain newlines.
  local unformatted
  unformatted="$(printf '%s\n' "$files" | xargs -r gofmt -l)"
  if [[ -n "$unformatted" ]]; then
    echo "Go files requiring gofmt:"
    printf '%s\n' "$unformatted"
    return 1
  fi
  echo "All tracked Go files are gofmt-clean."
}

set -e
run_check "gofmt" check_gofmt
run_check "go-vet" go vet ./...
run_check "go-test-race" go test -race ./...
run_check "go-build" go build ./cmd/loom ./cmd/plugin-demo

# Match the repository CI cross-build matrix (CGO-free).
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  goos="${target%/*}"
  goarch="${target#*/}"
  run_check "build-$goos-$goarch" env GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 go build ./cmd/loom ./cmd/plugin-demo
done

record "===== FINAL ====="
record "checks_total=$TOTAL"
record "checks_failed=$FAILED"
if [[ "$FAILED" -eq 0 ]]; then
  record "overall=PASS"
  echo "Loom validation passed. Report: $SUMMARY"
  exit 0
fi
record "overall=FAIL"
echo "Loom validation failed ($FAILED/$TOTAL). Report: $SUMMARY" >&2
exit 1
