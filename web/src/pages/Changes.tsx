import { useState } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { problemMessage } from "../api/client";
import { approvalCount, changeSummary, Diff, STATUS_HELP, StatusBadge, STATUSES, statusLabel, type ChangeRequest, type ChangeRequestStatus } from "../components/changes";
import { can, canSomewhere } from "../access";
import { ErrorText, LoadMore, useLoad, usePaged, useSubmit } from "../load";
import { useSession } from "../session";
import { when } from "../components/text";
import { ProjectOptions, useAllProjects } from "../components/projects";


/** The change requests inbox: pending ones by default, filterable. */
export function ChangesPage() {
  const { api } = useSession();
  const [params, setParams] = useSearchParams();
  // "all" lists every status; no parameter means pending, the inbox.
  const status = params.get("status") ?? "pending";
  const project = params.get("project") ?? "";
  const env = params.get("env") ?? "";
  const projects = useAllProjects();
  const requests = usePaged(
    (cursor) =>
      api.GET("/api/v1/change-requests", {
        params: {
          query: {
            cursor,
            ...(status !== "all" && { status: status as ChangeRequestStatus }),
            ...(project && { project }),
            ...(project && env && { env }),
          },
        },
      }),
    [api, status, project, env],
  );

  const set = (key: string, value: string) =>
    setParams(
      (p) => {
        const next = new URLSearchParams(p);
        if (value) next.set(key, value);
        else next.delete(key);
        if (key === "project") next.delete("env");
        return next;
      },
      { replace: true },
    );

  return (
    <div className="page">
      <h1>Change requests</h1>
      <div className="toolbar" role="search" aria-label="Filter change requests">
        <label>
          Status{" "}
          <select value={status} onChange={(e) => set("status", e.target.value === "pending" ? "" : e.target.value)}>
            {STATUSES.map((s) => (
              <option key={s} value={s}>
                {statusLabel(s)}
              </option>
            ))}
            <option value="all">All</option>
          </select>
        </label>
        <label>
          Project{" "}
          <select value={project} onChange={(e) => set("project", e.target.value)}>
            <option value="">All projects</option>
            <ProjectOptions projects={projects.data?.items} />
          </select>
        </label>
        {project && <EnvironmentFilter project={project} value={env} onChange={(v) => set("env", v)} />}
      </div>
      <ErrorText error={requests.error ?? projects.error} />
      {requests.items && requests.items.length === 0 && (
        <p>{status === "pending" ? "Nothing is waiting for review." : "No change requests match."}</p>
      )}
      {requests.items && requests.items.length > 0 && (
        <table aria-label="Change requests" className="changes">
          <thead>
            <tr>
              <th>Change</th>
              <th>Flag</th>
              <th>Environment</th>
              <th>Requested by</th>
              <th>Approvals</th>
              <th>Status</th>
            </tr>
          </thead>
          <tbody>
            {requests.items.map((cr) => (
              <tr key={cr.id} className={cr.status === "stale" ? "stale" : undefined}>
                <td>
                  <Link to={`/changes/${cr.id}`}>{changeSummary(cr)}</Link>
                  {cr.comment && <span className="muted">{cr.comment}</span>}
                </td>
                <td>
                  <Link to={`/projects/${cr.project}/flags/${cr.flag}`}>{cr.flag}</Link>
                  <span className="muted">{cr.project}</span>
                </td>
                <td>{cr.environment ?? "All"}</td>
                <td>
                  {cr.requested_by.email}
                  <span className="muted">{when(cr.created_at)}</span>
                </td>
                <td>{approvalCount(cr)}</td>
                <td>
                  <StatusBadge status={cr.status} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <LoadMore list={requests} />
    </div>
  );
}

/** The environments of the chosen project, to filter by. */
function EnvironmentFilter({ project, value, onChange }: { project: string; value: string; onChange: (env: string) => void }) {
  const { api } = useSession();
  const detail = useLoad(() => api.GET("/api/v1/projects/{project}", { params: { path: { project } } }), [api, project]);
  if (!detail.data) return null;
  return (
    <label>
      Environment{" "}
      <select value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">All environments</option>
        {detail.data.environments.map((e) => (
          <option key={e.id} value={e.key}>
            {e.name}
          </option>
        ))}
      </select>
    </label>
  );
}

/** One change request: the diff, its reviews, and what you may do with it. */
export function ChangePage() {
  const { api } = useSession();
  const { id = "" } = useParams();
  const cr = useLoad(() => api.GET("/api/v1/change-requests/{id}", { params: { path: { id } } }), [api, id]);

  return (
    <div className="page change">
      <p>
        <Link to="/changes">← Change requests</Link>
      </p>
      <ErrorText error={cr.error} />
      {cr.data && <ChangeDetail cr={cr.data} onChanged={(next) => cr.setData(() => next)} onReload={cr.reload} />}
    </div>
  );
}

function ChangeDetail({ cr, onChanged, onReload }: { cr: ChangeRequest; onChanged: (cr: ChangeRequest) => void; onReload: () => Promise<void> }) {
  // Why an action failed because the request moved on; outlives the actions,
  // which go once it is no longer pending.
  const [conflict, setConflict] = useState<string>();
  return (
    <>
      <div className="row title">
        <h1>
          {cr.kind === "archive" ? changeSummary(cr) : "Change"} <Link to={`/projects/${cr.project}/flags/${cr.flag}`}>{cr.flag}</Link>
          {cr.environment && <> in {cr.environment}</>}
        </h1>
        <StatusBadge status={cr.status} />
      </div>
      <p role="status" className={cr.status === "stale" ? "notice stale" : "muted"}>
        {STATUS_HELP[cr.status]}
      </p>
      <ErrorText error={conflict} />
      <Diff cr={cr} />
      <dl className="facts">
        <dt>Requested by</dt>
        <dd>
          {cr.requested_by.email}, {when(cr.created_at)}
        </dd>
        {cr.comment && (
          <>
            <dt>Comment</dt>
            <dd>{cr.comment}</dd>
          </>
        )}
        <dt>Approvals</dt>
        <dd>{approvalCount(cr)}</dd>
        {cr.status === "pending" && (
          <>
            <dt>Expires</dt>
            <dd>{when(cr.expires_at)}</dd>
          </>
        )}
        {cr.applied_at && (
          <>
            <dt>Applied</dt>
            <dd>
              {when(cr.applied_at)}
              {cr.applied_by && <> by {cr.applied_by.email}</>}
            </dd>
          </>
        )}
      </dl>
      <section aria-label="Reviews">
        <h2>Reviews</h2>
        {cr.reviews.length === 0 ? (
          <p className="muted">No reviews yet.</p>
        ) : (
          <ol className="plain reviews">
            {cr.reviews.map((r) => (
              <li key={r.by.id}>
                <strong>{r.by.email}</strong> {r.decision === "approve" ? "approved" : "rejected"}{" "}
                <time className="muted">{when(r.created_at)}</time>
                {r.comment && <p>{r.comment}</p>}
              </li>
            ))}
          </ol>
        )}
      </section>
      <Actions
        cr={cr}
        onChanged={onChanged}
        onConflict={async (message) => {
          await onReload();
          setConflict(message);
        }}
      />
    </>
  );
}

/**
 * Whether the user's role lets them review cr. For archiving, which covers a
 * whole project, the server decides unless they can't review there at all.
 */
function useMayReview(cr: ChangeRequest) {
  const { user } = useSession();
  return cr.environment ? can(user, "review", cr.project, cr.environment) : canSomewhere(user, "review", cr.project);
}

/**
 * Approve or reject (anyone but the requester, once each) or cancel (the
 * requester), while the request is pending.
 */
function Actions({ cr, onChanged, onConflict }: { cr: ChangeRequest; onChanged: (cr: ChangeRequest) => void; onConflict: (message: string) => Promise<void> }) {
  const { api, user } = useSession();
  const { error, busy, submit } = useSubmit();
  const mayReview = useMayReview(cr);
  const [comment, setComment] = useState("");
  const path = { id: cr.id };
  const mine = cr.requested_by.id === user.id;
  const reviewed = cr.reviews.find((r) => r.by.id === user.id);
  const expired = new Date(cr.expires_at) <= new Date();

  if (cr.status !== "pending") return null;
  if (expired) return <p className="muted">This request has expired and can no longer be reviewed.</p>;

  const act = (action: "approve" | "reject" | "cancel") =>
    submit(async () => {
      const r =
        action === "cancel"
          ? await api.POST("/api/v1/change-requests/{id}/cancel", { params: { path } })
          : action === "approve"
            ? await api.POST("/api/v1/change-requests/{id}/approve", { params: { path }, body: { comment } })
            : await api.POST("/api/v1/change-requests/{id}/reject", { params: { path }, body: { comment } });
      if (r.data) {
        setComment("");
        onChanged(r.data);
        return;
      }
      // The request may have moved on meanwhile (applied, out of date,
      // expired): show where it is now, with why the action failed.
      if (r.response.status === 409) return onConflict(problemMessage(r.error));
      return problemMessage(r.error);
    });

  if (mine) {
    return (
      <section aria-label="Your request" className="actions">
        <p className="muted">You requested this, so others review it.</p>
        <button type="button" onClick={() => void act("cancel")} disabled={busy}>
          Cancel request
        </button>
        <ErrorText error={error} />
      </section>
    );
  }
  if (reviewed) {
    return <p className="muted">You {reviewed.decision === "approve" ? "approved" : "rejected"} this.</p>;
  }
  if (!mayReview) return <p className="muted">Your role doesn't let you review this.</p>;
  return (
    <section aria-label="Review" className="actions">
      <label>
        Comment (optional)
        <textarea value={comment} onChange={(e) => setComment(e.target.value)} rows={2} disabled={busy} />
      </label>
      <div className="row">
        <button type="button" onClick={() => void act("approve")} disabled={busy}>
          Approve
        </button>
        <button type="button" className="danger" onClick={() => void act("reject")} disabled={busy}>
          Reject
        </button>
      </div>
      <p className="hint muted">One rejection ends the request. The approval that reaches {cr.required_approvals} applies it at once.</p>
      <ErrorText error={error} />
    </section>
  );
}
