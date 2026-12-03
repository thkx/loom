# RAW Session Event Retention

This change adds workspace-scoped retention for raw session events.

## Selection rules

A session event is eligible only when its session ID resolves to a job in the requested workspace and its timestamp is strictly earlier than the RFC3339 cutoff. Orphan events are excluded because their workspace ownership cannot be established safely.

Execution-mode rules:

- **Live jobs** are protected while their job status is `running` or while any persisted DAG step is not `done`. This preserves history needed by the current Resume path.
- **Archive jobs** contain imported historical status, not local execution state. Their source job/step statuses (including `running`, `pending`, and `failed`) do not block event retention.
- Unknown execution modes are rejected by the schema constraint introduced in the parent Archive Execution Mode change.

## Safety behavior

- `loom memory prune-events` defaults to dry-run.
- Permanent deletion requires explicit `-apply`.
- Raw event deletion and projection/FTS trigger cleanup occur in one SQLite transaction.
- Rebuilding the derived search index does not recreate deleted raw events.
- The command does not delete jobs, steps, facts, usage, exports, or backups. It is not full workspace erasure.

## Validation coverage

The storage tests cover workspace isolation, strict cutoff behavior, orphan preservation, Live resume protection, Archive cleanup despite historical running/pending statuses, and raw/projection/FTS consistency. CLI tests cover dry-run default and explicit apply.

Tests have not yet been executed in this environment; the stacked pull request must remain Draft until CI runs and passes.
