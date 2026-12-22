# Provider conformance suite

Every Toggler OpenFeature provider must pass this suite in CI, which keeps Go, Node and Java behaving the same (PLAN T10, SPEC §7). It has three parts:

- **Scenarios** (`scenarios/*.yaml`): language-neutral descriptions of the behaviour in SPEC §7.2. Together they cover every case in SPEC §7.3.
- **Fake server** (`fakeserver/`): answers `/sdk/v1/flags`, `/sdk/v1/stream` and `/sdk/v1/usage` exactly like the real server, using the same snapshot encoding. A control API lets scenarios change what it serves and how it fails.
- **Runner** (`runner/`, `cmd/toggler-conformance`): runs each scenario against your provider through a small **test adapter** you write in the provider's language.

Each scenario starts with a reset fake server, whose version still only goes up, and a fresh provider. A run takes about two minutes, because the timings are real: for example, the poll interval can't go below 5s.

## Running it in a provider's CI

1. Start your adapter, for example on port 7000.
2. Run the image on the same network:

```sh
docker run --rm --network host ghcr.io/biganashvili/toggler-conformance \
  run --adapter http://127.0.0.1:7000
```

The runner starts its own fake server and passes its URL to your adapter. It prints PASS or FAIL for each scenario and exits 1 if any failed.

If the adapter can't reach `127.0.0.1`, for example when it runs in another container, set where the fake server listens and how the adapter reaches it:

```sh
toggler-conformance run --adapter http://adapter:7000 \
  --sdk-addr 0.0.0.0:8081 --server-url http://conformance:8081
```

Other commands:
- `toggler-conformance list` shows the scenarios.
- `--only a,b` runs only the scenarios named.
- `toggler-conformance serve` runs the fake server alone, which the image does by default. The SDK API listens on 8081 and the control API on 8082.

## The test adapter protocol

The adapter is a small HTTP server around one provider. It needs only the language's standard HTTP library. Every body is JSON, and every answer is `200` unless the adapter itself is broken. The one expected exception: `/init` answers `400` with `{"error"}` for an option the provider doesn't support yet, such as `mode: streaming` before streaming exists. The runner then fails that scenario with the error, so run only the scenarios that apply (`--only`).

| Request | Body | Answer |
|---|---|---|
| `POST /init` | `{"baseUrl", "sdkKey", "options"}` | `{"status"}`, once `initialize()` has resolved |
| `POST /evaluate` | `{"flag", "type", "default"}` | `{"value", "reason", "errorCode"}` |
| `GET /status` | | `{"status"}` |
| `GET /events` | | `{"events": [{"type", "flagsChanged"}]}` |
| `POST /shutdown` | `{}` | `{}`, once `shutdown()` has resolved |

- **`/init`:**
  - It shuts down any previous provider and creates a new one with `baseUrl`, `sdkKey` and `options`.
  - It records events from that moment on, so `/events` lists only the new provider's events.
  - It must answer even when `initialize()` reported a failure, which it does when the server can't be reached and there is no bootstrap. `status` is then `ERROR`.
- **`/evaluate`:**
  - `type` is `boolean`, `string`, `number` or `object`. Call the matching OpenFeature evaluation, for example `getBooleanDetails`.
  - Return the details as they come: `reason` is the OpenFeature reason, such as `STATIC`, `DEFAULT` or `ERROR`, and `errorCode` is the error code, such as `FLAG_NOT_FOUND`, or empty.
  - Evaluate on the request's thread. The runner times this call.
- **`/status`:** returns the provider status as an OpenFeature name: `NOT_READY`, `READY`, `STALE`, `ERROR` or `FATAL`.
- **`/events`:** lists the provider events in order. `type` is the OpenFeature event name, such as `PROVIDER_READY`, `PROVIDER_ERROR`, `PROVIDER_STALE` or `PROVIDER_CONFIGURATION_CHANGED`. `flagsChanged` lists the flag keys a configuration-changed event names.
- **Logs:** send them to stderr or the language's logging hook, never to stdout (SPEC §7.2).

### Options

`options` uses the SPEC §7.1 names. Durations are strings such as `"5s"`. Pass them to the provider as they are:

| Option | Meaning |
|---|---|
| `mode` | `polling` or `streaming` |
| `pollInterval` | default 30s, minimum 5s |
| `bootstrap` | a snapshot object in the GET /sdk/v1/flags format |
| `bootstrapFile` | the same snapshot object, which the **adapter** writes to a temporary file and passes to the provider as the bootstrap file path |
| `usageReporting` | `true` or `false` |
| `requestTimeout` | default 10s |
| `staleAfter` | how long without a successful fetch before `PROVIDER_STALE`; default 5m |

## Scenario format

```yaml
name: value-changed-polling          # unique
covers: value-changed                # a SPEC §7.3 case; see runner.Cases
description: A changed value is served within one poll interval.
steps:                               # each step does exactly one thing
  - server: {flags: {max-upload-mb: {type: number, value: 50}}}
  - init: {options: {mode: polling, pollInterval: 5s}, expect_status: READY}
  - evaluate: {flag: max-upload-mb, type: number, default: 0, value: 50, reason: STATIC}
  - server: {flags: {max-upload-mb: {type: number, value: 100}}}
  - eventually: {within: 6s, evaluate: {flag: max-upload-mb, type: number, default: 0, value: 100}}
  - expect: {changed: [max-upload-mb]}
```

| Step | What it does |
|---|---|
| `server` | Changes the fake server. `flags` replaces the snapshot and bumps the version. `sdk` is `up`, `down` (the port refuses connections) or `unauthorized` (every request gets 401). `latency` is a duration such as `"3s"`, `"hang"` or `"0s"`. `stream` is `up` or `refuse` (503). `drop_streams: true` closes open streams. |
| `init` | `POST /init`. `options` and `bootstrap` (flags) go to the provider; with `bootstrap_file: true` the bootstrap goes as `options.bootstrapFile`. `expect_status` checks the status `initialize()` resolved with. |
| `evaluate` | `POST /evaluate`. It checks `value` (compared as JSON), `error_code` (empty means none), `reason` if given, and `max_latency` if given. |
| `expect` | Checks `status`; `events` counts by type (a number, or `{min, max}`); `changed`, exactly the flag keys change events named, together; `requests` to a path, with `count` and optionally `last_event_id: present` or `if_none_match: present`; and `usage`, the summed usage report totals (`{}` means no reports). |
| `eventually` | Retries one `evaluate` or `expect` every 100ms until it passes, or fails after `within`. |
| `wait` | Waits a duration. |
| `shutdown` | `POST /shutdown`. After the last step the runner shuts the provider down anyway. |

## Fake server control API

The runner uses this API. You can also use it with `serve` while developing a provider. The SDK key is `ffs_conformance`.

| Request | Effect |
|---|---|
| `PUT /control/snapshot` `{"flags": {...}}` | Serve these flags at the next version, and push them to open streams. |
| `PUT /control/mode` `{"sdk", "latency", "stream"}` | Change how the SDK port behaves. Fields left out don't change. |
| `POST /control/drop-streams` | Close every open stream. |
| `GET /control/requests` | List the SDK requests received: method, path, `If-None-Match`, `Last-Event-ID`, time. |
| `GET /control/usage` | List the usage reports received. Invalid reports get 400 and aren't recorded. |
| `POST /control/reset` | Go back to no flags at version 1, serving normally, with nothing recorded. |
