# API reference

These pages are generated from the [OpenAPI 3.1 spec](https://github.com/biganashvili/toggler/blob/main/api/openapi.yaml) that the server is tested against. The admin UI uses the same public API, so anything it does, you can script.

## Authentication

| Endpoints | Send |
|---|---|
| `/api/v1/*` | `Authorization: Bearer fft_…`, an [API token](/api/api-tokens), or the session cookie from logging in |
| `/sdk/v1/*` | `Authorization: Bearer ffs_…`, an environment's [SDK key](/api/sdk-keys) |
| `/ofrep/v1/*` | The SDK key, as `Authorization: Bearer` or `X-API-Key` |

An API token acts as the user who created it, with that user's role, and follows the same approval rules. Create one under **API tokens** in the admin UI.

```shell
curl https://toggler.example.com/api/v1/projects \
  -H "Authorization: Bearer $TOGGLER_API_TOKEN"
```

## Errors

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problems, sent as `application/problem+json`.

| Status | Meaning |
|---|---|
| `401` | The credentials are missing or no longer valid |
| `402` | The feature needs a [license](/api/license) |
| `403` | Your role doesn't allow it, or you tried to approve your own change request |
| `409` | It conflicts with the current state, for example the value changed since the revision you sent |
| `422` | The request is well-formed, but a value in it isn't valid |
| `429` | Too many requests; wait as long as `Retry-After` says. SDK and OFREP endpoints are never limited |
| `503` | The server is starting up |

## Changing a value safely

Each flag value has a `revision`. Send the one you last saw as `expected_revision`. If someone changed the value in the meantime, nothing is overwritten: you get a `409` with the current value and revision.

In a protected environment, the same request returns `202` and a [change request](/api/change-requests) instead of `200`.

## Paging

Lists return at most `limit` items. When there are more, the response has a `next_cursor`; pass it as `cursor` to get the next page.
