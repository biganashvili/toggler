import { useState } from "react";
import { Link } from "react-router";
import { problemMessage, type LicenseState } from "../api/client";
import { ConfirmInline } from "../components/confirm";
import { ShownOnce } from "../components/secret";
import { CopyButton } from "../components/snippets";
import { when } from "../components/text";
import { ErrorText, useLoad, useSubmit } from "../load";
import { useSession } from "../session";

/** Admin only: lets an identity provider manage users through SCIM (a paid feature). */
export function ProvisioningPage({ license }: { license?: LicenseState }) {
  const { user } = useSession();
  const access = license?.features.find((f) => f.feature === "scim")?.access;
  return (
    <div className="page">
      <h1>User provisioning</h1>
      {user.role !== "admin" ? (
        <p>Only admins can set up user provisioning.</p>
      ) : access === "locked" ? (
        <p>
          User provisioning is a paid feature. <Link to="/license">Install a license</Link> that covers it to let your identity provider create
          and disable users.
        </p>
      ) : (
        access && <Settings readOnly={access === "read_only"} />
      )}
    </div>
  );
}

function Settings({ readOnly }: { readOnly: boolean }) {
  const { api } = useSession();
  const settings = useLoad(() => api.GET("/api/v1/scim/token"), [api]);
  const { error, busy, submit } = useSubmit();
  const [issued, setIssued] = useState<string>();
  const [confirming, setConfirming] = useState<"replace" | "revoke">();
  const s = settings.data;

  const create = () =>
    submit(async () => {
      const r = await api.POST("/api/v1/scim/token");
      if (!r.data) return problemMessage(r.error);
      setConfirming(undefined);
      setIssued(r.data.plain_token);
      await settings.reload();
    });
  const revoke = () =>
    submit(async () => {
      const r = await api.DELETE("/api/v1/scim/token");
      if (!r.response.ok) return problemMessage(r.error);
      setConfirming(undefined);
      setIssued(undefined);
      await settings.reload();
    });

  return (
    <>
      <p className="muted">
        Your identity provider creates, updates and disables users here, over SCIM 2.0. New users are members. Users it disables are signed out at
        once.
      </p>
      {readOnly && (
        <p role="status">The license has expired: your identity provider can't change users any more. Disable people who leave under Users.</p>
      )}
      <ErrorText error={settings.error} />
      {s && (
        <section className="card" aria-label="SCIM connection">
          <label>
            SCIM base URL
            <input readOnly value={s.base_url} onFocus={(e) => e.currentTarget.select()} />
          </label>
          <p className="hint muted">Enter this address and the token at your provider. <CopyButton text={s.base_url} label="Copy base URL" /></p>
          {s.token ? (
            <p>
              Token <code>{s.token.prefix}…</code>, created {when(s.token.created_at)}.{" "}
              {s.token.last_used_at ? `Last used ${when(s.token.last_used_at)}.` : "Never used."}
            </p>
          ) : (
            <p>No token yet, so no provider can connect.</p>
          )}
          {!readOnly && !confirming && (
            <div className="row">
              {s.token ? (
                <>
                  <button type="button" onClick={() => setConfirming("replace")}>Replace token</button>
                  <button type="button" className="danger" onClick={() => setConfirming("revoke")}>Revoke token</button>
                </>
              ) : (
                <button type="button" onClick={create} disabled={busy}>Create token</button>
              )}
            </div>
          )}
          {confirming && (
            <ConfirmInline
              label="Confirm the token change"
              confirm={`Yes, ${confirming}`}
              busy={busy}
              onConfirm={confirming === "replace" ? create : revoke}
              onCancel={() => setConfirming(undefined)}
            >
              The current token stops working at once{confirming === "replace" ? ", until you enter the new one at your provider" : ""}. Users stay as they are.
            </ConfirmInline>
          )}
          <ErrorText error={error} />
        </section>
      )}
      {issued && (
        <ShownOnce
          title="New SCIM token"
          label="SCIM token"
          value={issued}
          note={<><strong>Copy this token now.</strong> It is shown only once; Toggler keeps just its hash.</>}
          copies={[{ label: "Copy token", text: issued }]}
          onDone={() => setIssued(undefined)}
        />
      )}
    </>
  );
}
