# Interview demo: plan, approve, repair, verify

## What this demonstrates

A real model-backed coding task in a disposable Go workspace:
1. Loom inspects a small Go module and its failing tests.
2. The model identifies an off-by-one error in exponential retry backoff.
3. Loom requests approval before changing a file.
4. Loom requests approval before running the test command.
5. The test suite verifies the repair.
6. The task and execution events are persisted in SQLite.

This fixture is intentionally nested under `examples/interview-workspace` with its own `go.mod`; it is excluded from the root module's `go test ./...`.

## Prerequisites

- Go 1.27.3.
- A configured OpenAI-compatible model endpoint and key.
- Run from the Loom repository root.
- Use only the disposable fixture workspace. Do not point this demo at a personal or production repository.
- The default `local` executor is **not a sandbox**. Approval is a human authorization gate, not operating-system isolation. Do not run untrusted code with local execution.

Create an untracked `loom.env` in the repository root:

```dotenv
LOOM_API_BASE=https://api.openai.com/v1
LOOM_API_KEY=replace-me
LOOM_MODEL=gpt-4o-mini
LOOM_PLAN_MODEL=gpt-4o
```

Use model names supported by the configured endpoint. Keep this file and the database out of Git. The repository `.gitignore` already excludes `loom.env` and SQLite database files.

Before starting the live demo, run the repeatable local checks from the repository root:

```sh
bash scripts/interview-preflight.sh
```

The script checks the Go 1.27.3 toolchain, confirms the model key is configured without printing it, verifies the config file is Git-ignored, runs vet/race tests/build, and confirms the fixture fails for the intended `Backoff(1)` assertion. It does not call the model API or prove an end-to-end Agent run.

## Verify the fixture's initial failure

```sh
cd examples/interview-workspace
go test ./...
cd ../..
```

The test should fail for attempts 1–3 because the exponent is one step too large. This failure is intentional and is part of the demo setup, not a Loom test failure.

## Run Loom

From the Loom repository root:

```sh
mkdir -p ../loom-interview-data
go run ./cmd/loom run \
  -env loom.env \
  -task "Inspect this Go module, diagnose the retry backoff defect, fix it with the smallest correct change, preserve the documented cap and non-positive behavior, and run the full test suite. Explain the root cause and the boundary cases verified." \
  -workdir ./examples/interview-workspace \
  -db ../loom-interview-data/loom.db \
  -ctl :8787
```

The Planner may choose a direct Agent or a multi-step DAG depending on its intent classification. Do not claim DAG execution for a run unless the actual trace/logs show that path.

## Handle approvals

In a second terminal, from the Loom repository root:

```sh
go run ./cmd/loom approve -ctl :8787 list
go run ./cmd/loom approve -ctl :8787 <request_id> yes
```

Inspect each request before approving it. The expected mutating operations are writing the fix and running `go test ./...`. Reject unexpected commands or operations. Repeat the list/approve sequence if more than one request is pending.

## Verify the result

After Loom reports completion:

```sh
cd examples/interview-workspace
go test ./...
cd ../..
```

Review the diff manually. Confirm that the change is limited to the intended retry exponent and that all boundary cases pass.

## Recovery demonstration

A separate recovery run must be performed deliberately:
1. Start a longer task in the same disposable workspace with `-ctl :8787` and a dedicated database.
2. Record the job ID printed by Loom.
3. Interrupt the Loom process in a controlled way while the task is active (do not use `kill -9` as the first demonstration).
4. Restart with the same database, workspace, model configuration, and relevant runtime flags.
5. Run `go run ./cmd/loom resume -ctl :8787 -db ../loom-interview-data/loom.db -workdir ./examples/interview-workspace <job_id>`.
6. Inspect the persisted events and step states to establish what was reused and what was re-executed.

Do not claim exactly-once tool side effects. The recovery guarantee is bounded by persisted state and the tool's actual side effects. Resume also requires the operator to repeat relevant startup settings; the current version does not persist the complete runtime configuration.

## Evidence to retain

- Exact Loom commit SHA and CI run for the code being demonstrated.
- Initial failing test output.
- Loom task transcript and approval decisions.
- Final diff and passing test output.
- For recovery: job ID, interruption method, resume command, event/step state evidence.

This document is a runbook, not evidence that the demo has already been executed. Update the progress ledger only after a real run.
