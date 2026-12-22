# One conformance runner drives every provider through a small HTTP adapter

The conformance suite (ADR-0007) has a single runner, written in Go and shipped in a Docker image together with the fake server and the scenarios. A provider takes part through a **test adapter**: a small HTTP server in the provider's own language, with five endpoints (`/init`, `/evaluate`, `/status`, `/events`, `/shutdown`), documented in `conformance/README.md`. Scenarios are YAML, but only the runner reads them.

The scenarios are where the behaviour is specified, so they must be interpreted the same way for every language. One runner guarantees that. A runner per language would mean three implementations of `eventually`, request counting and usage checks, all drifting apart. An HTTP adapter needs only each language's standard library: no YAML parser and no test framework.

## Considered Options

- **A runner in each provider's language:** each reads the YAML itself, giving three interpretations of one spec.
- **Adapter over stdin/stdout:** no port to manage, but the runner then has to own the provider's process, which doesn't fit a provider CI that already runs its own test harness. It also risks the provider's logs corrupting the protocol.

## Consequences

- Changing the adapter protocol means changing three repositories. Add endpoints and fields; don't change existing ones.
- Scenario timings are real, because SPEC §7.1 sets minimums such as a 5s poll interval. The suite takes about two minutes. Providers accept `staleAfter` so the staleness scenario doesn't need five minutes.
- The fake server builds its snapshots with the server's own encoder, so its formats can't drift from the real server. A provider passing the suite therefore speaks the real protocol.
