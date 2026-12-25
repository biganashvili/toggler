# User provisioning

Your company's identity provider can create, update and disable Toggler users by itself, through SCIM 2.0. This is a paid feature: without a [license](/api/license) that covers `scim`, its endpoints answer `402`.

Provisioning manages accounts, but doesn't log anyone in. Set up [single sign-on](/operate/single-sign-on) as well: provisioned users have no password, unless an admin resets it to get them a password link.

## Set it up

1. In Toggler, log in as an admin and open **Provisioning**. Copy the **SCIM base URL** and create a token. The token is shown once.
2. At your identity provider, turn on SCIM provisioning for the Toggler application. Enter the base URL (also called the tenant URL) and the token, sent as a bearer token.
3. Map the user name and the primary or work email. The email must be the one the provider sends at single sign-on. If you map no email, the user name must be an email address.
4. Turn off group provisioning. Toggler supports only users.

Your Toggler server must be reachable from the provider.

## What the provider can do

| At the provider | In Toggler |
|---|---|
| Assign someone new | A new user is created as a **member**, with the [default role](/operate/custom-roles#new-users) if you set one |
| Assign someone whose email already has a user | The provider finds that user and manages it. The role stays |
| Change the user name or email | The email changes |
| Deactivate someone | The user is disabled, and their sessions end at once |
| Activate them again | The user is enabled, even if an admin had disabled them in Toggler |
| Delete someone | As deactivating. They also lose their password, API tokens, single sign-on accounts and admin role |

The provider can't make anyone an admin. It also can't disable the last enabled admin: that answers `409`. Keep one admin with a password who isn't assigned at the provider, so you can still get in if it fails.

Deleted users stay in Toggler's user list, disabled, because the audit log refers to them. If the provider creates the same email again, that user comes back as a member. They keep their custom role, or get the default one if they had none.

Names, groups and other attributes are accepted and ignored.

## Replace the token

**Replace token** creates a new one, and the old one stops working at once. Enter the new token at the provider right away; most providers retry changes that failed in between.

## When the license expires

For 30 days nothing changes. After that, the provider can still disable and delete users, so people who leave are shut out. Adding users, enabling them again and other changes are refused with `402` until you install a new license.
