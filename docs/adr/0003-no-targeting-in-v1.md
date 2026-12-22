# Version 1 has one value per environment and no targeting

Each flag has exactly one value per environment, with no targeting rules and no percentage rollouts (PLAN F1). The competitors already give targeting away, so the product competes on being the simplest self-hosted flag service (PLAN P3). That makes a version with no targeting a credible launch rather than a gap.

## Consequences

- SDKs evaluate in-process from a snapshot with no evaluation context. OFREP accepts a context and ignores it.
- The snapshot format and provider contract assume no per-user evaluation. Targeting (roadmap item 4) will need a new snapshot format version that providers understand.
