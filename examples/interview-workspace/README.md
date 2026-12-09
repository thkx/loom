# Interview workspace: retry backoff bug

This is a deliberately small, isolated Go module used to demonstrate Loom's coding-agent workflow. It is a nested module, so the root Loom module's `go test ./...` does not include this fixture.

## Initial state

The test suite is expected to fail because `retry.Backoff` uses an exponent that is one step too large. The intended contract is 1-based retry attempts:

| Attempt | Expected delay |
|---:|---:|
| 0 or less | 0 |
| 1 | 100 ms |
| 2 | 200 ms |
| 3 | 400 ms |
| 10 | capped at 2 s |

Verify the starting failure:

```sh
go test ./...
```

## Intended task

Ask Loom to inspect the module, identify and fix the retry backoff off-by-one defect, preserve the documented cap and non-positive behavior, and run the test suite. Ask it to explain the root cause and the boundary cases it verified.

The expected fix is intentionally not included in this fixture's starting state.
