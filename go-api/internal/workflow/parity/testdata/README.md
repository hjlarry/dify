# Graphon reference corpus

The Go tests read the recordings offline. Reproduce them from the pinned Dify API environment, with the commands below run in `go-api/`. Use a worktree containing the reference API before retirement. The recorder verifies that tracked API sources match the manifest commit.

```sh
set -eu
d=internal/workflow/parity/testdata
out=$(mktemp -d)
export PYTHONHASHSEED=0
uv run --project ../api --no-sync python -B "$d/record.py" "$out/first"
uv run --project ../api --no-sync python -B "$d/record.py" "$out/second"
diff -ru "$out/first" "$out/second"
diff -ru "$d/graphon" "$out/first"
uv run --project ../api --no-sync python -B "$d/record.py" "$out/first" --check-resume
go test -count=1 -race ./internal/workflow/parity
```

Each case includes its full synthetic graph, inputs, controls, and expected phases. The raw event projection keeps node identities, frame relationships, selectors, typed writes, outcomes, retries, model usage and traversal. The visible projection records Dify's filtered text and form events. Calls record the deterministic doubles' inputs or returned values. The child trace retains Workflow-as-Tool events hidden from the parent. Timing noise and process-specific UUIDs are normalized. Only independently scheduled operations may interleave.

The recorder uses the installed Graphon scheduler and Dify's test runner. It controls external results with synthetic providers, node doubles and a local code executor. It uses one engine worker for reproducible event ordering, forces reverse completion for two parallel iteration cases and starts two separate engines together for run isolation. The form repository is in memory. The object bytes use Dify's real resume envelope with deterministic IDs and elapsed time. The pause row carries synthetic lookup metadata. Reopening each saved object in a fresh Python process verifies recovery without replaying the tool.

Two reference details matter for comparison. An initially failed node that succeeds on retry can leave a partial-success terminal status. A legacy snapshot without a response-filter cursor can emit the earlier prefix again. Keep that historical behavior visible in the recording and test client delivery separately. Live service calls, database locking, real parallel load and Python-to-Go recovery are checked in later slices.
