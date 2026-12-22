# Open core: Apache 2.0, plus a commercially licensed /ee directory

The product is for other companies (PLAN P1), and in this market developers adopt tools they can self-host for free. So the core is Apache 2.0, and the governance features companies pay for live under `/ee` with a commercial license (PLAN P2, P6). Everything ships as one build, and a license file unlocks `/ee` (see ADR-0009).

## Considered Options

- **AGPL or FSL core:** these protect better against cloud providers reselling the product, but they slow adoption. Adoption matters more at this stage.
- **Fully proprietary:** no free self-host option, which loses the wedge against Unleash, Flagsmith, GrowthBook and flagd.

## Consequences

- Code under `/ee` must never be imported by the Apache core in a way that makes the core depend on it.
- Moving a feature from `/ee` into the core is easy. Moving one the other way is effectively impossible, because Apache grants can't be taken back. Approvals were put in the free edition on purpose (ADR-0008).
