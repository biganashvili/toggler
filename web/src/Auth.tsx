import type { FormEvent, ReactNode } from "react";
import { problemMessage, type Api, type User } from "./api/client";
import { ErrorText, useSubmit } from "./load";

// The screens before the signed-in app: the setup wizard, setting a
// password from a link, and logging in.

export function Centered({ children }: { children: ReactNode }) {
  return <main className="centered">{children}</main>;
}

/** Logs in and hands over the user, or returns the reason it failed. */
async function logIn(api: Api, body: { email: string; password: string }, onDone: (u: User) => void) {
  const login = await api.POST("/api/v1/auth/login", { body });
  if (!login.data) return problemMessage(login.error);
  onDone(login.data);
  return undefined;
}

export function SetupWizard({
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
    const password = chosenPassword(f);
    if (password === undefined) {
      setError(PASSWORDS_DIFFER);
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

export function SetPasswordForm({ api, token, onDone }: { api: Api; token: string; onDone: () => void }) {
  const { error, setError, busy, submit } = useSubmit();

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const password = chosenPassword(f);
    if (password === undefined) {
      setError(PASSWORDS_DIFFER);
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

export function LoginForm({ api, notice, onDone }: { api: Api; notice?: string; onDone: (u: User) => void }) {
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

const PASSWORDS_DIFFER = "The passwords do not match.";

/** The password a form with password and confirm fields chose, or undefined if the two differ. */
function chosenPassword(f: FormData): string | undefined {
  const password = String(f.get("password"));
  return password === f.get("confirm") ? password : undefined;
}
