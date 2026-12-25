import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { problemMessage, type LicenseState, type PaidFeature } from "../api/client";
import { ErrorText, useSubmit } from "../load";
import { useSession } from "../session";
import { Badge, Button, CardTitle, Label, PageTitle, Textarea, card, cx, hint, muted, narrowPage } from "../ui";

/** What each paid feature is, for people. */
const FEATURE_NAMES: Record<PaidFeature, string> = {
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
    <p role="status" className={cx("border-b px-5 py-3 lg:px-8", state.status === "expired" ? "border-destructive/25 bg-destructive/10 text-destructive" : "border-warning/30 bg-warning/10 text-warning")}>
      {text} {user.role === "admin" ? <Link to="/license">Install a new license</Link> : "Ask an admin to install a new license."}
    </p>
  );
}

/** The license: its status, the paid features it unlocks, and installing one (admins). */
export function LicensePage({ state, error, onInstalled }: { state?: LicenseState; error?: string; onInstalled: () => Promise<void> }) {
  const { user } = useSession();
  return (
    <div className={narrowPage}>
      <PageTitle>License</PageTitle>
      <ErrorText error={error} />
      {state && (
        <>
          <section className={card} aria-label="Current license">
            {state.license ? (
              <>
                <CardTitle>{state.license.licensee}</CardTitle>
                <p>{statusText(state)}</p>
                <p className={muted}>License {state.license.id}, installed {day(state.license.installed_at)}</p>
              </>
            ) : (
              <p>No license installed. Flags, environments, approvals and everything else in the free edition work without one; the paid features below need one.</p>
            )}
          </section>
          <section className={card} aria-label="Paid features">
            <CardTitle>Paid features</CardTitle>
            <ul className="grid divide-y divide-border">
              {state.features.map((f) => (
                <li key={f.feature} className="flex items-center justify-between gap-3 py-2.5">
                  <span>{FEATURE_NAMES[f.feature]}</span>
                  <Badge tone={f.access === "available" ? "success" : f.access === "locked" ? "neutral" : "warning"}>{ACCESS_TEXT[f.access]}</Badge>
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
    <form className={card} onSubmit={onSubmit} aria-label="Install a license">
      <CardTitle>Install a license</CardTitle>
      <Label>
        License file
        <Textarea className="font-mono" rows={5} value={text} onChange={(e) => setText(e.target.value)} placeholder="toggler-license-v1.…" />
      </Label>
      <p className={hint}>It is checked on this server, with no network access. The newest installed license replaces the current one.</p>
      <ErrorText error={error} />
      <Button type="submit" variant="primary" disabled={busy}>Install license</Button>
    </form>
  );
}
