# SAML emails are vouched for by the admin, and account IDs must be permanent

SAML logins follow the account rules of ADR-0015 (#35), but SAML lacks the two things those rules rest on.

**A verified email.** There is no standard counterpart to `email_verified`. The admin says whether the provider only sends addresses it has verified (`trust_emails`, off by default). Without that, a first login needs an `email_verified` attribute that is `true`. One that is sent and not `true` is always obeyed.

**An ID that is never reused.** Many providers send the email address as the NameID. Linking by it would give a new employee their predecessor's user. So the ID must be a NameID in the persistent format, which we ask for, or an attribute the admin names. An ID equal to the email address is refused, however it is labelled.

Accounts are stored with the issuer `saml:<entity ID>`, because a provider can use one name for both protocols (Keycloak does) and number its accounts differently in each.

## Considered Options

- **Trust every email from the configured provider:** less to set up, but it silently drops the rule that keeps someone from typing in an admin's address.
- **Accept an email NameID as the ID:** works out of the box with more providers, but breaks when an address changes hands.
- **Logins started at the provider:** nothing ties the response to a browser that asked for it, so any page could log its visitor in as somebody else.
- **Fetch the metadata from a URL:** would pick up new certificates by itself, but it makes the server call an address and trust whatever answers. Pasting can be added to later.

## Consequences

- The provider's page posts the response to us from another site. Browsers send only `SameSite=None` cookies along, which must be `Secure`, so SAML needs an https `PUBLIC_URL` (or localhost), unlike the rest of the server (ADR-0013). The cookie holds just the request's ID. The response is signed and must name that ID.
- That post is a write, but logging in must go on while the license is read-only (ADR-0009). Such routes are registered with `api.Host.HandleUngatedWrite`, which exempts them from the gate, and check `Writable` before they link anyone.
- Each assertion logs in once. Used ones are kept in Postgres until they expire, so every server copy knows them.
- Requests are not signed and encrypted assertions are refused, so there is no key to keep.
