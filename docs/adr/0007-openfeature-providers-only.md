# Clients are OpenFeature providers only, kept identical by a shared conformance suite

There is no custom SDK interface. Clients are OpenFeature providers for Go, Node and Java (PLAN T8), plus OFREP endpoints so generic OpenFeature remote providers work with no install (PLAN T7). This cuts the SDK work to about a third. It also lets customers switch to the product, or away from it, without changing code, which lowers the cost of trying it.

Each provider lives in its own repository, because each package system has its own release flow. A conformance suite in the main repository keeps their behaviour identical: a fake server controlled over HTTP, plus scenarios that work for any language. Every provider must pass it in CI (PLAN T10; SPEC §7.3).

## Consequences

- Provider behaviour is defined by the conformance scenarios, not by any one implementation. Fixing a bug in one provider means adding a scenario first.
- Anything OpenFeature can't express, such as stale-flag usage reporting, has to work through provider events and hooks.
