import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { problemMessage, type LicenseState, type PaidFeature } from "../api/client";
import { ErrorText, useSubmit } from "../load";
import { useSession } from "../session";

/** What each paid feature is, for people. */
export const FEATURE_NAMES: Record<PaidFeature, string> = {
  sso: "Single sign-on (OIDC and SAML)",
  scim: "User provisioning (SCIM)",
  roles: "Fine-grained roles",
  audit_export: "Audit export and retention",
};

const ACCESS_TEXT = { locked: "Locked", available: "Available", read_only: "Read-only" } as const;

/** A date as YYYY-MM-DD (UTC), the same for everyone. */
const day = (iso: string) => iso.slice(0, 10);

/**
 * The warning every signed-in user sees from 30 days before the license
 * expires: then through its 30-day grace period, and once paid features are
 * read-only. Nothing without a license, or while plenty of time is left.
 */
export function LicenseBanner({ state }: { state?: LicenseState }) {
  const { user } = useSession();
  const l = state?.license;
  if (!state || !l) return null;
  let text: string;
  switch (state.status) {
    case "expiring":
      text = `Your Toggler license expires on ${day(l.expires_at)}. Paid features keep working for 30 days after that, then become read-only.`;
      break;
    case "grace":
      text = `Your Toggler license expired on ${day(l.expires_at)}. Paid features become read-only on ${day(l.read_only_at)}.`;
      break;
    case "expired":
      text = `Your Toggler license expired on ${day(l.expires_at)}. Paid features are read-only until a new license is installed.`;
      break;
    default:
      return null;
  }
  return (
    <p role="status" className={`banner ${state.status}`}>
      {text} {user.role === "admin" ? <Link to="/license">Install a new license</Link> : "Ask an admin to install a new license."}
    </p>
  );
}

/** The license: its status, the paid features it unlocks, and installing one (admins). */
export function LicensePage({ state, error, onInstalled }: { state?: LicenseState; error?: string; onInstalled: () => Promise<void> }) {
  const { user } = useSession();
  return (
    <div className="page">
      <h1>License</h1>
      <ErrorText error={error} />
      {state && (
        <>
          <section className="card" aria-label="Current license">
            {state.license ? (
              <>
                <h2>{state.license.licensee}</h2>
                <p>{statusText(state)}</p>
                <p className="muted">License {state.license.id}, installed {day(state.license.installed_at)}</p>
              </>
            ) : (
              <p>No license installed. Flags, environments, approvals and everything else in the free edition work without one; the paid features below need one.</p>
            )}
          </section>
          <section className="card" aria-label="Paid features">
            <h2>Paid features</h2>
            <ul className="plain">
              {state.features.map((f) => (
                <li key={f.feature} className="row">
                  <span>{FEATURE_NAMES[f.feature]}</span>
                  <span className={`badge ${f.access === "available" ? "" : "danger"}`}>{ACCESS_TEXT[f.access]}</span>
                </li>
              ))}
            </ul>
          </section>
        </>
      )}
      {user.role === "admin" && <InstallLicense onInstalled={onInstalled} />}
    </div>
  );
}

function statusText(s: LicenseState) {
  const l = s.license!;
  switch (s.status) {
    case "active":
      return `Valid until ${day(l.expires_at)}.`;
    case "expiring":
      return `Expires on ${day(l.expires_at)}.`;
    case "grace":
      return `Expired on ${day(l.expires_at)}. Paid features become read-only on ${day(l.read_only_at)}.`;
    default:
      return `Expired on ${day(l.expires_at)}. Paid features are read-only.`;
  }
}

function InstallLicense({ onInstalled }: { onInstalled: () => Promise<void> }) {
  const { api } = useSession();
  const { error, setError, busy, submit } = useSubmit();
  const [text, setText] = useState("");

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!text.trim()) return setError("Paste the license file's contents.");
    void submit(async () => {
      const r = await api.PUT("/api/v1/license", { body: { license: text.trim() } });
      if (!r.data) return problemMessage(r.error);
      setText("");
      await onInstalled();
    });
  };

  return (
    <form className="card" onSubmit={onSubmit} aria-label="Install a license">
      <h2>Install a license</h2>
      <label>
        License file
        <textarea rows={5} value={text} onChange={(e) => setText(e.target.value)} placeholder="toggler-license-v1.…" />
      </label>
      <p className="hint muted">It is checked on this server, with no network access. The newest installed license replaces the current one.</p>
      <ErrorText error={error} />
      <button type="submit" disabled={busy}>Install license</button>
    </form>
  );
}
