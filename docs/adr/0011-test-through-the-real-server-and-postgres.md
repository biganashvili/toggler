# Server tests run the real program against a real Postgres

Server behaviour is tested at one seam: the compiled server program, run as a black box. Tests set environment variables and observe HTTP responses, JSON logs and the exit code. Each test gets its own fresh database on a real Postgres, set with `TOGGLER_TEST_DATABASE_URL`. Postgres is queried directly only when the acceptance criterion is about stored data, such as hashes, migration history or the single default tenant. There are no mocks of the database or of internal packages.

A flag service's risky behaviour lives where the pieces meet: transactions, advisory locks, snapshot reloads, startup order and concurrent server copies. Mocks would hide exactly those. Tests at this seam also survive any internal refactor.

## Consequences

- **Local setup:** running the tests needs a Postgres where the test user can create databases. CI provides one as a service.
- **Speed:** each test starts a process, about 0.1–0.5s. The suite stays fast because the server starts quickly.
- **Faults:** to test recovery from faults outside the server, such as a lost notification or a dropped connection, tests may also act on Postgres directly. For example, they change data without notifying, or end the server's listening connection. They still observe the result only through the server.
- **Races:** races inside a single process, such as concurrent snapshot reloads, can't be triggered reliably from outside. They are handled by design and covered by review, not by tests.
- **Timing a unit seam can show faster:** behaviour that only shows over real time, such as the emergency webhook's 5-second timeout, is also tested at the package that owns it (`internal/webhook`), with the time injected. The e2e tests still cover delivery as a receiver sees it.
- **Static files have a unit seam too:** how the embedded admin UI is served (falling back to index.html for client routes, caching, 404s for missing assets) is tested at `web.Handler`, with a fake build in place of the embedded one. That build changes with every UI change, so a fake is the only stable input. The e2e tests still check that the real program serves the UI at `/` without hiding API routes.
- **Proving tests can fail:** a test that can't fail is worthless. Its value is checked by breaking the behaviour it covers on purpose, for example removing the migration lock.
