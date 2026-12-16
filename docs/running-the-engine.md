# Running the engine

This page is for SDKs and other tools that start the VoltTest engine, give
it a test definition and read what it reports.

## Status

The flags, output and exit codes on this page are a preview. Any part of
them can change until 2.0.0. New properties can be added without notice,
so a reader must ignore properties it does not know, in every JSON object
the engine writes.

The formats are defined by two JSON Schemas:

- [result.schema.json](../schema/result.schema.json): the result document.
- [progress.schema.json](../schema/progress.schema.json): one line of the
  progress stream.

Go code can read both through the `schema` package of this module.

## The binary

Release binaries are published on
[volt-test/binaries](https://github.com/volt-test/binaries/releases),
named `volt-test-<os>-<arch>` (`volt-test-windows-amd64.exe` on Windows).
Releases up to 1.2.2 do not have the flags on this page: it describes the
2.0 preview builds. This page calls the binary `volt-test`. Flags take
one or two dashes: `-output` and `--output` are the same flag.

## Checking the engine

```sh
VOLTTEST_SCHEMA_PREVIEW=2.0 volt-test --version --json
```

prints one JSON object on one line:

```json
{"engine_version":"1.2.2","protocol_version":2,"supported_schema_versions":["1","2.0"]}
```

- `engine_version` is a plain string. It can carry a suffix, as in
  `2.0.0-preview.1`, so do not parse it as `X.Y.Z`.
- `protocol_version` versions the flags, the result document, the progress
  stream and the exit codes. This page describes version 2. It goes up
  when one of them changes in a way a caller has to know about, such as a
  new progress event, but until 2.0.0 a change may not raise it.
- `supported_schema_versions` lists the definition `schema_version` values
  the engine accepts.

The example comes from a build made before the public preview, which
reports `engine_version` 1.2.2, as the [samples](../samples/README.md) do.

Until 2.0.0, a `"2.0"` definition needs the preview switch
`VOLTTEST_SCHEMA_PREVIEW=2.0` in the engine's environment, for
`--version` and for the run. Without it, `supported_schema_versions` is
`["1"]`, and a run of a `"2.0"` definition fails with
`schema_version "2.0" is not supported` and exit code 2.

## Starting a run

```sh
VOLTTEST_SCHEMA_PREVIEW=2.0 volt-test --output json \
  --progress jsonl --progress-file progress.jsonl < definition.json
```

The definition is one JSON value on stdin. The engine reads the first
value and does not wait for the end of input, but closing stdin after
writing the definition is good practice. Empty stdin is an error.

| Flag | Effect |
|---|---|
| `--output json` | Write the result document to stdout. Always pass it: the rest of this page assumes it. |
| `--output-file <path>` | Also write the result document to `path`. Needs `--output json`. |
| `--include-histograms` | Add the encoded HDR histogram (`hdr_data`) of the summary and of each step. Needs `--output json`. |
| `--progress jsonl` | Write the progress stream to stderr, one JSON object per line. |
| `--progress-file <path>` | Write the progress stream to `path` instead. Needs `--progress jsonl`. |

- An unknown flag, a bad value, or a flag without the flag it needs is a
  usage error. The engine prints the error and the flag list to stderr
  and exits 2 before it reads stdin. It does not touch either file.
- Otherwise the engine creates or truncates `--output-file`, then
  `--progress-file`, before it reads stdin. A path it cannot open ends
  the run with exit code 2.
- Relative file paths inside the definition resolve against the engine's
  working directory.
- `${env.NAME}` in a definition reads the environment variable
  `VOLT_TEST_ENV_NAME`. A variable that is not set is a definition error.

## Output streams

Read stdout and stderr while the engine runs, not after it exits. The
engine waits when a pipe is full, so a caller that reads only at the end
can hang, or get a document cut short when it kills the engine.

**stdout.** With `--output json`, the result document is the only thing on
stdout: one JSON object on one line, followed by a newline.
`--output-file` gets the same bytes.

**stderr** is text for people: error lines, log lines (often with a date
prefix), progress bars with carriage returns, and lines such as
`Run aborted: ...`. Its wording can change. Show it to users; match a
substring only where this page names one.

**The progress stream.** Prefer `--progress-file`. Each line is one event:
`started`, `window`, `stage_changed`, `threshold_breached`, `aborting`,
`completed` or `log`. Read only lines that end in a newline, and take the
events in file order: the `time` values are not in order, and `window`
events can follow `aborting`. The stream of the
[aborted sample](../samples/aborted/progress.jsonl) shows a full run.

Do not wait for `completed`. The stream can be empty, or end without
`completed` (see [Runs without a document](#runs-without-a-document) and
[Stopping a run](#stopping-a-run)). Stop reading when the process exits.

`log` events appear only when the stream goes to stderr. In that case,
once the flags are checked and the output file is open, stderr holds only
JSON lines, and each line of engine text becomes a `log` event:

```json
{"event":"log","time":"2026-12-16T14:56:36.674012Z","message":"Load duration reached: 1 virtual user finishing its iteration, for up to 30s (stop_grace)"}
```

A usage error, or an output file that cannot be opened, is still plain
text.

**Sensitive content.** Error texts in the result document and on stderr
can contain request URLs, query strings included. Treat the document,
stderr and the output files as sensitive. On Linux and macOS, a new
`--output-file` or `--progress-file` is created readable and writable by
its owner only; an existing file keeps its permissions.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The run passed. |
| 1 | The run completed but did not pass, or a threshold with `abort_on_fail` aborted it. |
| 2 | An error. |
| 130 | A signal stopped the run. |

Any other code did not come from the engine itself, for example 137 in a
shell after SIGKILL.

The exit code does not say whether there is a document. A run that
ends with status `failed`, for example because a setup scenario failed,
exits 2 and still writes one. A second signal exits 130, usually
without one.

Read a run in this order:

1. If stdout holds one complete JSON object followed by a newline, it is
   the result document. `passed` is the verdict and `status` says how the
   run ended.
2. Otherwise there is no document: stdout is empty, or holds a document
   cut short by a second signal or a kill. stderr says why, except
   after a kill.

Do not decide this from the `--output-file` contents. A usage error exits
before the file is opened, so a file from an earlier run stays as it was.

### Runs without a document

These end with exit code 2 and an empty stdout:

- a usage error;
- empty or malformed stdin: `Error decoding test config: <message>`;
- an invalid definition, including a `"2.0"` definition without the
  preview switch: `Error: test definition: <message>`;
- an output or progress file that cannot be opened:
  `Error: open output file: <message>` or
  `Error: open progress file: <message>`;
- a data file that cannot be read:
  `Error initializing data sources for scenario '<name>': <message>`;
- an engine error before the result document is built.

These lines can follow a date and time, or progress-bar text, on the same
line. With the progress stream on stderr, the stdin, definition and data
file lines arrive as the `message` of a `log` event. Match on the
substring.

In these cases the progress stream is empty or holds only `log` events.
The exception is an engine error once the load is starting: the stream
can then end with a `completed` event whose status is `failed`.

## Stopping a run

Send SIGINT or SIGTERM once. The engine stops the load and waits up to
10 seconds for the run to end, teardown scenarios included. It then
writes the document with status `stopped` and exits 130. If the run has
not ended within the 10 seconds, the document holds the results so far.

Wait longer than those 10 seconds, with a margin, before a second signal
or a kill. Otherwise the document can be lost, or cut short while it is
being written.

The engine acts on a signal only once the run has started. A signal
that arrives earlier, while the engine waits for the definition on
stdin or prepares the run, is held, and stops the run as soon as it
starts. Further signals sent in that time are dropped. To end the engine
before the definition is complete, close stdin (exit code 2) or kill the
process.

- A run that a threshold had already aborted keeps status `aborted` and
  exits 1. A run that failed keeps status `failed` and exits 2.
- A signal that arrives after the run has ended is ignored: the run keeps
  its own status and exit code. In the short time between the end of the
  load and the end of the run, a signal can still turn a completed run
  into `stopped` with exit code 130.
- A second signal, once the run has started, ends the engine at once
  with exit code 130. stdout is empty, or holds a document cut short.
- A process killed from outside, for example with SIGKILL, leaves no
  document or one cut short.
- In both cases a `completed` event may already have been sent: the
  engine sends it just before it writes the document. A `completed`
  event is not proof that stdout holds a document. Check stdout as
  described above.
- Windows is not covered yet: stopping a run there has not been tested.
  A process that is forcibly terminated writes no result.

## What passed means

`passed` is `true` exactly when all of these hold:

- `status` is `completed`;
- no check failed, not counting checks whose `on_fail` is `record`;
- every threshold passed (a threshold with status `failed` or `no_data`
  fails the run);
- for a `"2.0"` definition, the target answered at least one request.
  Any HTTP status counts as an answer, so a run whose every request
  failed to connect does not pass.

Requests that fail after the target answered do not make `passed` false
by themselves. A run whose every response is HTTP 500 passes unless a
check or a threshold, such as one on `error_rate`, catches it.

`passed` is the only verdict. Do not evaluate thresholds or checks again
in the SDK.

## Samples

[samples/](../samples/README.md) holds real runs: a passed run, a run
that failed its thresholds, an aborted run and a stopped run, each with
its definition and result document.
