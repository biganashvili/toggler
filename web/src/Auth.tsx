import type { FormEvent, ReactNode } from "react";
import { problemMessage, type Api, type User } from "./api/client";
import { Brand } from "./ui/icons";
import { ErrorText, useLoad, useSubmit } from "./load";
import { Button, Input, Label, PageTitle, buttonLook, card, cx } from "./ui";

// The screens before the signed-in app: the setup wizard, setting a
// password from a link, and logging in.

export function Centered({ children }: { children: ReactNode }) {
  return (
    <main className="grid min-h-screen place-content-center justify-items-center gap-6 p-4">
      <Brand />
      {children}
    </main>
  );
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
      <form className={cx(card, "w-[min(24rem,calc(100vw-2rem))] p-7")} onSubmit={onSubmit}>
        <PageTitle>Set up Toggler</PageTitle>
        <p>Create the first admin account for this install.</p>
        <Label>
          Email
          <Input name="email" type="email" autoComplete="username" required />
        </Label>
        <Label>
          Password
          <Input name="password" type="password" autoComplete="new-password" required />
        </Label>
        <Label>
          Confirm password
          <Input name="confirm" type="password" autoComplete="new-password" required />
        </Label>
        <ErrorText error={error} />
        <Button type="submit" variant="primary" wide disabled={busy}>Create admin</Button>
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
      <form className={cx(card, "w-[min(24rem,calc(100vw-2rem))] p-7")} onSubmit={onSubmit}>
        <PageTitle>Set your password</PageTitle>
        {token ? (
          <>
            <p>Choose a password of at least 12 characters. This link works once.</p>
            <Label>
              New password
              <Input name="password" type="password" autoComplete="new-password" minLength={12} required />
            </Label>
            <Label>
              Confirm password
              <Input name="confirm" type="password" autoComplete="new-password" minLength={12} required />
            </Label>
            <ErrorText error={error} />
            <Button type="submit" variant="primary" wide disabled={busy}>Set password</Button>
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
  // Without a license this answers 402: then there is just no button.
  const sso = useLoad(() => api.GET("/api/v1/sso"), [api]).data;

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const body = { email: String(f.get("email")), password: String(f.get("password")) };
    void submit(() => logIn(api, body, onDone));
  };

  return (
    <Centered>
      <form className={cx(card, "w-[min(24rem,calc(100vw-2rem))] p-7")} onSubmit={onSubmit}>
        <PageTitle>Log in</PageTitle>
        {notice && <p>{notice}</p>}
        <Label>
          Email
          <Input name="email" type="email" autoComplete="username" required />
        </Label>
        <Label>
          Password
          <Input name="password" type="password" autoComplete="current-password" required />
        </Label>
        <ErrorText error={error} />
        <Button type="submit" variant="primary" wide disabled={busy}>Log in</Button>
        {/* A plain link: the server redirects the browser to the provider. */}
        {sso?.oidc && <a className={buttonLook({ wide: true })} href="/api/v1/sso/oidc/login">Log in with {sso.oidc.name}</a>}
        {sso?.saml && <a className={buttonLook({ wide: true })} href="/api/v1/sso/saml/login">Log in with {sso.saml.name}</a>}
      </form>
    </Centered>
  );
}

const SSO_ERRORS: Record<string, string> = {
  denied: "Your identity provider refused the login.",
  disabled: "Your user is disabled. Ask an admin to enable it.",
  email_not_verified: "Your identity provider hasn't verified your email address, so Toggler can't tell which user you are. Ask an admin for help.",
  expired: "The login took too long or was started in another browser. Try again.",
  no_account_id: "Your identity provider didn't send a permanent ID for your account. Ask an admin to check the SAML settings.",
  not_configured: "Single sign-on isn't set up.",
  other_identity: "Your email belongs to a user linked to another account at your identity provider. Ask an admin to reset that user's password, which unlinks it.",
  read_only: "The Toggler license has expired, so only people who have logged in this way before can. Ask an admin for help.",
  unreachable: "Toggler can't reach your identity provider. Try again later.",
};

/** Why single sign-on sent the browser back here, from the address's query, if it did. */
export function ssoNotice(search: string): string | undefined {
  const code = new URLSearchParams(search).get("sso_error");
  return code === null ? undefined : (SSO_ERRORS[code] ?? "Single sign-on failed. Try again, or ask an admin to check the server log.");
}

export const PASSWORDS_DIFFER = "The passwords do not match.";

/** The password a form with password and confirm fields chose, or undefined if the two differ. */
export function chosenPassword(f: FormData): string | undefined {
  const password = String(f.get("password"));
  return password === f.get("confirm") ? password : undefined;
}
