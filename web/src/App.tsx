import { useCallback, useEffect, useState, type FormEvent } from "react";
import { problemMessage, type Api, type User } from "./api/client";

type State =
  | { screen: "loading" }
  | { screen: "unreachable" }
  | { screen: "setup" }
  | { screen: "login"; notice?: string }
  | { screen: "home"; user: User };

const UNREACHABLE = "Can't reach the server. Check that it is running, then reload the page.";

/**
 * The admin UI shell: the setup wizard on a new install, the login form
 * without a session, and the signed-in layout otherwise.
 */
export function App({ api }: { api: Api }) {
  const [state, setState] = useState<State>({ screen: "loading" });

  const start = useCallback(async () => {
    try {
      const me = await api.GET("/api/v1/me");
      if (me.data) return setState({ screen: "home", user: me.data });
      const setup = await api.GET("/api/v1/setup");
      if (!setup.data) return setState({ screen: "unreachable" });
      setState(setup.data.needed ? { screen: "setup" } : { screen: "login" });
    } catch {
      setState({ screen: "unreachable" });
    }
  }, [api]);

  useEffect(() => {
    void start();
  }, [start]);

  switch (state.screen) {
    case "loading":
      return <Centered><p aria-busy="true">Loading…</p></Centered>;
    case "unreachable":
      return <Centered><p role="alert">{UNREACHABLE}</p></Centered>;
    case "setup":
      return (
        <SetupWizard
          api={api}
          onDone={(user) => setState({ screen: "home", user })}
          onAlreadySetUp={() => setState({ screen: "login", notice: "This install is already set up. Log in instead." })}
        />
      );
    case "login":
      return <LoginForm api={api} notice={state.notice} onDone={(user) => setState({ screen: "home", user })} />;
    case "home":
      return <Shell api={api} user={state.user} onLoggedOut={() => setState({ screen: "login" })} />;
  }
}

function Centered({ children }: { children: React.ReactNode }) {
  return <main className="centered">{children}</main>;
}

/** Runs a form submission, turning thrown network errors into a message. */
function useSubmit() {
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const submit = async (run: () => Promise<string | undefined>) => {
    setBusy(true);
    setError(undefined);
    try {
      setError(await run());
    } catch {
      setError(UNREACHABLE);
    } finally {
      setBusy(false);
    }
  };
  return { error, setError, busy, submit };
}

/** Logs in and hands over the user, or returns the reason it failed. */
async function logIn(api: Api, body: { email: string; password: string }, onDone: (u: User) => void) {
  const login = await api.POST("/api/v1/auth/login", { body });
  if (!login.data) return problemMessage(login.error);
  onDone(login.data);
  return undefined;
}

function SetupWizard({
  api,
  onDone,
  onAlreadySetUp,
}: {
  api: Api;
  onDone: (u: User) => void;
  onAlreadySetUp: () => void;
}) {
  const { error, setError, busy, submit } = useSubmit();

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const email = String(f.get("email"));
    const password = String(f.get("password"));
    if (password !== f.get("confirm")) {
      setError("The passwords do not match.");
      return;
    }
    void submit(async () => {
      const created = await api.POST("/api/v1/setup", { body: { email, password } });
      if (created.response.status === 409) {
        onAlreadySetUp();
        return undefined;
      }
      if (!created.data) return problemMessage(created.error);
      // Setup creates the admin but no session; log in with the same details.
      return logIn(api, { email, password }, onDone);
    });
  };

  return (
    <Centered>
      <form className="card" onSubmit={onSubmit}>
        <h1>Set up Toggler</h1>
        <p>Create the first admin account for this install.</p>
        <label>
          Email
          <input name="email" type="email" autoComplete="username" required />
        </label>
        <label>
          Password
          <input name="password" type="password" autoComplete="new-password" required />
        </label>
        <label>
          Confirm password
          <input name="confirm" type="password" autoComplete="new-password" required />
        </label>
        {error && <p role="alert" className="error">{error}</p>}
        <button type="submit" disabled={busy}>Create admin</button>
      </form>
    </Centered>
  );
}

function LoginForm({ api, notice, onDone }: { api: Api; notice?: string; onDone: (u: User) => void }) {
  const { error, busy, submit } = useSubmit();

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const body = { email: String(f.get("email")), password: String(f.get("password")) };
    void submit(() => logIn(api, body, onDone));
  };

  return (
    <Centered>
      <form className="card" onSubmit={onSubmit}>
        <h1>Log in</h1>
        {notice && <p>{notice}</p>}
        <label>
          Email
          <input name="email" type="email" autoComplete="username" required />
        </label>
        <label>
          Password
          <input name="password" type="password" autoComplete="current-password" required />
        </label>
        {error && <p role="alert" className="error">{error}</p>}
        <button type="submit" disabled={busy}>Log in</button>
      </form>
    </Centered>
  );
}

function Shell({ api, user, onLoggedOut }: { api: Api; user: User; onLoggedOut: () => void }) {
  const { error, busy, submit } = useSubmit();

  const logout = () =>
    void submit(async () => {
      const r = await api.POST("/api/v1/auth/logout");
      if (!r.response.ok) return problemMessage(r.error);
      onLoggedOut();
      return undefined;
    });

  return (
    <div className="shell">
      <header>
        <strong>Toggler</strong>
        <span className="spacer" />
        <span>{user.email}</span>
        <button type="button" onClick={logout} disabled={busy}>Log out</button>
      </header>
      {error && <p role="alert" className="error">{error}</p>}
      <main>
        <p>You are signed in as {user.role} of {user.tenant.name}.</p>
      </main>
    </div>
  );
}
