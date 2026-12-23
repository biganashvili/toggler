# The OpenAPI spec is the API contract, and the tests enforce it

`api/openapi.yaml` (OpenAPI 3.1) documents every endpoint. The admin UI uses only the public REST API, through a TypeScript client generated from the spec (PLAN T2). The same spec drives the docs, and later the CLI and the Terraform provider.

The spec is kept honest by the tests, not by code generation. The e2e test client checks every response against the spec. A route the spec doesn't document may only answer 404 or 405. A full test run fails if any documented operation was never exercised. Handlers stay hand-written.

Event streams are the one exception to checking the body, because their bodies never end. For a `text/event-stream` response, the client checks that the operation documents that status with that content type. The stream tests check the events themselves, for example that each `snapshot` event's data equals the GET /sdk/v1/flags body.

## Considered Options

- **Generating server code from the spec:** that ties the handlers to a generator's shape.
- **Generating the spec from code annotations:** the spec then drifts toward whatever the code happens to do.
- **A separate spec linter in CI:** that only checks the spec is valid, not that it matches the server.

## Consequences

- Every new endpoint must be added to the spec and exercised by an e2e test, or `go test ./...` fails.
- The check runs in each test package that uses the harness, so each such package must exercise every documented operation.
- The contract covers the API under `/api` and `/sdk`, not the admin UI's pages. The server program also serves the UI at `/` (PLAN T2), and those pages answer 200 at paths the spec doesn't document. Tests fetch them with a plain HTTP client, not the checking one (`e2e/ui_test.go`).
