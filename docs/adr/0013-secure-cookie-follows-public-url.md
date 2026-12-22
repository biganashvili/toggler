# The session cookie's Secure flag follows PUBLIC_URL

PLAN S5 says session cookies are Secure. That holds for an https `PUBLIC_URL`, and for http on localhost, which browsers treat as secure. On any other plain-http `PUBLIC_URL`, the flag is dropped and the server logs a warning at startup, because otherwise browsers never send a Secure cookie back over http and login could never work. Many self-hosted installs start on a plain-http internal address, so this deviation is deliberate. Don't "fix" it by always setting Secure.

## Consequences

gosec rule G124 is suppressed for the session cookie code in `.golangci.yml`, with this reason.
