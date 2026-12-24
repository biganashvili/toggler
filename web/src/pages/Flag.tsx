import { useState } from "react";
import { useNavigate, useParams } from "react-router";
import { problemMessage, type AuditEvent, type Environment, type Flag, type FlagValue } from "../api/client";
import { approvals } from "../components/text";
import { DEFAULT_STALE_DAYS, isStale, LastEvaluated, StaleBadge, UsageChart } from "../components/usage";
import { parseValue, showValue, toText, ValueEditor } from "../components/values";
import { ErrorText, useLoad, usePaged, useSubmit } from "../load";
import { useSession } from "../session";
import { ordered, useProject } from "./Project";


/** One flag: its value in each environment, its lifecycle and history. */
export function FlagPage() {
  const { api } = useSession();
  const { project } = useProject();
  const { flag: key = "" } = useParams();
  // Bumped by every change made here, so the history shows it.
  const [changes, setChanges] = useState(0);
  const changed = () => setChanges((n) => n + 1);
  const flag = useLoad(
    () => api.GET("/api/v1/projects/{project}/flags/{flag}", { params: { path: { project: project.key, flag: key } } }),
    [api, project.key, key],
  );

  if (flag.error) return <ErrorText error={flag.error} />;
  if (!flag.data) return <p aria-busy="true">Loading…</p>;
  const f = flag.data;
  return (
    <article className="flag">
      <header>
        <h2>{f.key}</h2>
        {f.name !== f.key && <p>{f.name}</p>}
        {f.description && <p className="muted">{f.description}</p>}
        <p className="muted">
          Type: {f.type}
          {isStale(f, DEFAULT_STALE_DAYS) && <StaleBadge days={DEFAULT_STALE_DAYS} />}
        </p>
        <Lifecycle
          flag={f}
          onChanged={(next) => {
            flag.setData(() => next);
            changed();
          }}
          onRequested={changed}
        />
      </header>
      <div className="values">
        {ordered(project).map((e) => (
          <ValueCard key={e.id} flag={f} env={e} onChanged={changed} />
        ))}
      </div>
      <UsageSection flag={f} />
      <History flag={f} changes={changes} />
    </article>
  );
}

/** Archive or restore (which may need approval), and delete once archived. */
function Lifecycle({ flag, onChanged, onRequested }: { flag: Flag; onChanged: (f: Flag) => void; onRequested: () => void }) {
  const { api } = useSession();
  const { project } = useProject();
  const navigate = useNavigate();
  const [requested, setRequested] = useState<string>();
  const [confirming, setConfirming] = useState(false);
  const { error, busy, submit } = useSubmit();
  const path = { project: project.key, flag: flag.key };
  const archived = flag.archived_at !== null;

  const change = (action: "archive" | "restore") =>
    submit(async () => {
      setRequested(undefined);
      const r =
        action === "archive"
          ? await api.POST("/api/v1/projects/{project}/flags/{flag}/archive", { params: { path } })
          : await api.POST("/api/v1/projects/{project}/flags/{flag}/restore", { params: { path } });
      if (r.response.status === 202) {
        setRequested(`${action === "archive" ? "Archive" : "Restore"} request created. It applies once approved, because the project has a protected environment.`);
        onRequested();
        return;
      }
      if (!r.data) return problemMessage(r.error);
      onChanged(r.data as Flag);
    });

  const remove = () =>
    submit(async () => {
      const r = await api.DELETE("/api/v1/projects/{project}/flags/{flag}", { params: { path } });
      if (!r.response.ok) return problemMessage(r.error);
      navigate(`/projects/${project.key}`);
    });

  return (
    <div className="lifecycle">
      {archived && <span className="badge">Archived</span>}
      {!archived && (
        <button type="button" onClick={() => void change("archive")} disabled={busy}>
          Archive
        </button>
      )}
      {archived && (
        <button type="button" onClick={() => void change("restore")} disabled={busy}>
          Restore
        </button>
      )}
      {archived && !confirming && (
        <button type="button" className="danger" onClick={() => setConfirming(true)} disabled={busy}>
          Delete
        </button>
      )}
      {archived && confirming && (
        <span role="group" aria-label="Confirm delete">
          Delete {flag.key} for good? Code still asking for it gets its default.
          <button type="button" className="danger" onClick={() => void remove()} disabled={busy}>
            Yes, delete
          </button>
          <button type="button" onClick={() => setConfirming(false)}>Cancel</button>
        </span>
      )}
      {requested && <p role="status">{requested}</p>}
      <ErrorText error={error} />
    </div>
  );
}

type Notice = { kind: "status" | "alert"; text: string } | undefined;

/** The value in one environment: edit, then save or request the change. */
function ValueCard({ flag, env, onChanged }: { flag: Flag; env: Environment; onChanged: () => void }) {
  const { api } = useSession();
  const { project } = useProject();
  const [base, setBase] = useState({ value: flag.values[env.key], revision: flag.revisions[env.key] ?? 0 });
  const [draft, setDraft] = useState(toText(flag.type, base.value));
  const [comment, setComment] = useState("");
  const [notice, setNotice] = useState<Notice>();
  const { busy, submit } = useSubmit();
  const archived = flag.archived_at !== null;
  const parsed = parseValue(flag.type, draft);
  const dirty = draft !== toText(flag.type, base.value);

  const save = () =>
    submit(async () => {
      if (!parsed.ok) return;
      setNotice(undefined);
      const r = await api.PUT("/api/v1/projects/{project}/flags/{flag}/values/{env}", {
        params: { path: { project: project.key, flag: flag.key, env: env.key } },
        body: { value: parsed.value, expected_revision: base.revision, ...(env.protected && comment && { comment }) },
      });
      if (r.response.status === 202) {
        setNotice({ kind: "status", text: `Change request created. It applies once it has ${approvals(env.required_approvals)}.` });
        setDraft(toText(flag.type, base.value));
        setComment("");
        onChanged();
        return;
      }
      if (r.data) {
        const v = r.data as FlagValue;
        setBase({ value: v.value, revision: v.revision });
        setDraft(toText(flag.type, v.value));
        setNotice({ kind: "status", text: "Saved." });
        onChanged();
        return;
      }
      const current = (r.error as { current?: FlagValue } | undefined)?.current;
      if (r.response.status === 409 && current) {
        // Keep the draft: saving again replaces the current value knowingly.
        setBase({ value: current.value, revision: current.revision });
        setNotice({
          kind: "alert",
          text: `Someone changed this value since you loaded it. It is now ${showValue(flag.type, current.value)}. Save again to replace it with yours.`,
        });
        return;
      }
      setNotice({ kind: "alert", text: problemMessage(r.error) });
    });

  return (
    <section aria-label={env.name} className="card">
      <h3>{env.name}</h3>
      {env.protected && (
        <p className="muted">
          Protected: changes need {approvals(env.required_approvals)}.
        </p>
      )}
      <ValueEditor type={flag.type} label="Value" text={draft} onText={setDraft} disabled={archived || busy} />
      {env.protected && (
        <label>
          Comment for reviewers
          <input value={comment} onChange={(e) => setComment(e.target.value)} disabled={archived || busy} />
        </label>
      )}
      <button type="button" onClick={() => void save()} disabled={archived || busy || !dirty || !parsed.ok}>
        {env.protected ? "Request change" : "Save"}
      </button>
      {notice?.kind === "status" && <p role="status">{notice.text}</p>}
      {notice?.kind === "alert" && <ErrorText error={notice.text} />}
    </section>
  );
}

/** When providers last evaluated the flag, and how often each day. */
function UsageSection({ flag }: { flag: Flag }) {
  const { api } = useSession();
  const { project } = useProject();
  const usage = useLoad(
    () => api.GET("/api/v1/projects/{project}/flags/{flag}/usage", { params: { path: { project: project.key, flag: flag.key }, query: { days: 30 } } }),
    [api, project.key, flag.key],
  );
  const envName = (key: string) => project.environments.find((e) => e.key === key)?.name ?? key;

  return (
    <section className="usage" aria-label="Usage">
      <h3>Usage</h3>
      <LastEvaluated at={flag.last_evaluated_at} />
      <ErrorText error={usage.error} />
      {usage.data && <UsageChart usage={usage.data} envName={envName} />}
    </section>
  );
}

/** The flag's changes from the audit log, newest first. */
function History({ flag, changes }: { flag: Flag; changes: number }) {
  const { api } = useSession();
  const { project } = useProject();
  const list = usePaged(
    (cursor) => api.GET("/api/v1/audit", { params: { query: { project: project.key, flag: flag.key, cursor, limit: 20 } } }),
    [api, project.key, flag.key, changes],
  );
  const envName = (key: string | null) => project.environments.find((e) => e.key === key)?.name ?? key ?? "";

  return (
    <section className="history">
      <h3>History</h3>
      <ErrorText error={list.error} />
      {list.items && list.items.length === 0 && <p className="muted">No changes recorded yet.</p>}
      {list.items && list.items.length > 0 && (
        <ol aria-label="History" className="plain">
          {list.items.map((e) => (
            <li key={e.id}>
              <time dateTime={e.created_at}>{new Date(e.created_at).toLocaleString()}</time>{" "}
              <strong>{e.actor.display}</strong> {describe(e, envName)}
              {e.target.id !== flag.id && <span className="muted"> (an earlier flag with this key)</span>}
              {e.emergency && <span className="badge danger">emergency: {e.reason}</span>}
            </li>
          ))}
        </ol>
      )}
      {list.loadMore && (
        <button type="button" onClick={list.loadMore} disabled={list.loadingMore}>
          Load more
        </button>
      )}
    </section>
  );
}

/**
 * What an event did, in words. Values show by their own JSON type: the
 * history can include an earlier flag with this key and another type.
 */
function describe(e: AuditEvent, envName: (key: string | null) => string): string {
  switch (e.action) {
    case "flag.created":
      return "created the flag";
    case "flag.value.updated":
      return `changed ${envName(e.environment)} from ${showValue(undefined, e.before)} to ${showValue(undefined, e.after)}`;
    case "flag.updated":
      return "edited the name or description";
    case "flag.archived":
      return "archived the flag";
    case "flag.restored":
      return "restored the flag";
    case "flag.deleted":
      return "deleted the flag";
    default:
      return e.action;
  }
}
