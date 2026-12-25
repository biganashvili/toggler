# User provisioning has its own token, never sets roles, and deletes by disabling

An identity provider manages users through SCIM v2 (#36). As in ADR-0015, the account rules live in the core (`internal/auth`) and the protocol in `/ee/scim`.

**Its own token.** There is one SCIM token, which opens the SCIM endpoints and nothing else. An admin's API token would also open flags and the license, and would die with that admin's account, which the provider itself may disable.

**No roles.** Users it creates are members, and role attributes are ignored. Admins make admins.

**Deleting disables.** The audit log and change requests refer to users, so the row stays. But the email may later be given to somebody else, so the user also loses their password, API tokens, single sign-on accounts and admin role. When the provider creates that email again, the same row comes back with none of them. SCIM's `active: false` only disables, as an admin would: it is often temporary.

## Consequences

- The provider sees users it didn't create, so it can match them by email. It can disable any of them but the last enabled admin.
- The provider is the source of truth for `active`: it can enable a user that an admin disabled by hand.
- Once the license is read-only, the provider's changes answer 402, leavers included (ADR-0009). Admins must then disable them by hand, and the UI says so.
- Only users are supported, not groups. Attributes Toggler has no use for, such as names, are accepted and ignored.
