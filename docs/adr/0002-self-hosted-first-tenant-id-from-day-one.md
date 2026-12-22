# Self-hosted first, with a tenant_id on every table from day one

Version 1 is self-hosted only, and runs one default tenant. Every top-level table still carries a `tenant_id` (PLAN P4). Running a multi-tenant cloud means billing, isolation and a 24/7 service, which is too much before anyone uses the product. Retrofitting tenant scoping into every table and query later would be a rewrite. The column costs almost nothing now and keeps a hosted cloud possible.

## Consequences

- Every query that reads tenant-owned data must filter by tenant, even though there is only one. Services are constructed with the tenant for this reason.
- A unique index allows exactly one tenant named `default`, which is created on first boot. A hosted cloud would create tenants by other means.
