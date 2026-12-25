# Custom roles

Limit what a member can change, by project and environment. This is a paid feature: making and giving roles needs a [license](/api/license) that covers `roles`.

A member without a custom role can change flags everywhere. A member with one can still see everything, but can change only what the role allows. Admins are never limited.

## Example: keep developers out of production

1. Log in as an admin, open **Roles** and choose **New role**. Name it "Developer".
2. Allow **Manage project** for every project, with the environment left empty. Developers can then create flags.
3. Choose **Allow more**, and allow **Change values** for the environment `staging`. Repeat for each environment they may change.
4. Save the role. Under **Users**, choose "Developer" as each person's role.

The role counts at once, also for people who are logged in and for their API tokens. Production is refused because nothing allows it, and so is any environment you add later.

To let developers *request* changes to production instead, make it a [protected environment](/concepts#approvals), allow **Change values** there, and leave out **Review changes**.

## What each permission allows

| Permission | Allows |
|---|---|
| Manage project (`manage`) | Rename the project, add, rename and reorder its environments, and create, describe and delete flags. Creating projects needs it for every project |
| Change values (`edit`) | Change a flag's value, or request the change where the environment is protected |
| Review changes (`review`) | Approve and reject change requests |

Archiving or restoring a flag changes every environment. It needs **Manage project**, and **Change values** in all of the project's environments. Reviewing such a request needs **Review changes** in every protected one.

::: warning New flags reach every environment
Someone who can manage a project can create a flag, and its first value goes to every environment, production included. That matters only if code already running there asks for a flag with that key.
:::

A role that allows nothing can only read.

## New users

People who arrive through [single sign-on](/operate/single-sign-on) or [provisioning](/operate/user-provisioning) start as full members, who can change production. To limit them from the start, choose a **Role for new users** on the **Roles** page.

It applies to people who arrive from then on. Those already in Toggler keep their role, so check them under **Users**. When you add someone yourself, they are what you choose, and the default doesn't apply.

## When the license expires

Limits stay in force, whatever happens to the license, and new users still get the default role. 30 days after it expires, you can no longer change roles or give them to anyone. You can still make a user a full member or an admin.
