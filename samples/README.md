# Sample runs

Each directory holds a test definition and the result document of one real
run of it. They show what the engine writes, as described in
[docs/running-the-engine.md](../docs/running-the-engine.md) and checked
against [result.schema.json](../schema/result.schema.json) and
[progress.schema.json](../schema/progress.schema.json).

| Sample | What happens | Exit code | `status` | `passed` |
|---|---|---|---|---|
| [passed](passed/) | A short constant load; every check and threshold passes. | 0 | `completed` | `true` |
| [threshold-failed](threshold-failed/) | Both thresholds fail: one scenario is slow and another gets HTTP 500, so `errors` is not empty. | 1 | `completed` | `false` |
| [aborted](aborted/) | A threshold with `abort_on_fail` fails after about a second and ends the run early. Also holds the progress stream of that run. | 1 | `aborted` | `false` |
| [stopped](stopped/) | A 60 second run stopped by SIGINT after about 3 seconds. | 130 | `stopped` | `false` |

## How they were recorded

Each run used this command, with the definition on stdin:

```sh
volt-test --output json --progress jsonl \
  --progress-file progress.jsonl < definition.json > result.json
```

- The target was a small HTTP server on the same machine, at
  `http://localhost:18080`. `/slow` answers 200 with a short JSON body
  after about 50 ms, and `/fail` answers 500.
- The engine build reports `engine_version` 1.2.2. It was made before the
  previews of 2.0.0 and, like them, also needed
  `VOLTTEST_SCHEMA_PREVIEW=2.0` in its environment. Engine 2.0.0 does not.
- The samples were recorded at `protocol_version` 2. Their fields are
  unchanged at 3, which only adds the cloud modes.
- The runs were made without `--include-histograms`, so no sample has
  `hdr_data`.
- Only the progress stream of the aborted run is kept. Text the engine
  wrote on stderr is not kept.

No value was edited. Each `result.json` is pretty-printed with jq 1.7
(`jq .`), which keeps the key order; `jq -c .` gives back the exact bytes
the engine wrote.
