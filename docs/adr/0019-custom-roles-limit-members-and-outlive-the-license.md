# Custom roles limit members, and outlive the license

Licensed customers can limit what a user changes, by project and environment (#37). A user can, for example, be kept from changing production.

**One custom role on top of Member.** A member has at most one, a named list of grants. Without one they can do what members always could, so the free edition is unchanged. With one they can do only what it grants. There are no "deny" rules: a new environment is closed until a grant names it, rather than open until somebody remembers to forbid it.

**Three permissions.** `manage` is for the project itself, `edit` for values, `review` for change requests. Reading stays open to everyone signed in. What only admins may do can't be granted.

**Limits don't depend on the license.** The core enforces them (`internal/access`), and `/ee/roles` only manages roles. If a lapsed license lifted limits, not paying a bill would open production to everyone. So once the license is read-only, or gone, roles stay in force and can't be changed. An admin can still lift a user's limits, by setting them to Member through the free `PATCH /users/{id}`.

**Archiving counts as changing every environment,** because it does: it needs `edit` in all of them. Creating a flag needs only `manage`, although its first value goes to every environment. Approvals treat it the same way (PLAN A7), and a developer who can't create flags can't work.

## Consequences

- Someone with `manage` but no access to production can still create a flag that serves a value there. If code that already runs in production asks for that key, it gets the value.
- A role in use can't be deleted, since that would lift its users' limits.
- Deleting a user through SCIM keeps their custom role, so removing and adding someone at the provider doesn't lift it.
- Users that single sign-on or SCIM creates get the default role, if an admin has set one, and are full members otherwise. The default can't be deleted, and like other limits it outlives the license. A user SCIM deleted and creates again keeps their role, or gets the default if they had none. An admin who adds a user chooses for themselves, so the default doesn't apply.
- A test goes through every write in the API spec with a role that grants nothing and expects 403. A new write without a check fails it.
