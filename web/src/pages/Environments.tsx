import { useState, type FormEvent } from "react";
import { problemMessage, type Environment, type EnvironmentEdit } from "../api/client";
import { approvals, SLUG_PATTERN } from "../components/text";
import { can } from "../access";
import { ErrorText, useSubmit } from "../load";
import { useSession } from "../session";
import { ordered, useProject } from "./Project";


/** The project's environments: create, rename, reorder, and protection. */
export function EnvironmentsPage() {
  const { user } = useSession();
  const { project } = useProject();
  const envs = ordered(project);
  return (
    <>
      {envs.length === 0 ? (
        <p>No environments yet. Flags need at least one; create it below.</p>
      ) : (
        <ul aria-label="Environments" className="plain envs">
          {envs.map((e, i) => (
            <EnvironmentItem key={e.id} env={e} position={i + 1} last={i === envs.length - 1} />
          ))}
        </ul>
      )}
      {can(user, "manage", project.key) && <CreateEnvironment envs={envs} />}
    </>
  );
}

/** PATCHes the environment, then reloads the project to show the result. */
function useEditEnvironment(env: Environment) {
  const { api } = useSession();
  const { project, reloadProject } = useProject();
  const state = useSubmit();
  const edit = (body: EnvironmentEdit, then?: () => void) =>
    state.submit(async () => {
      const r = await api.PATCH("/api/v1/projects/{project}/environments/{env}", {
        params: { path: { project: project.key, env: env.key } },
        body,
      });
      if (!r.data) return problemMessage(r.error);
      then?.();
      await reloadProject();
    });
  return { ...state, edit };
}

/** One environment; position is its 1-based place in the list. */
function EnvironmentItem({ env, position, last }: { env: Environment; position: number; last: boolean }) {
  const { user } = useSession();
  const { project } = useProject();
  const mayManage = can(user, "manage", project.key);
  const { error, busy, edit } = useEditEnvironment(env);
  const [renaming, setRenaming] = useState(false);

  const onRename = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const name = String(new FormData(e.currentTarget).get("name")).trim();
    void edit({ name }, () => setRenaming(false));
  };

  return (
    <li className="card">
      <div className="row">
        {renaming ? (
          <form onSubmit={onRename} className="inline">
            <label>
              Name
              <input name="name" defaultValue={env.name} required autoFocus />
            </label>
            <button type="submit" disabled={busy}>Save</button>
            <button type="button" onClick={() => setRenaming(false)}>Cancel</button>
          </form>
        ) : (
          <>
            <h2>{env.name}</h2>
            <code className="muted">{env.key}</code>
            {mayManage && <button type="button" onClick={() => setRenaming(true)}>Rename</button>}
          </>
        )}
        <span className="spacer" />
        <button type="button" aria-label={`Move ${env.name} up`} disabled={position === 1 || busy || !mayManage} onClick={() => edit({ position: position - 1 })}>
          Move up
        </button>
        <button type="button" aria-label={`Move ${env.name} down`} disabled={last || busy || !mayManage} onClick={() => edit({ position: position + 1 })}>
          Move down
        </button>
      </div>
      <p>{env.protected ? `Protected: ${approvals(env.required_approvals)} needed` : "Not protected"}</p>
      {user.role === "admin" && <Protection env={env} />}
      <ErrorText error={error} />
    </li>
  );
}

/** Admin only: whether changes here need approval, and how many. */
function Protection({ env }: { env: Environment }) {
  const { error, setError, busy, edit } = useEditEnvironment(env);
  const [on, setOn] = useState(env.protected);
  const [approvals, setApprovals] = useState(String(Math.max(1, env.required_approvals)));
  const [reason, setReason] = useState("");
  const turningOff = env.protected && !on;

  const onSave = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (turningOff) {
      if (!reason.trim()) return setError("Give a reason: turning protection off is recorded as an emergency and fires the emergency webhook.");
      return void edit({ protected: false, reason: reason.trim() }, () => setReason(""));
    }
    const n = Number(approvals);
    if (on && (!Number.isInteger(n) || n < 1)) return setError("Required approvals must be a whole number, at least 1.");
    void edit(on ? { protected: true, required_approvals: n } : { protected: false });
  };

  return (
    <form className="protection" onSubmit={onSave} aria-label={`Protection of ${env.name}`}>
      <label className="inline">
        <input type="checkbox" checked={on} onChange={(e) => setOn(e.target.checked)} />
        Protected
      </label>
      {on && (
        <label className="inline">
          Required approvals
          <input type="number" min={1} step={1} value={approvals} onChange={(e) => setApprovals(e.target.value)} />
        </label>
      )}
      {turningOff && (
        <label>
          Reason for turning protection off
          <input value={reason} onChange={(e) => setReason(e.target.value)} />
        </label>
      )}
      <ErrorText error={error} />
      <button type="submit" disabled={busy}>Save protection</button>
    </form>
  );
}

function CreateEnvironment({ envs }: { envs: Environment[] }) {
  const { api } = useSession();
  const { project, reloadProject } = useProject();
  const { error, busy, submit } = useSubmit();

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = e.currentTarget;
    const f = new FormData(form);
    const name = String(f.get("name") || "");
    const source = String(f.get("source") || "");
    void submit(async () => {
      const r = await api.POST("/api/v1/projects/{project}/environments", {
        params: { path: { project: project.key } },
        body: { key: String(f.get("key")), ...(name && { name }), ...(source && { source }) },
      });
      if (!r.data) return problemMessage(r.error);
      form.reset();
      await reloadProject();
    });
  };

  return (
    <form className="card" onSubmit={onSubmit}>
      <h2>New environment</h2>
      <label>
        Key
        <input name="key" required pattern={SLUG_PATTERN} title="Lowercase letters, digits and dashes" />
      </label>
      <label>
        Name
        <input name="name" />
      </label>
      {envs.length > 0 && (
        <label>
          Copy values from
          <select name="source" defaultValue={envs[0]!.key}>
            {envs.map((e) => (
              <option key={e.id} value={e.key}>{e.name}</option>
            ))}
          </select>
        </label>
      )}
      <ErrorText error={error} />
      <button type="submit" disabled={busy}>Create environment</button>
    </form>
  );
}
