import { useState } from "react";
import { useNavigate, useParams } from "react-router";
import { problemMessage, type Flag } from "../api/client";
import { isChangeRequest } from "../components/changes";
import { ConfirmInline } from "../components/confirm";
import { DEFAULT_STALE_DAYS, isStale, LastEvaluated, StaleBadge, UsageChart } from "../components/usage";
import { can } from "../access";
import { ErrorText, useLoad, useSubmit } from "../load";
import { useSession } from "../session";
import { History } from "./flag/History";
import { Pending, RequestNotice } from "./flag/notices";
import { ValueCard } from "./flag/ValueCard";
import { envName, ordered, useProject } from "./Project";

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
  // The project's pending requests, for the ones about this flag.
  const pending = useLoad(
    () => api.GET("/api/v1/change-requests", { params: { query: { project: project.key, status: "pending", limit: 500 } } }),
    [api, project.key, changes],
  );
  const pendingFor = (env: string | null) => (pending.data?.items ?? []).filter((cr) => cr.flag === key && cr.environment === env);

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
        <Pending requests={pendingFor(null)} />
      </header>
      <div className="values">
        {ordered(project).map((e) => (
          <ValueCard key={e.id} flag={f} env={e} onChanged={changed} pending={pendingFor(e.key)} />
        ))}
      </div>
      <UsageSection flag={f} />
      <History flag={f} changes={changes} />
    </article>
  );
}

/** Archive or restore (which may need approval), and delete once archived. */
function Lifecycle({ flag, onChanged, onRequested }: { flag: Flag; onChanged: (f: Flag) => void; onRequested: () => void }) {
  const { api, user } = useSession();
  const { project } = useProject();
  const navigate = useNavigate();
  const [requested, setRequested] = useState<{ text: string; id: string }>();
  const [confirming, setConfirming] = useState(false);
  const { error, busy, submit } = useSubmit();
  const path = { project: project.key, flag: flag.key };
  const archived = flag.archived_at !== null;
  const mayManage = can(user, "manage", project.key);
  // Archiving and restoring change what every environment serves.
  const mayArchive = mayManage && project.environments.every((e) => can(user, "edit", project.key, e.key));

  const change = (action: "archive" | "restore") =>
    submit(async () => {
      setRequested(undefined);
      const r =
        action === "archive"
          ? await api.POST("/api/v1/projects/{project}/flags/{flag}/archive", { params: { path } })
          : await api.POST("/api/v1/projects/{project}/flags/{flag}/restore", { params: { path } });
      if (isChangeRequest(r.data)) {
        setRequested({
          text: `${action === "archive" ? "Archive" : "Restore"} request created. It applies once approved, because the project has a protected environment.`,
          id: r.data.id,
        });
        onRequested();
        return;
      }
      if (!r.data) return problemMessage(r.error);
      onChanged(r.data);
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
      {!archived && mayArchive && (
        <button type="button" onClick={() => void change("archive")} disabled={busy}>
          Archive
        </button>
      )}
      {archived && mayArchive && (
        <button type="button" onClick={() => void change("restore")} disabled={busy}>
          Restore
        </button>
      )}
      {archived && mayManage && !confirming && (
        <button type="button" className="danger" onClick={() => setConfirming(true)} disabled={busy}>
          Delete
        </button>
      )}
      {archived && confirming && (
        <ConfirmInline label="Confirm delete" confirm="Yes, delete" busy={busy} onConfirm={remove} onCancel={() => setConfirming(false)}>
          Delete {flag.key} for good? Code still asking for it gets its default.
        </ConfirmInline>
      )}
      {requested && <RequestNotice text={requested.text} request={requested.id} />}
      <ErrorText error={error} />
    </div>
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

  return (
    <section className="usage" aria-label="Usage">
      <h3>Usage</h3>
      <LastEvaluated at={flag.last_evaluated_at} />
      <ErrorText error={usage.error} />
      {usage.data && <UsageChart usage={usage.data} envName={(key) => envName(project, key)} />}
    </section>
  );
}
