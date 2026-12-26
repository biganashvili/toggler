# Concepts

## Projects, environments and flags

A **project** groups the flags of one application or team. Each project has **environments** that you name yourself, such as `dev`, `staging` and `prod`.

A **flag** is defined once per project and has **one value in each environment**. Everyone in an environment gets the same value: Toggler has no per-user targeting or percentage rollouts yet.

| Type | Example |
|---|---|
| Boolean | `true` |
| String | `"Welcome back"` |
| Number | `50` |
| JSON object | `{"tier": "pro"}` |

A flag's key and type can't change, because your code depends on them. Its name and description can.

- **A new flag** starts with the same value in every environment, including protected ones.
- **A new environment** copies its values from an existing one. By default, that's the first in the list.

### Archiving

Archive a flag when your code no longer needs it. Toggler stops serving it, so any code that still asks for it gets its own default. You can restore an archived flag, or delete it permanently.

### Stale flags

Providers report how often each flag is evaluated: counts only, with no user data. A flag that hasn't been evaluated in any environment for 30 days is shown as **stale**, which makes it a candidate for cleanup. Flags read [through OFREP](/providers/ofrep) aren't counted, so they can look stale while in use.

## SDK keys and API tokens

| | SDK key (`ffs_…`) | API token (`fft_…`) |
|---|---|---|
| Used by | Your application | Scripts and CI |
| Can | Read one environment's flags and report usage | Do what its owner can do |
| Created by | Admins, per environment | Any user, for themselves |

Both are shown once, when you create them. Toggler stores only a hash.

To replace an SDK key without downtime, **rotate** it: you get a new key, and the old one keeps working for 24 hours, or another period you choose. If a key leaks, **revoke** it, and it stops working within about a second.

## Users and roles

| | Admin | Member |
|---|---|---|
| Change flags and their values | Yes | Yes |
| Request and review changes | Yes | Yes |
| Read the audit log | Yes | Yes |
| Manage users, SDK keys and environment protection | Yes | No |
| Override approvals in an emergency | Yes | No |

With a license, admins can also limit members to some projects and environments with [custom roles](/operate/custom-roles).

Toggler doesn't send email. When an admin adds a user or resets a password, they get a one-time link to pass on. It works for 72 hours by default.

To change your own password, choose **Change password** at the bottom of the menu. That logs you out everywhere else, but your API tokens keep working.

## Approvals

An admin can mark an environment as **protected** and choose how many approvals a change needs. From then on:

1. Changing a value there creates a **change request**, and nothing changes yet.
2. Other users review it. You can't approve your own request, not even with an API token.
3. The last approval needed applies the change immediately. A single rejection closes the request.

A request can also end without being applied:

| Status | Why |
|---|---|
| Stale | The value changed after the request was made, so it must be made again |
| Expired | Nobody finished reviewing it within 14 days |
| Cancelled | The person who made it withdrew it |

Creating a flag never needs approval. Archiving or restoring one does if any environment in the project is protected.

### Emergencies

Admins can skip approval with an **emergency override**, which requires a reason. It's marked in the audit log and, if you set [`EMERGENCY_WEBHOOK_URL`](/operate/install#emergency-webhook), sent to your webhook. Turning protection off is recorded the same way.

## Audit log

Every change is recorded with who made it, when, and the value before and after. The free edition keeps the log forever.

## How changes reach your app

Each server copy keeps every environment's flags in memory and answers your apps from there, so serving flags doesn't depend on Postgres being up. When a value changes, Postgres notifies every copy, and each one reloads within about a second.

Your app gets the change in one of two ways:

| Mode | A change arrives | Use it when |
|---|---|---|
| Polling (default) | At the next poll, every 30 seconds unless you change it | You want the simplest setup; it works through any proxy |
| Streaming | Usually within a second | You need fast kill switches; see [Load balancers](/operate/load-balancers) |

Evaluating a flag never makes a network call. [Outages and events](/providers/behavior) explains what happens when Toggler can't be reached.
