---
layout: home
hero:
  name: Toggler
  text: Feature flags you host yourself
  tagline: One server, one Postgres database, and your first flag in 5 minutes.
  actions:
    - theme: brand
      text: Quickstart
      link: /quickstart
    - theme: alt
      text: Concepts
      link: /concepts
    - theme: alt
      text: GitHub
      link: https://github.com/biganashvili/toggler
features:
  - title: Only needs Postgres
    details: No Redis and no message queue. Run as many copies of the server as you like; a change reaches all of them within about a second.
  - title: Your app keeps working
    details: Providers evaluate flags in memory. If Toggler is unreachable, they keep the last values and never throw.
  - title: Works with OpenFeature
    details: Providers for Go, Node.js and Java, and the standard remote evaluation protocol (OFREP) for everything else.
  - title: Approvals included
    details: Protect production so changes need a review, with an audited override for emergencies. It's part of the free edition.
---
