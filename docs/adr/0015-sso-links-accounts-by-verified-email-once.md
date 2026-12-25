# Single sign-on links an account by verified email once, then by the provider's own id

The first time someone logs in through an identity provider, they are matched to the user with the same email, but only if the provider says it has verified that email (`email_verified`). If there is no such user, one is created as a member, never an admin. The link is stored as the provider's issuer and subject, and later logins go by that alone (#34).

Without the verified check, anyone who can type an admin's address into their profile at the provider would become that admin. Emails also change hands: matching by email every time would give a new employee their predecessor's account. Issuer and subject never do.

These rules live in the core (`internal/auth`), so SAML (#35) uses the same ones (ADR-0016 says how it meets them). The protocol lives in `/ee/sso`. The core never imports it: `/ee` packages add their routes through `api.Host`, and only `cmd/server` names them (ADR-0001).

## Considered Options

- **Match by email on every login:** no table of links, but see above.
- **Never link, only create:** existing users would have to be recreated and lose their history.
- **Trust every email from the configured provider:** simpler for providers that don't send `email_verified`, but many let users edit their own address.

## Consequences

- A provider that doesn't send `email_verified`, in the ID token or the user info, can't log anyone in for the first time.
- A user is linked to at most one account per issuer. If their account there is replaced, an admin resets their password, which unlinks the old one.
- The client secret is stored as it is, because the server must send it to the provider. It is never returned by the API or written to the audit log, but a database dump contains it.
- A login's state, nonce and PKCE verifier travel in a short-lived cookie, so any server copy can finish a login that another started.
- Once the license is read-only, linked users still log in, but nobody new is linked or created (ADR-0009). With no license at all, only passwords work, so passwords are never switched off.
