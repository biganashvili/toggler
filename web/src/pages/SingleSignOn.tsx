import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { problemMessage, type LicenseState, type OIDCSettings } from "../api/client";
import { ConfirmInline } from "../components/confirm";
import { CopyButton } from "../components/snippets";
import { ErrorText, useLoad, useSubmit } from "../load";
import { useSession } from "../session";

/** Admin only: the identity provider users may log in through (a paid feature). */
export function SingleSignOnPage({ license }: { license?: LicenseState }) {
  const { user } = useSession();
  const access = license?.features.find((f) => f.feature === "sso")?.access;
  return (
    <div className="page">
      <h1>Single sign-on</h1>
      {user.role !== "admin" ? (
        <p>Only admins can set up single sign-on.</p>
      ) : access === "locked" ? (
        <p>
          Single sign-on is a paid feature. <Link to="/license">Install a license</Link> that covers it to let users log in through your
          identity provider.
        </p>
      ) : (
        access && <Settings readOnly={access === "read_only"} />
      )}
    </div>
  );
}

function Settings({ readOnly }: { readOnly: boolean }) {
  const { api } = useSession();
  const settings = useLoad(() => api.GET("/api/v1/sso/oidc"), [api]);
  const s = settings.data;
  return (
    <>
      <p className="muted">
        Users log in through your OpenID Connect provider. The first time, they are matched to their Toggler user by email, which the provider
        must report as verified. Anyone new becomes a member. Passwords keep working.
      </p>
      {readOnly && <p role="status">The license has expired: users who have logged in this way before still can, but nothing here can be changed.</p>}
      <ErrorText error={settings.error} />
      {s && (
        <>
          <ProviderForm key={s.provider?.updated_at ?? "none"} settings={s} readOnly={readOnly} onChanged={settings.reload} />
          {s.provider && !readOnly && <RemoveProvider name={s.provider.name} onRemoved={settings.reload} />}
        </>
      )}
    </>
  );
}

function ProviderForm({ settings: { provider, redirect_url }, readOnly, onChanged }: { settings: OIDCSettings; readOnly: boolean; onChanged: () => Promise<void> }) {
  const { api } = useSession();
  const { error, busy, submit } = useSubmit();
  const [issuer, setIssuer] = useState(provider?.issuer ?? "");
  // The stored secret is kept only for the issuer it was given for.
  const keepsSecret = provider !== null && issuer.trim() === provider.issuer;

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const secret = String(f.get("client_secret"));
    void submit(async () => {
      const r = await api.PUT("/api/v1/sso/oidc", {
        body: {
          name: String(f.get("name")).trim(),
          issuer: issuer.trim(),
          client_id: String(f.get("client_id")).trim(),
          ...(secret ? { client_secret: secret } : {}),
        },
      });
      if (!r.data) return problemMessage(r.error);
      await onChanged();
    });
  };

  return (
    <form className="card" onSubmit={onSubmit} aria-label="OpenID Connect provider">
      <h2>OpenID Connect provider</h2>
      <label>
        Redirect URL
        <input readOnly value={redirect_url} onFocus={(e) => e.currentTarget.select()} />
      </label>
      <p className="hint muted">Register this address with your provider. <CopyButton text={redirect_url} label="Copy redirect URL" /></p>
      <label>
        Name
        <input name="name" required maxLength={50} defaultValue={provider?.name} placeholder="Okta" disabled={readOnly} />
      </label>
      <label>
        Issuer URL
        <input name="issuer" type="url" required value={issuer} onChange={(e) => setIssuer(e.target.value)} placeholder="https://login.example.com" disabled={readOnly} />
      </label>
      <label>
        Client ID
        <input name="client_id" required defaultValue={provider?.client_id} autoComplete="off" disabled={readOnly} />
      </label>
      <label>
        Client secret
        <input name="client_secret" type="password" autoComplete="new-password" required={!keepsSecret} disabled={readOnly} />
      </label>
      {keepsSecret && <p className="hint muted">Leave the secret empty to keep the current one.</p>}
      <ErrorText error={error} />
      {!readOnly && <button type="submit" disabled={busy}>{provider ? "Save" : "Turn on single sign-on"}</button>}
    </form>
  );
}

function RemoveProvider({ name, onRemoved }: { name: string; onRemoved: () => Promise<void> }) {
  const { api } = useSession();
  const { error, busy, submit } = useSubmit();
  const [confirming, setConfirming] = useState(false);
  const remove = () =>
    submit(async () => {
      const r = await api.DELETE("/api/v1/sso/oidc");
      if (!r.response.ok) return problemMessage(r.error);
      await onRemoved();
    });
  return (
    <>
      {confirming ? (
        <ConfirmInline label="Confirm turning off single sign-on" confirm="Yes, turn off" busy={busy} onConfirm={remove} onCancel={() => setConfirming(false)}>
          Nobody will be able to log in with {name}. Users without a password will need a password link.
        </ConfirmInline>
      ) : (
        <button type="button" className="danger" onClick={() => setConfirming(true)}>Turn off single sign-on</button>
      )}
      <ErrorText error={error} />
    </>
  );
}
