# Running the engine

This page is for SDKs and other tools that start the VoltTest engine, give
it a test definition and read what it reports.

By default the engine runs the load itself, on its own machine: a local
run. Most of this page describes local runs. With the cloud flags it
submits the test to VoltTest Cloud instead, and waits for the run there;
[Running in the cloud](#running-in-the-cloud) describes those modes and
how they differ.

## Status

The flags, output and exit codes on this page are a preview. Any part of
them can change until 2.0.0. New properties can be added without notice,
so a reader must ignore properties it does not know, in every JSON object
the engine writes.

The formats are defined by two JSON Schemas:

- [result.schema.json](../schema/result.schema.json): the result document.
- [progress.schema.json](../schema/progress.schema.json): one line of the
  progress stream.

Go code can read both through the `schema` package of this module. The
receipt, status line and error line of the cloud modes have no schema:
[Running in the cloud](#running-in-the-cloud) describes them.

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
  stream and the exit codes. It goes up when one of them changes in a way
  a caller has to know about, such as a new progress event, but until
  2.0.0 a change may not raise it. This page describes version 3:
  - **2:** local runs, as described on this page.
  - **3:** adds the [cloud modes](#running-in-the-cloud). Local runs
    (flags, result document, progress stream and exit codes) are the
    same as in version 2.
- `supported_schema_versions` lists the definition `schema_version` values
  the engine accepts.

The example comes from a build made before the public preview, which
reports `engine_version` 1.2.2 and `protocol_version` 2, as the
[samples](../samples/README.md) do. A build with the cloud modes reports
`protocol_version` 3 or higher; check for it before using them.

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
| `--output json` | Write the result document to stdout. Always pass it on a local run: the rest of this page assumes it. The cloud modes always write JSON (see [Cloud flags](#cloud-flags)). |
| `--output-file <path>` | Also write the result document to `path`. Needs `--output json`. |
| `--include-histograms` | Add the encoded HDR histogram (`hdr_data`) of the summary and of each step. Needs `--output json`. |
| `--progress jsonl` | Write the progress stream to stderr, one JSON object per line. |
| `--progress-file <path>` | Write the progress stream to `path` instead. Needs `--progress jsonl`. |

- An unknown flag, a bad value, or a flag without the flag it needs is a
  usage error. The engine prints the error and the flag list to stderr
  and exits 2 before it reads stdin. It does not touch either file.
- Otherwise, on a local run, the engine creates or truncates
  `--output-file`, then `--progress-file`, before it reads stdin. A path
  it cannot open ends the run with exit code 2.
- Relative file paths inside the definition resolve against the engine's
  working directory.
- `${env.NAME}` in a definition reads the environment variable
  `VOLT_TEST_ENV_NAME`. `NAME` must be letters, digits and `_`; any
  other name is a definition error (see
  [Templates](../README.md#templates)). A variable that is not set is a
  definition error, unless every reference to its name has a default,
  `${env.NAME|default:"text"}`: then the default is sent, as it is when
  the variable is set to an empty string, and a non-empty value wins
  over the default. One reference without a default makes the name
  required, so `${env.A|default:"x"}-${env.A}` with `A` not set is a
  definition error.

## Output streams

Read stdout and stderr while the engine runs, not after it exits. The
engine waits when a pipe is full, so a caller that reads only at the end
can hang, or get a document cut short when it kills the engine.

**stdout.** On a local run with `--output json`, the result document is
the only thing on stdout: one JSON object on one line, followed by a
newline. `--output-file` gets the same bytes. The cloud modes also write
one JSON object on one line, but it can be a receipt, a status line or
an error line as well as a result document: see
[Reading stdout in the cloud modes](#reading-stdout-in-the-cloud-modes).

**stderr** is text for people: error lines, log lines (often with a date
prefix), progress bars with carriage returns, and lines such as
`Run aborted: ...`. Its wording can change. Show it to users; match a
substring only where this page names one.

**The progress stream.** On a local run, prefer `--progress-file`; for
the cloud modes, see
[Progress in cloud modes](#progress-in-cloud-modes). Each line is one
event: `started`, `window`, `stage_changed`, `threshold_breached`,
`aborting`, `completed` or `log`. Read only lines that end in a newline,
and take the events in file order: the `time` values are not in order, and `window`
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
| 0 | The run passed. In a cloud mode also: a receipt or a status line was written. |
| 1 | The run completed but did not pass, or a threshold with `abort_on_fail` aborted it, or someone else stopped a cloud run. |
| 2 | An error. In a cloud mode this includes a wait that timed out; the run is not stopped. |
| 130 | A signal to this engine process stopped the run, or, in a cloud mode, the submit. |

Any other code did not come from the engine itself, for example 137 in a
shell after SIGKILL. The cloud modes map the cloud run's outcome to these
codes as shown in [Status mapping](#status-mapping).

The exit code does not say whether there is a document. A local run
that ends with status `failed`, for example because a setup scenario
failed, exits 2 and still writes one; for a cloud run, see
[Status mapping](#status-mapping). On a local run, a second signal exits 130,
usually without one.

Read a local run in this order (for the cloud modes, see
[Reading stdout in the cloud modes](#reading-stdout-in-the-cloud-modes)):

1. If stdout holds one complete JSON object followed by a newline, it is
   the result document. `passed` is the verdict and `status` says how the
   run ended.
2. Otherwise there is no document: stdout is empty, or holds a document
   cut short by a second signal or a kill. stderr says why, except
   after a kill.

Do not decide this from the `--output-file` contents. A usage error exits
before the file is opened, so a file from an earlier run stays as it was.

### Runs without a document

On a local run, these end with exit code 2 and an empty stdout. In the
cloud modes only a usage error keeps stdout empty; every other failure
writes an [error line](#error-lines).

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

This section is about local runs. A cloud wait stops differently: see
[Stopping a cloud wait](#stopping-a-cloud-wait).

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

On a local run, `passed` is `true` exactly when all of these hold:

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

In the cloud modes, `passed` is the cloud run's own verdict, mapped as in
[Status mapping](#status-mapping). The document's `thresholds` and
`checks` can then be empty (see
[What a cloud document can lack](#what-a-cloud-document-can-lack)), so
they cannot be used to work it out.

`passed` is the only verdict. Do not evaluate thresholds or checks again
in the SDK.

## Running in the cloud

With `--cloud`, the engine does not run the load itself. It submits the
test to VoltTest Cloud, which runs it on load nodes in the regions the
definition names, and it can wait for that run and write the same result
document as a local run. The engine makes every call to the cloud: the
caller only starts the engine and reads what it writes.

### Selecting cloud mode

- `--cloud` needs a `"2.0"` definition and, until 2.0.0, the preview
  switch `VOLTTEST_SCHEMA_PREVIEW=2.0` in the engine's environment.
- `--cloud` with a v1 definition is a config error. A v1 definition
  still goes to the cloud as before, with `cloud: true` and `api_key`
  in the definition; that path is unchanged.
- The cloud modes need an engine that reports `protocol_version` 3 or
  higher (see [Checking the engine](#checking-the-engine)).

### Cloud flags

| Invocation | stdin | stdout | Exit code |
|---|---|---|---|
| `--cloud --detach` | the definition | a [receipt](#submitting-a-run) | 0, 2 or 130 (see [Submitting a run](#submitting-a-run)) |
| `--cloud --attach RUN_ID [--cloud-timeout D]` | the same definition | the result document | from the run (see [Status mapping](#status-mapping)) |
| `--cloud` | the definition | the result document | from the run |
| `--cloud-status RUN_ID` | not read | a [status line](#reading-a-runs-status) | 0, 2 or 130 (see [Reading a run's status](#reading-a-runs-status)) |

- `--detach` and `--attach` need `--cloud` and cannot be used together.
  `--cloud` alone submits the test and then waits for the run, in one
  process.
- `RUN_ID`, for `--attach` and `--cloud-status`, must be a UUID, as in
  the receipt's `run_id`.
- `--cloud-timeout` takes a positive duration such as `30m` or `90s`;
  the default is `30m`. It needs `--cloud` and cannot be used with
  `--detach`.
- The cloud modes always write JSON on stdout: `--output json` is
  accepted with `--cloud` and changes nothing, and `--output text` is a
  usage error. So is `--include-histograms`, because the cloud sends no
  histograms.
- `--output-file` and `--progress-file` work with `--attach` and
  `--cloud` alone, and are usage errors with `--detach`. As on a local
  run, `--output-file` needs `--output json`, and both files are created
  or truncated before stdin is read. One that cannot be opened is an
  error line of type `config`.
- `--output-file` gets the same bytes as the document on stdout, and
  stays empty after an error line. If one of the two cannot be written,
  the document still goes to the other, and the engine exits 2.
- `--cloud-status` cannot be used with `--cloud` or with any other cloud,
  output or progress flag.

A usage error works as on a local run: the engine prints the error and
the flag list to stderr, exits 2 and leaves stdout empty.

### Credentials and environment

Nothing secret goes on the command line. The engine reads:

| Variable | Use |
|---|---|
| `VOLTTEST_API_KEY` | The API key, for every cloud mode. It must start with `vt_`. There is no flag for it. |
| `VOLTTEST_CLOUD_BASE_URL` | Optional. Replaces the default host of the VoltTest Cloud API. It must use `https`, unless its host is `localhost`, `127.0.0.1` or `::1`, and must not hold a user name, a password, a query or a fragment. |
| `VOLT_TEST_ENV_<NAME>` | The value of `${env.NAME}`, as on a local run. |

A missing or malformed key or base URL is a config error, and the engine
makes no request.

When it submits a run, the engine sends `${env.NAME}` values with the
run start, and only for the names the definition references: other
`VOLT_TEST_ENV_*` variables in its environment are not sent. A name
referenced without a default and without a variable is a config error.
A name whose every reference has a default needs no variable: its value
is sent when its variable is set, and otherwise the load nodes send the
default, as on a local run. The values are not stored with the test
definition, and the engine never writes them to stdout, stderr or an
error line. They do reach the load nodes, so a target that echoes a
value back can still put it in the run's recorded request samples. The
names and values have size limits; going over them is a config error. A
definition that sets `http_debug` cannot send `${env.NAME}` values to
the cloud: when the run would send one, the engine refuses it with a
config error.

`--attach` does not need the env values or the files: only the
submit reads them.

### Regions

The regions come only from the definition's `region_config`: each entry
is a VoltTest Cloud region code, such as `us-east-1`, with its percent of
the virtual users, and the weights sum to 100. There is no flag for
them. The engine sends them with each run start, and never changes the
regions stored with the test itself.

The engine finds the stored test by name (see
[Submitting a run](#submitting-a-run)). If the definition has no
`region_config` and that stored test has regions, the engine refuses
with a config error that names the stored regions, before it changes
anything. Add `region_config` to the definition to choose the regions.
A stored test whose region config is absent, `null` or empty has no
regions.

### Checks before the first request

When it submits a test, the engine checks everything it can on its own
machine first. A failure here is a config error, and the engine sends
nothing:

1. the API key and base URL;
2. the definition: it must be valid and `"2.0"`;
3. what VoltTest Cloud refuses in a valid definition, as listed under
   [VoltTest Cloud](../README.md#volttest-cloud) in the README: file
   paths in `tls`, inline binary content, more than
   `MaxCloudFileParts` (10) multipart file parts, `run_once` and
   `teardown` scenarios, a multipart file's `download_url`, and local or
   private hosts (below);
4. every `${env.NAME}` the definition references without a default has
   a value;
5. every multipart file given by `path` is a regular, readable file that
   is not empty and is at most `MaxCloudFileBytes` (5 MiB), and the
   distinct files together are at most `MaxCloudFilesTotalBytes`
   (20 MiB);
6. every scenario's data file (`data_config.data_source`) can be read. A
   scenario that also sets `data_content` is sent as it is, and its file
   is not read.

Paths resolve against the engine's working directory, as on a local
run. The data files are sent with the test, and the multipart files are
uploaded, so they must be there when the test is submitted.

**Local and private hosts.** A cloud definition cannot name a local or
private address in `target.base_url`, `target.url` or an absolute step
URL: `localhost`, loopback (127.0.0.1, ::1), private ranges (such as
10.0.0.0/8 and 192.168.0.0/16) or link-local addresses (such as
169.254.169.254, the cloud metadata address). On a load node such an
address would reach the node itself or its network. The check reads the
host as written, not what a name resolves to; the README lists the
exact rules. `VOLTTEST_CLOUD_BASE_URL` is not a host in the definition,
so it may point at `localhost`.

### Submitting a run

`--cloud --detach` reads the definition on stdin, runs the checks above,
and then:

1. looks up stored tests by the definition's `name`. The newest one is
   updated with the definition; if there is none, a test is created. The
   region check above happens here, before the update;
2. uploads each multipart file, and checks that the cloud received the
   same content;
3. starts the run, with the definition's regions and the referenced env
   values;
4. writes a receipt on stdout and exits 0:

```json
{"run_id":"7f3c2a9e-4b1d-4e8a-9c2f-1a2b3c4d5e6f","test_id":"0c9e8d7f-6a5b-4c3d-8e2f-9a8b7c6d5e4f","status":"starting","dashboard_url":"https://volt-test.com/runs/7f3c2a9e-4b1d-4e8a-9c2f-1a2b3c4d5e6f"}
```

`status` is the run's status when it was started. Show it or ignore it,
but do not depend on its value. Pass `run_id` to `--attach` and
`--cloud-status`.

- If the cloud refuses the submit because a run of the same test is
  still active, the error has type `conflict`. By then the definition
  stored with the test has already been updated, and the message says
  so. Wait for that run to end, or
  stop it, and submit again.
- The run start is retried only when the cloud rate-limits it, up to 3
  times. If the limit outlasts the retries, the error has type
  `client_error`, and no run was started. A server error, a lost
  connection or a timeout while the run starts is not retried, because
  the run may have started: the error says so, and has a `test_id` but
  no `run_id`. Check the dashboard before submitting again.
- If the receipt cannot be written, for example because the reader of
  stdout has gone, the engine sends one stop request for the run it has
  just started, says on stderr whether the stop was confirmed, and
  exits 2. Give the engine an open stdout: one that was closed before the
  engine started cannot be detected, and the receipt is lost.
- A signal before the run starts ends the submit: no run is started, and
  the engine writes an error line of type `stopped` and exits 130. The
  definition stored with the test can already be updated by then.
- A signal once the run start has been sent, and before the receipt is
  written, stops the run. The engine waits for the answer to the run
  start, sends one stop request and writes an error line of type
  `stopped` instead of a receipt. It exits 130, or 2 with the code
  `STOP_NOT_CONFIRMED` if the stop was not confirmed and the run may
  still be going. The error line has the `run_id`. If the cloud's answer
  leaves open whether a run started, there is no run id to stop: the
  engine writes the "may have started" error above and exits 2.
- A signal takes effect when the request in flight has ended, which can
  take up to 75 seconds for the run start and up to 2 minutes for an
  upload. A kill before that can leave a run going.
- A signal after the receipt has been written stops nothing: the run
  belongs to the caller, and the exit code is 0.

### Waiting for a run

`--cloud --attach RUN_ID` reads the same definition on stdin. It uses it
only for names and order when it builds the document, so it does not
check the env values, the files or the data files, and it makes no
request before the definition has loaded. Pass the definition that
started the run.

`--cloud` alone does the submit and then the wait in one process. Its
stdout holds only the result document, or an error line: there is no
receipt. The keys of an error line say how far it got:

- with a `run_id`, a run was started. The error's type and message say
  whether it has ended, was stopped, or is still going; after a
  `timeout` it is still going, and `--attach` with that id waits for it
  again;
- with a `test_id` but no `run_id`, the test is stored. A run was started
  only if the message says that it may have been;
- with neither, no run was started.

A kill leaves no error line. A caller that has to know the run id in
every case should run `--cloud --detach` and then `--attach` with the
receipt's `run_id`.

While it waits, the engine:

- reads the run's status every few seconds, until the run ends. A rate
  limit, a server error, a lost connection or a slow answer is retried
  with a growing delay. After 10 failures in a row the wait ends with the
  type of the last one: `connection`, `cloud_error`, or `client_error`
  for a rate limit. The run is not stopped. A refused API key or
  permission, or a run that does not exist, ends the wait at once;
- stops waiting when `--cloud-timeout` has passed and the run has not
  ended. With `--cloud` alone, the time counts from the start of the run.
  The engine always reads the status at least once. It then writes an
  error line of type `timeout` with the `run_id`, and exits 2. The run is
  not stopped and keeps going; attach again with the same run id to keep
  waiting.

Once the run has ended, the engine reads its results and writes the
result document. For an aborted run, it first waits a few minutes at
most, and within `--cloud-timeout`, for every load node to finish, so
the document holds their results. The reads after the end have their own
short budget and the same tolerance for failures; one that still fails is
an error line, never zeros in a document. If the cloud has no
results for a stopped or aborted run, the summary is all zeros; for a
completed or failed run, the engine writes an error line of type
`cloud_error` instead.

### Reading a run's status

`--cloud-status RUN_ID` reads the run once and writes a status line. It
tries a second time only when the cloud rate-limits it. It never reads
stdin, so it does not wait for stdin to close.

```json
{"run_id":"7f3c2a9e-4b1d-4e8a-9c2f-1a2b3c4d5e6f","test_id":"0c9e8d7f-6a5b-4c3d-8e2f-9a8b7c6d5e4f","status":"completed","passed":false,"dashboard_url":"https://volt-test.com/runs/7f3c2a9e-4b1d-4e8a-9c2f-1a2b3c4d5e6f"}
```

- A run that has ended has status `completed`, `failed`, `aborted` or
  `stopped`, and `status` and `passed` are mapped as in
  [Status mapping](#status-mapping).
- Any other status means the run is still going, and `passed` is
  `null`.
- The exit code is 0 whatever the run's verdict. Read `passed`, not the
  exit code. If the status could not be read, the engine writes an
  [error line](#error-lines) and exits 2.
- A signal before the status was read ends the call with an error line
  of type `stopped` and exit code 130. It does not stop the run.

### Reading stdout in the cloud modes

Every cloud mode writes one JSON object on one line on stdout, followed
by a newline. Only a usage error leaves stdout empty, and a kill can
leave it empty or cut short. To tell the objects apart:

1. An object with a top-level `error` key is an [error line](#error-lines).
   The result document has an `errors` key, never `error`.
2. Otherwise the object is what the invocation writes: a receipt for
   `--cloud --detach`, a status line for `--cloud-status`, and a result
   document for `--attach` and `--cloud` alone.

Do not tell them apart by the exit code. An error line comes with exit
code 2, with one exception: type `stopped` comes with 130 when a signal
to this engine stopped the submit, the run or the reading of a status.
`STOP_NOT_CONFIRMED` always exits 2. A document can come with exit
code 2 too, for a failed run with no verdict.

### Error lines

```json
{"error":{"type":"stopped","code":"STOP_NOT_CONFIRMED","message":"the stop of run 7f3c2a9e-4b1d-4e8a-9c2f-1a2b3c4d5e6f was not confirmed (cloud API error (HTTP 500)); it may still be going; see https://volt-test.com/runs/7f3c2a9e-4b1d-4e8a-9c2f-1a2b3c4d5e6f","run_id":"7f3c2a9e-4b1d-4e8a-9c2f-1a2b3c4d5e6f","test_id":"0c9e8d7f-6a5b-4c3d-8e2f-9a8b7c6d5e4f","dashboard_url":"https://volt-test.com/runs/7f3c2a9e-4b1d-4e8a-9c2f-1a2b3c4d5e6f"}}
```

- `type` says what kind of failure it is. Match on it.
- `code` is a short machine-readable code, such as the cloud's own error
  code, for logs and support. It is always there, and it is `""` when
  there is none, as for most errors found on the engine's machine. The
  only code this page defines is `STOP_NOT_CONFIRMED`.
- `message` is text for people, and its wording can change. The engine
  writes the same text on stderr (a `log` event with
  `--progress jsonl`). No message holds the API key, an env value, a
  request body or the user name or password of a URL.
- `run_id` and `dashboard_url` are there once the engine knows the run:
  after the cloud accepted the run start, or, for `--attach` and
  `--cloud-status`, from the first request on. There are always both or
  neither.
- `test_id` is there once the engine knows the test: found or created by
  a submit, or read with the run.

`type`, `code` and `message` are always there. An id the engine does not
know is left out, never `null` or `""`: a check that fails before the
first request has none of the three. Read the ids from these keys, not
from `message`.

| `type` | Meaning |
|---|---|
| `config` | A check on the engine's machine failed: the key, the base URL, the definition, env values, files, or the stored test's regions. Nothing was changed on the cloud, with one rare exception: if a multipart file disappears between its check and its upload, the stored definition can already be updated. |
| `authentication` | The cloud refused the API key. |
| `plan_limit` | The account's plan does not allow the run now, for example too many runs at once. |
| `conflict` | The cloud refused because of the test's state, for example a run of it is still active. |
| `client_error` | The cloud refused the request for another reason, for example a key without the needed permission, a run that does not exist, or a rate limit that outlasts the retries. |
| `cloud_error` | The cloud answered with a server error or an answer the engine could not use. |
| `connection` | The engine could not reach the cloud. |
| `timeout` | A request took too long, or the wait went over `--cloud-timeout`. In a wait it always means `--cloud-timeout`: a slow request there counts as `connection`. |
| `stopped` | A signal ended the call or the run was stopped before there was a receipt, document or status line, or a stop was not confirmed. |

Treat a type you do not know as an error.

### Status mapping

The document's `status`, `passed` and the exit code come from the cloud
run's status and verdict:

| Cloud run | `status` | `passed` | Exit code |
|---|---|---|---|
| completed, passed | `completed` | `true` | 0 |
| completed, not passed or no verdict | `completed` | `false` | 1 |
| failed, not passed (for example a threshold failed) | `completed` | `false` | 1 |
| failed, no verdict | `failed` | `false` | 2 |
| aborted | `aborted` | `false` | 1 |
| stopped by a signal to this engine | `stopped` | `false` | 130 |
| stopped any other way, for example from the dashboard | `stopped` | `false` | 1 |

A run whose thresholds failed therefore reads `completed` with `passed`
`false`, as on a local run. A run that failed with no verdict reads
`failed` and exits 2, with a document when the cloud has results for
it; otherwise the engine writes an error line of type `cloud_error`
(see [Waiting for a run](#waiting-for-a-run)). `--cloud-status` maps
`status` and `passed` the same way, but exits 0.

### What a cloud document can lack

A cloud document follows [result.schema.json](../schema/result.schema.json)
like a local one. `schema_version` is the definition's,
`protocol_version` is 3 or higher, and `engine_version` is this
engine's. It differs from a local document in these ways:

- **Aborted, stopped, and failed with no verdict:** `thresholds` and
  `checks` are empty, and the summary's `checks`, `checks_passed` and
  `check_failures` are 0.
- **`abort_reason`** has `reason` `threshold`, `time` set to the run's
  end and an empty `thresholds`. The cloud's own text about the abort
  arrives as a `log` progress event.
- **`percentiles`** is absent from the summary or a step when the cloud
  did not send every quantile, which can happen on a multi-node run.
  The flat `p50_latency_ms`, `p90_latency_ms`, `p95_latency_ms`,
  `p99_latency_ms` and `max_latency_ms` fields are always there.
- `timings` and `iteration_duration` are absent on a multi-node run, and
  can be absent on any other. `iterations`, `dropped_iterations` and
  `interrupted_iterations` can be absent too. `iterations_due` and
  `iterations_started` are never there.
- `scenario_stats` follows the definition's order. A step that never
  ran has a row of zeros, without `percentiles` or `timings`. Rows for
  names the definition does not have come last.
- `errors` are sorted by count, highest first.
- `started_at` is the start the cloud recorded, which can be some seconds
  after the load began. The cloud can miss the start of a run of a few
  seconds: then `started_at` is when the run's first results came in.
  Do not work out a rate from it; `requests_per_second` is the cloud's
  own.
- `ended_at` is when the cloud recorded the run's end, or else when the
  engine saw it.
- A run that was stopped or aborted before the cloud recorded a start or
  any results has no document: the engine writes an error line of type
  `stopped` and exits 130 if a signal to this engine stopped it, or 2
  otherwise.

### Stopping a cloud wait

Send SIGINT or SIGTERM once while `--attach` or `--cloud` alone waits:

- The first signal makes the engine send one stop request for the run,
  before it writes anything. It then waits for the run to end and writes
  the document with status `stopped` and exit code 130.
- The engine ends within 35 seconds of the first signal.
- The stop request is sent again only when the cloud rate-limits it and
  a retry fits in the 35 seconds. If the stop is not confirmed in time,
  or the run is still going when the time is up, the engine exits 2 with
  an error line of type `stopped` and code `STOP_NOT_CONFIRMED`. The run
  may still be going.
- If the run was stopped but its results could not be read in time, the
  error line has type `stopped` without that code, and the exit code is
  130.
- Later signals are ignored: they send no second stop request and do
  not end the wait early.
- A run that had already ended with another status when the signal
  arrived keeps its status and exit code.
- A signal while the engine waits for an aborted run's load nodes to
  finish sends no stop request. The engine writes the aborted document
  at once and exits 1.
- With `--attach`, a signal before the definition on stdin was read stops
  nothing: the error line has type `stopped` and no `run_id`, the exit
  code is 130, and the run keeps going.
- With `--cloud` alone, a signal while the run start is in flight lets it
  finish and then stops the run as above. The 35 seconds count from when
  the engine knows the run.

Wait more than 35 seconds after the first signal, with a margin, before
a kill. A kill sends no stop request: a run the engine has not stopped
keeps going on the cloud. For a signal during the submit, see
[Submitting a run](#submitting-a-run).

### Progress in cloud modes

`--progress jsonl` works with `--cloud --detach`, `--attach` and
`--cloud` alone, but the stream carries only three events:

- `log`: diagnostic text, including each status change of the run and
  the cloud's own text when it aborts a run. `--cloud --detach` writes
  only `log` events.
- `aborting`, with `reason` `signal` and `grace_ms` 35000: once, on the
  first signal during a wait.
- `completed`, with only `status` and `total_requests`: the last event
  before the document. There is none before an error line.

There are no `started`, `window`, `stage_changed` or
`threshold_breached` events, so a progress view has no live numbers
from a cloud run.

As on a local run, `log` events appear only when the stream goes to
stderr: with `--progress-file`, the file holds the other two and the
engine's text on stderr is plain.
In the cloud modes `log` events carry the run's status changes and the
cloud's abort text, so a caller that needs those reads the stream on
stderr.

## Samples

[samples/](../samples/README.md) holds real runs: a passed run, a run
that failed its thresholds, an aborted run and a stopped run, each with
its definition and result document.
