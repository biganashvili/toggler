import { useCallback, useEffect, useRef, useState, type ComponentProps, type ReactNode } from "react";
import { Link, Navigate, NavLink, Route, Routes, useLocation, useNavigate } from "react-router";
import { problemMessage, type Api, type User } from "./api/client";
import { Centered, LoginForm, SetPasswordForm, SetupWizard, ssoNotice } from "./Auth";
import { FlagPage } from "./pages/Flag";
import { FlagsPage } from "./pages/Flags";
import { LicenseBanner, LicensePage } from "./pages/License";
import { EnvironmentsPage } from "./pages/Environments";
import { RolesPage } from "./pages/Roles";
import { SDKKeysPage } from "./pages/SDKKeys";
import { TokensPage } from "./pages/Tokens";
import { ChangePage, ChangesPage } from "./pages/Changes";
import { AuditPage } from "./pages/Audit";
import { AuditExportPage } from "./pages/AuditExport";
import { PasswordPage } from "./pages/Password";
import { ProvisioningPage } from "./pages/Provisioning";
import { SingleSignOnPage } from "./pages/SingleSignOn";
import { UsersPage } from "./pages/Users";
import { ProjectLayout } from "./pages/Project";
import { ProjectsPage } from "./pages/Projects";
import { ErrorText, UNREACHABLE, useLoad, useSubmit } from "./load";
import { Session } from "./session";
import { Button, cx } from "./ui";
import { Brand, Icon } from "./ui/icons";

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
  // Likewise why single sign-on failed, if it sent the browser here.
  const ssoFailure = useRef(ssoNotice(location.search));

  const start = useCallback(async () => {
    if (openedOnLink.current) return setState({ screen: "set-password" });
    try {
      const me = await api.GET("/api/v1/me");
      if (me.data) return setState({ screen: "home", user: me.data });
      const setup = await api.GET("/api/v1/setup");
      if (!setup.data) return setState({ screen: "unreachable" });
      setState(setup.data.needed ? { screen: "setup" } : { screen: "login", notice: ssoFailure.current });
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
      return (
        <Centered>
          <p aria-busy="true">Loading…</p>
        </Centered>
      );
    case "unreachable":
      return (
        <Centered>
          <p role="alert">{UNREACHABLE}</p>
        </Centered>
      );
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

function NavItem({ to, icon, children }: { to: string; icon: ComponentProps<typeof Icon>["name"]; children: ReactNode }) {
  return (
    <NavLink
      to={to}
      className={({ isActive }) =>
        cx(
          "flex items-center gap-3 rounded-lg px-3 py-2 font-medium transition-colors",
          isActive ? "bg-primary/10 text-link" : "text-foreground hover:bg-accent hover:text-title",
        )
      }
    >
      <Icon name={icon} />
      {children}
    </NavLink>
  );
}

function Shell({ api, user, onLoggedOut }: { api: Api; user: User; onLoggedOut: () => void }) {
  const { error, busy, submit } = useSubmit();
  const [menu, setMenu] = useState(false);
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
      <div className="lg:grid lg:min-h-screen lg:grid-cols-[15rem_minmax(0,1fr)]">
        <header className="border-b border-border bg-card lg:sticky lg:top-0 lg:flex lg:h-screen lg:flex-col lg:border-r lg:border-b-0">
          <div className="flex items-center justify-between px-5 py-4">
            <Link to="/projects" className="rounded">
              <Brand />
            </Link>
            <button
              type="button"
              className="cursor-pointer rounded-lg p-1.5 text-title hover:bg-accent lg:hidden"
              aria-label="Menu"
              aria-expanded={menu}
              aria-controls="menu"
              onClick={() => setMenu(!menu)}
            >
              <Icon name="menu" />
            </button>
          </div>
          {/* Always there on wide screens; behind the button on narrow ones. */}
          <div id="menu" className={cx("min-h-0 flex-1 flex-col lg:flex", menu ? "flex" : "hidden")}>
            <nav aria-label="Main" className="grid flex-1 content-start gap-1 overflow-y-auto px-3 pb-4" onClick={() => setMenu(false)}>
              <NavItem to="/projects" icon="projects">
                Projects
              </NavItem>
              <NavItem to="/changes" icon="changes">
                Changes
              </NavItem>
              <NavItem to="/audit" icon="audit">
                Audit log
              </NavItem>
              <NavItem to="/tokens" icon="tokens">
                API tokens
              </NavItem>
              <p className="mt-4 mb-1 px-3 text-xs font-medium text-muted-foreground">Settings</p>
              {user.role === "admin" && (
                <NavItem to="/users" icon="users">
                  Users
                </NavItem>
              )}
              {user.role === "admin" && (
                <NavItem to="/roles" icon="roles">
                  Roles
                </NavItem>
              )}
              {user.role === "admin" && (
                <NavItem to="/sso" icon="sso">
                  Single sign-on
                </NavItem>
              )}
              {user.role === "admin" && (
                <NavItem to="/provisioning" icon="provisioning">
                  Provisioning
                </NavItem>
              )}
              <NavItem to="/license" icon="license">
                License
              </NavItem>
            </nav>
            <div className="grid gap-3 border-t border-border px-5 py-4">
              <span className="truncate font-medium text-title" title={user.email}>
                {user.email}
              </span>
              <Link to="/password" onClick={() => setMenu(false)}>
                Change password
              </Link>
              <Button onClick={logout} disabled={busy}>
                Log out
              </Button>
              <ErrorText error={error} />
            </div>
          </div>
        </header>
        <div className="min-w-0">
          <LicenseBanner state={license.data} />
          <main className="px-5 py-6 lg:px-8 lg:py-8">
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
              <Route path="/audit" element={<AuditPage license={license.data} />} />
              <Route path="/audit/export" element={<AuditExportPage license={license.data} />} />
              <Route path="/changes/:id" element={<ChangePage />} />
              <Route path="/users" element={<UsersPage license={license.data} />} />
              <Route path="/roles" element={<RolesPage license={license.data} />} />
              <Route path="/sso" element={<SingleSignOnPage license={license.data} />} />
              <Route path="/provisioning" element={<ProvisioningPage license={license.data} />} />
              <Route path="/password" element={<PasswordPage />} />
              <Route path="/tokens" element={<TokensPage />} />
              <Route path="/license" element={<LicensePage state={license.data} error={license.error} onInstalled={license.reload} />} />
              <Route
                path="*"
                element={
                  <p>
                    There is no page here. <Link to="/projects">Go to projects</Link>.
                  </p>
                }
              />
            </Routes>
          </main>
        </div>
      </div>
    </Session.Provider>
  );
}
