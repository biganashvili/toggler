# Single sign-on

Users can log in to the admin UI through your company's identity provider, if it supports OpenID Connect. This is a paid feature: without a [license](/api/license) that covers `sso`, its endpoints answer `402`.

## Set it up

1. In Toggler, log in as an admin and open **Single sign-on**. Copy the **redirect URL**. It is `PUBLIC_URL` followed by `/api/v1/sso/oidc/callback`.
2. At your identity provider, create a web application that uses the authorization code flow, with that redirect URL. Allow the scopes `openid` and `email`.
3. Back in Toggler, enter a name for the login button, the provider's issuer URL, and the application's client ID and client secret.

Toggler checks that it can read the provider's configuration before it saves. The issuer must be written exactly as the provider reports it, including any trailing slash. It must use `https`, except on `localhost`.

The login page then shows **Log in with …** below the password form. Passwords keep working, so you can still get in if the provider is down.

## Which user someone logs in as

| Login through the provider | Result |
|---|---|
| First time, and a user has the same email | They log in as that user and keep the role |
| First time, and no user has the email | A new user is created as a **member** |
| Any later time | The same user, even if their email at the provider has changed |
| The provider hasn't verified the email, on the first login | Refused |
| The user is disabled in Toggler | Refused |
| The user is already linked to another account at the provider | Refused |

Disabling someone at the provider stops new logins, but doesn't end a session they already have. To lock them out at once, disable the user in Toggler too.

If someone's account at the provider was replaced, reset their password in Toggler. That unlinks the old account, and their next login links the new one.

## If a login fails

The login page says why. The server log has the details, in the line `single sign-on failed`.

If every first login is refused because of the email, check that your provider sends the `email_verified` claim as `true`, in the ID token or from its user info endpoint.

## When the license expires

For 30 days nothing changes. After that, people who have logged in through the provider before still can, but nobody new, and the settings can't be changed.
