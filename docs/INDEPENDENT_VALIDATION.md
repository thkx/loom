# Independent validation

GitHub Actions is currently failing before runner allocation in this repository. That failure does not execute any Go command. This local path runs the same core checks on a developer-controlled macOS or Linux machine and records enough metadata to associate results with an exact commit.

## Run

From a clean Loom checkout:

```sh
git fetch origin
git checkout --detach <commit-sha-to-validate>
bash scripts/validate.sh
```

Use the exact PR head SHA when validating a PR. Do not validate a moving branch name and later assume the result applies to a newer commit.

Requirements:
- Bash
- Git
- The Go version declared in `go.mod` (currently Go 1.27.3)
- Network access to download Go modules on the first run

The script does not modify tracked source files. Go's build/test cache may be populated. It checks formatting only for Go files changed between `LOOM_BASE_REF` (default `origin/main`) and `HEAD`, matching the CI formatting scope; fetch the PR base branch first, or set `LOOM_BASE_REF` to the appropriate local ref. It then runs `go vet ./...`, `go test -race ./...`, builds both CLI commands natively, and performs the six CGO-free cross-builds used by CI.

## Results

The script writes a timestamped report under `.loom-validation/`:
- `summary.txt`: commit SHA, branch, host, Go version, each check's exit code and overall result
- one `*.log` file per check

The directory is git-ignored. Preserve or share the report directory when reporting results. A PASS applies only to the recorded SHA, Go version, host and commands; it does not replace separate runtime validation on other operating systems or real provider credentials.

If the local Go toolchain is older than the version in `go.mod`, install the declared version rather than lowering `go.mod` to accommodate the machine. If a check fails, report the first failing command and its complete log; do not treat a script startup or dependency-download failure as a code-test failure.
