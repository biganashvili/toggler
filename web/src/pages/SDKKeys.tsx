import { useState } from "react";
import { problemMessage, type Environment } from "../api/client";
import type { components } from "../api/schema";
import { CopyButton, Snippets } from "../components/snippets";
import { ErrorText, useLoad, useSubmit } from "../load";
import { useSession } from "../session";
import { ordered, useProject } from "./Project";

type SDKKey = components["schemas"]["SDKKey"];

/** How long a rotated key keeps working, for the rotate menu. */
const CHANGEOVERS = [
  { label: "24 hours", seconds: 86400 },
  { label: "1 hour", seconds: 3600 },
  { label: "7 days", seconds: 7 * 86400 },
  { label: "No changeover: stop it now", seconds: 0 },
];

/** Admin only: each environment's SDK keys, and code to use them. */
export function SDKKeysPage() {
  const { project } = useProject();
  const envs = ordered(project);
  return (
    <>
      <p className="muted">
        Providers use an SDK key to read one environment's flags. Keys are read-only. Rotate a key to replace it without downtime: the old
        key keeps working for the changeover you choose. Revoke a leaked key to stop it at once.
      </p>
      {envs.length === 0 && <p>No environments yet. Create one on the Environments tab first.</p>}
      {envs.map((e) => (
        <EnvironmentKeys key={e.id} env={e} />
      ))}
    </>
  );
}

function EnvironmentKeys({ env }: { env: Environment }) {
  const { api } = useSession();
  const { project } = useProject();
  const path = { project: project.key, env: env.key };
  const keys = useLoad(() => api.GET("/api/v1/projects/{project}/environments/{env}/sdk-keys", { params: { path } }), [api, project.key, env.key]);
  const [issued, setIssued] = useState<string>();
  const { error, busy, submit } = useSubmit();

  const create = () =>
    submit(async () => {
      const r = await api.POST("/api/v1/projects/{project}/environments/{env}/sdk-keys", { params: { path } });
      if (!r.data) return problemMessage(r.error);
      setIssued(r.data.key);
      await keys.reload();
    });

  return (
    <section className="card keys" aria-label={env.name}>
      <div className="row">
        <h2>{env.name}</h2>
        <code className="muted">{env.key}</code>
        <span className="spacer" />
        <button type="button" onClick={() => void create()} disabled={busy}>
          Create key
        </button>
      </div>
      <ErrorText error={error ?? keys.error} />
      {issued && <IssuedKey value={issued} onDone={() => setIssued(undefined)} />}
      {keys.data && keys.data.items.length === 0 && <p className="muted">No keys yet.</p>}
      {keys.data && keys.data.items.length > 0 && (
        <table aria-label={`${env.name} SDK keys`}>
          <thead>
            <tr>
              <th>Key</th>
              <th>Created</th>
              <th>State</th>
              <th>
                <span className="visually-hidden">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {keys.data.items.map((k) => (
              <KeyRow key={k.id} sdkKey={k} env={env} onIssued={setIssued} onChanged={keys.reload} />
            ))}
          </tbody>
        </table>
      )}
      <details>
        <summary>Use a key in code</summary>
        <p className="muted">
          Each snippet reads the key from <code>TOGGLER_SDK_KEY</code>, so it stays out of your code.
        </p>
        <Snippets baseUrl={window.location.origin} />
      </details>
    </section>
  );
}

/** A new key, shown this once. */
function IssuedKey({ value, onDone }: { value: string; onDone: () => void }) {
  return (
    <div className="issued" role="region" aria-label="New SDK key">
      <p>
        <strong>Copy this key now.</strong> It is shown only once; Toggler keeps just its hash.
      </p>
      <input readOnly value={value} aria-label="SDK key" onFocus={(e) => e.currentTarget.select()} />
      <div className="row">
        <CopyButton text={value} label="Copy key" />
        <CopyButton text={`export TOGGLER_SDK_KEY=${value}`} label="Copy as export line" />
        <span className="spacer" />
        <button type="button" onClick={onDone}>
          I've stored it
        </button>
      </div>
    </div>
  );
}

const when = (t: string) => new Date(t).toLocaleString();

function state(k: SDKKey): string {
  switch (k.status) {
    case "active":
      return "Active";
    case "expiring":
      return `Works until ${when(k.expires_at!)}`;
    case "expired":
      return `Expired ${when(k.expires_at!)}`;
    case "revoked":
      return `Revoked ${when(k.revoked_at!)}`;
  }
}

function KeyRow({ sdkKey: k, env, onIssued, onChanged }: { sdkKey: SDKKey; env: Environment; onIssued: (key: string) => void; onChanged: () => Promise<void> }) {
  const { api } = useSession();
  const { project } = useProject();
  const path = { project: project.key, env: env.key, id: k.id };
  const [changeover, setChangeover] = useState(String(CHANGEOVERS[0]!.seconds));
  const [confirming, setConfirming] = useState(false);
  const { error, busy, submit } = useSubmit();
  const usable = k.status === "active" || k.status === "expiring";

  const rotate = () =>
    submit(async () => {
      const r = await api.POST("/api/v1/projects/{project}/environments/{env}/sdk-keys/{id}/rotate", {
        params: { path },
        body: { expires_in: Number(changeover) },
      });
      if (!r.data) return problemMessage(r.error);
      onIssued(r.data.key);
      await onChanged();
    });

  const revoke = () =>
    submit(async () => {
      const r = await api.DELETE("/api/v1/projects/{project}/environments/{env}/sdk-keys/{id}", { params: { path } });
      if (!r.response.ok) return problemMessage(r.error);
      setConfirming(false);
      await onChanged();
    });

  return (
    <tr className={usable ? undefined : "muted"}>
      <td>
        <code>{k.prefix}…</code>
      </td>
      <td>{when(k.created_at)}</td>
      <td>{state(k)}</td>
      <td>
        {usable && !confirming && (
          <div className="row">
            <label className="inline">
              <span className="visually-hidden">Changeover for {k.prefix}</span>
              <select value={changeover} onChange={(e) => setChangeover(e.target.value)} disabled={busy}>
                {CHANGEOVERS.map((c) => (
                  <option key={c.seconds} value={c.seconds}>
                    Old key works {c.seconds ? `for ${c.label}` : "no longer"}
                  </option>
                ))}
              </select>
            </label>
            <button type="button" onClick={() => void rotate()} disabled={busy} aria-label={`Rotate ${k.prefix}`}>
              Rotate
            </button>
            <button type="button" className="danger" onClick={() => setConfirming(true)} disabled={busy} aria-label={`Revoke ${k.prefix}`}>
              Revoke
            </button>
          </div>
        )}
        {confirming && (
          <span role="group" aria-label={`Confirm revoking ${k.prefix}`}>
            Revoke {k.prefix}… now? Providers using it get 401 at once.{" "}
            <button type="button" className="danger" onClick={() => void revoke()} disabled={busy}>
              Yes, revoke
            </button>
            <button type="button" onClick={() => setConfirming(false)}>
              Cancel
            </button>
          </span>
        )}
        <ErrorText error={error} />
      </td>
    </tr>
  );
}
