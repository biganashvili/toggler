import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { Link, Navigate, NavLink, Route, Routes, useLocation, useNavigate } from "react-router";
import { problemMessage, type Api, type User } from "./api/client";
import { FlagPage } from "./pages/Flag";
import { FlagsPage } from "./pages/Flags";
import { LicenseBanner, LicensePage } from "./pages/License";
import { EnvironmentsPage } from "./pages/Environments";
import { SDKKeysPage } from "./pages/SDKKeys";
import { TokensPage } from "./pages/Tokens";
import { ChangePage, ChangesPage } from "./pages/Changes";
import { AuditPage } from "./pages/Audit";
import { UsersPage } from "./pages/Users";
import { ProjectLayout } from "./pages/Project";
import { ProjectsPage } from "./pages/Projects";
import { ErrorText, UNREACHABLE, useLoad, useSubmit } from "./load";
import { Session } from "./session";

type State =
  | { screen: "loading" }
  | { screen: "unreachable" }
  | { screen: "setup" }
  | { screen: "login"; notice?: string }
  | { screen: "set-password" }
  | { screen: "home"; user: User };

/**
 * The admin UI shell: the setup wizard on a new install, the login form
 * without a session, and the signed-in layout otherwise. A password link
 * (/set-password#token=…) opens the set-password form, signed in or not.
 */
export function App({ api }: { api: Api }) {
  const [state, setState] = useState<State>({ screen: "loading" });
  const location = useLocation();
  const navigate = useNavigate();
  // A password link's token, read from the address as it is now: pasting a
  // newer link into the same tab changes only the fragment, not the page.
  const linkToken = location.pathname === "/set-password" ? (new URLSearchParams(location.hash.slice(1)).get("token") ?? "") : null;
  // Whether the app opened on a password link; leaving it afterwards (to
  // log in) must not start over.
  const openedOnLink = useRef(linkToken !== null);

  const start = useCallback(async () => {
    if (openedOnLink.current) return setState({ screen: "set-password" });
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

  // A 401 from any call after login means the session ended (expired, or
  // ended elsewhere): back to the login form instead of failing every action.
  useEffect(() => {
    const ended = {
      onResponse({ request, response }: { request: Request; response: Response }) {
        const path = new URL(request.url).pathname;
        if (response.status === 401 && path !== "/api/v1/me" && path !== "/api/v1/auth/login") {
          setState((s) => (s.screen === "home" ? { screen: "login", notice: "Your session has ended. Log in again." } : s));
        }
        return undefined;
      },
    };
    api.use(ended);
    return () => api.eject(ended);
  }, [api]);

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
    case "set-password":
      return (
        <SetPasswordForm
          api={api}
          token={linkToken ?? ""}
          onDone={() => {
            // The link is spent: drop it from the address bar and history.
            navigate("/", { replace: true });
            setState({ screen: "login", notice: "Your password is set. Log in with it." });
          }}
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
        <ErrorText error={error} />
        <button type="submit" disabled={busy}>Create admin</button>
      </form>
    </Centered>
  );
}

function SetPasswordForm({ api, token, onDone }: { api: Api; token: string; onDone: () => void }) {
  const { error, setError, busy, submit } = useSubmit();

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const password = String(f.get("password"));
    if (password !== f.get("confirm")) {
      setError("The passwords do not match.");
      return;
    }
    void submit(async () => {
      const r = await api.POST("/api/v1/auth/set-password", { body: { token, password } });
      if (!r.response.ok) return problemMessage(r.error);
      onDone();
    });
  };

  return (
    <Centered>
      <form className="card" onSubmit={onSubmit}>
        <h1>Set your password</h1>
        {token ? (
          <>
            <p>Choose a password of at least 12 characters. This link works once.</p>
            <label>
              New password
              <input name="password" type="password" autoComplete="new-password" minLength={12} required />
            </label>
            <label>
              Confirm password
              <input name="confirm" type="password" autoComplete="new-password" minLength={12} required />
            </label>
            <ErrorText error={error} />
            <button type="submit" disabled={busy}>Set password</button>
          </>
        ) : (
          <p role="alert">This link is incomplete. Ask an admin for a new one.</p>
        )}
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
        <ErrorText error={error} />
        <button type="submit" disabled={busy}>Log in</button>
      </form>
    </Centered>
  );
}

function Shell({ api, user, onLoggedOut }: { api: Api; user: User; onLoggedOut: () => void }) {
  const { error, busy, submit } = useSubmit();
  // For the expiry banner on every page and the license page.
  const license = useLoad(() => api.GET("/api/v1/license"), [api]);

  const logout = () =>
    void submit(async () => {
      const r = await api.POST("/api/v1/auth/logout");
      if (!r.response.ok) return problemMessage(r.error);
      onLoggedOut();
    });

  return (
    <Session.Provider value={{ api, user }}>
      <div className="shell">
        <header>
          <Link to="/projects" className="brand">Toggler</Link>
          <span className="spacer" />
          <NavLink to="/changes">Changes</NavLink>
          <NavLink to="/audit">Audit log</NavLink>
          {user.role === "admin" && <NavLink to="/users">Users</NavLink>}
          <NavLink to="/tokens">API tokens</NavLink>
          <Link to="/license">License</Link>
          <span>{user.email}</span>
          <button type="button" onClick={logout} disabled={busy}>Log out</button>
        </header>
        <LicenseBanner state={license.data} />
        <ErrorText error={error} />
        <main>
          <Routes>
            <Route path="/" element={<Navigate to="/projects" replace />} />
            <Route path="/projects" element={<ProjectsPage />} />
            <Route path="/projects/:project" element={<ProjectLayout />}>
              <Route index element={<FlagsPage />} />
              <Route path="environments" element={<EnvironmentsPage />} />
              <Route path="sdk-keys" element={<SDKKeysPage />} />
              <Route path="flags/:flag" element={<FlagPage />} />
            </Route>
            <Route path="/changes" element={<ChangesPage />} />
            <Route path="/audit" element={<AuditPage />} />
            <Route path="/changes/:id" element={<ChangePage />} />
            <Route path="/users" element={<UsersPage />} />
            <Route path="/tokens" element={<TokensPage />} />
            <Route path="/license" element={<LicensePage state={license.data} error={license.error} onInstalled={license.reload} />} />
            <Route path="*" element={<p>There is no page here. <Link to="/projects">Go to projects</Link>.</p>} />
          </Routes>
        </main>
      </div>
    </Session.Provider>
  );
}
