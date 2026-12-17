#!/usr/bin/env bash
set -euo pipefail

ROOT="$(git rev-parse --show-toplevel 2>/dev/null)" || {
  echo "Run this script from inside a Loom checkout." >&2
  exit 2
}
cd "$ROOT"

ENV_FILE="${1:-loom.env}"
if [[ ! -f "$ENV_FILE" ]]; then
  echo "Missing model config file: $ENV_FILE" >&2
  echo "Create an untracked file based on docs/INTERVIEW_DEMO.md." >&2
  exit 2
fi

if ! git check-ignore -q "$ENV_FILE"; then
  echo "Refusing to use $ENV_FILE: it is not ignored by Git." >&2
  echo "Keep model credentials out of version control." >&2
  exit 2
fi

has_config_value() {
  local key="$1"
  if [[ -n "${!key:-}" ]]; then
    return 0
  fi
  grep -Eq "^[[:space:]]*${key}[[:space:]]*=[[:space:]]*[^[:space:]#]+" "$ENV_FILE"
}

if ! has_config_value LOOM_API_KEY; then
  echo "LOOM_API_KEY is missing from the environment and $ENV_FILE." >&2
  exit 2
fi

GO_VERSION="$(go version | awk '{print $3}')"
if [[ "$GO_VERSION" != "go1.27.3" ]]; then
  echo "Expected Go 1.27.3; found $GO_VERSION." >&2
  exit 2
fi

echo "== Go toolchain =="
go version

echo "== Vet =="
go vet ./...

echo "== Race-enabled root test suite =="
go test -race ./...

echo "== Build CLI commands =="
go build ./cmd/loom ./cmd/plugin-demo

echo "== Verify the interview fixture starts with the intended defect =="
fixture_output="$(mktemp)"
trap 'rm -f "$fixture_output"' EXIT
if (cd examples/interview-workspace && go test ./...) >"$fixture_output" 2>&1; then
  cat "$fixture_output"
  echo "Fixture unexpectedly passes; the demo no longer starts from a failing test." >&2
  exit 1
fi
cat "$fixture_output"
if ! grep -Fq 'Backoff(1)' "$fixture_output"; then
  echo "Fixture failed, but not for the expected Backoff(1) assertion." >&2
  exit 1
fi

echo
echo "Preflight passed. This does not call the model API or prove a real Agent run."
echo "Next: follow docs/INTERVIEW_DEMO.md using the disposable interview workspace."
