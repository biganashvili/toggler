# Single sign-on

Users can log in to the admin UI through your company's identity provider, over OpenID Connect or SAML 2.0. If yours supports both, OpenID Connect needs less setup. This is a paid feature: without a [license](/api/license) that covers `sso`, its endpoints answer `402`.

## Set up OpenID Connect

1. In Toggler, log in as an admin and open **Single sign-on**. Copy the **redirect URL**. It is `PUBLIC_URL` followed by `/api/v1/sso/oidc/callback`.
2. At your identity provider, create a web application that uses the authorization code flow, with that redirect URL. Allow the scopes `openid` and `email`.
3. Back in Toggler, enter a name for the login button, the provider's issuer URL, and the application's client ID and client secret.

Toggler checks that it can read the provider's configuration before it saves. The issuer must be written exactly as the provider reports it, including any trailing slash. It must use `https`, except on `localhost`.

The login page then shows **Log in with …** below the password form. Passwords keep working, so you can still get in if the provider is down.

## Set up SAML

`PUBLIC_URL` must start with `https://`, except on `localhost`. On plain http, browsers drop the cookie a SAML login needs.

1. In Toggler, log in as an admin and open **Single sign-on**. Under **SAML provider**, copy the **ACS URL** and the **entity ID**.
2. At your identity provider, create a SAML application with that ACS URL (also called the reply URL) and entity ID (also called the audience). Have it send:
   - a **permanent account ID**: a NameID in the `persistent` format, or an attribute of any name. It must never change or be given to someone else, so Toggler refuses the email address here.
   - the **email address**, in an attribute called `email`, `mail` or `emailAddress`, or under its standard OID or claim address. A NameID in the `emailAddress` format works too.
3. Leave request signing and assertion encryption off. Toggler uses neither. The provider must sign the response or the assertion, with SHA-256 or better.
4. Download the provider's metadata XML and paste it into Toggler, with a name for the login button. If the account ID is in an attribute, enter that attribute's name.
5. SAML has no standard way to say that an email address is verified, so you must vouch for it. Tick **This provider only sends email addresses it has verified** only if people can't change their own address there: whoever can type in an admin's address could log in as that admin. If you leave it off, a first login works only if the provider sends an `email_verified` attribute that is `true`.

Logins must start at Toggler's login page. Starting one from the provider's app dashboard doesn't work, because Toggler couldn't tell it from a link that logs you in as somebody else.

Toggler doesn't fetch new metadata by itself. The settings show when the provider's signing certificate expires. Paste the new metadata before the provider starts to sign with a new one.

## Which user someone logs in as

| Login through the provider | Result |
|---|---|
| First time, and a user has the same email | They log in as that user and keep the role |
| First time, and no user has the email | A new user is created as a **member**, with the [default role](/operate/custom-roles#new-users) if you set one |
| Any later time | The same user, even if their email at the provider has changed |
| The provider hasn't verified the email, on the first login | Refused |
| The user is disabled in Toggler | Refused |
| The user is already linked to another account at the provider | Refused |

Disabling someone at the provider stops new logins, but doesn't end a session they already have. To lock them out at once, disable the user in Toggler too, or let the provider do it through [user provisioning](/operate/user-provisioning).

If someone's account at the provider was replaced, reset their password in Toggler. That unlinks the old account, and their next login links the new one.

## If a login fails

The login page says why. The server log has the details, in the line `single sign-on failed`.

If every first login is refused because of the email, check that your provider sends the `email_verified` claim as `true`, in the ID token or from its user info endpoint. With SAML, see step 5 above.

If the login page says the provider didn't send a permanent ID, see step 2 of the SAML setup. The log line says what was sent instead.

## When the license expires

For 30 days nothing changes. After that, people who have logged in through the provider before still can, but nobody new, and the settings can't be changed.
