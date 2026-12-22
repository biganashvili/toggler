# Approval workflows are free; changes apply automatically, with an emergency override

Most flag products sell approvals in their paid tier. Here they are free (PLAN P5, A3): a team of 20 should never need to pay. The paid edition is for single sign-on, user provisioning, fine-grained roles and audit export (PLAN P6).

In a protected environment, a change becomes a change request. It applies automatically, in the same transaction as the final required approval. There is no separate apply step and no "approved" status. Requesters can never approve their own requests, and that includes requests made with their API tokens (A6). A change request whose base value has since changed becomes stale (A4).

An admin can override with a required reason. The override is audited and fires a signed webhook (A5). Without the override, approvals would make kill switches useless during an incident. Turning protection off is allowed, but it is audited and fires the same webhook (A8).

## Consequences

- Creating a flag never needs approval, because no code depends on a brand-new flag. Archiving or restoring one does, because that changes what production serves (A7).
- Approvals can't be moved to the paid edition later without taking them away from users (ADR-0001).
