import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";
import type { AuditEvent } from "../api/client";
import { BeforeAfter } from "../components/changes";
import { ErrorText, useLoad, usePaged } from "../load";
import { useSession } from "../session";

/**
 * The actions the server records, to suggest in the action filter. An
 * emergency override is a flag.value.updated marked emergency.
 */
export const ACTIONS = [
  "api_token.created", "api_token.revoked",
  "change_request.applied", "change_request.approved", "change_request.cancelled", "change_request.created",
  "change_request.expired", "change_request.rejected", "change_request.stale",
  "environment.created", "environment.protection_changed", "environment.updated",
  "flag.archived", "flag.created", "flag.deleted", "flag.restored", "flag.updated", "flag.value.updated",
  "license.installed",
  "project.archived", "project.created", "project.updated",
  "sdk_key.created", "sdk_key.revoked", "sdk_key.rotated",
  "user.created", "user.password_reset", "user.password_set", "user.updated",
];

/** The filters the API takes, as kept in the address. */
const FILTERS = ["project", "env", "flag", "actor", "action", "from", "to"] as const;
type Filter = (typeof FILTERS)[number];

const when = (t: string) => new Date(t).toLocaleString();

/** An ISO time as a datetime-local input shows it, in local time. */
function toLocalInput(iso: string): string {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** The audit log: who changed what, with the API's filters. */
export function AuditPage() {
  const { api } = useSession();
  const [params, setParams] = useSearchParams();
  const filters = Object.fromEntries(FILTERS.map((f) => [f, params.get(f) ?? ""])) as Record<Filter, string>;
  const events = usePaged(
    (cursor) =>
      api.GET("/api/v1/audit", {
        params: {
          query: {
            cursor,
            ...Object.fromEntries(Object.entries(filters).filter(([, v]) => v !== "")),
          },
        },
      }),
    [api, params.toString()],
  );
  const active = FILTERS.some((f) => filters[f] !== "");

  return (
    <div className="page">
      <h1>Audit log</h1>
      <p className="muted">Every change, by whom, newest first. It is kept with no time limit.</p>
      <AuditFilters key={params.toString()} filters={filters} onApply={(next) => setParams(next)} />
      <ErrorText error={events.error} />
      {events.items && events.items.length === 0 && <p>{active ? "No events match these filters." : "Nothing has been recorded yet."}</p>}
      {events.items && events.items.length > 0 && (
        <ol className="plain audit" aria-label="Audit events">
          {events.items.map((e) => (
            <EventRow key={e.id} event={e} />
          ))}
        </ol>
      )}
      {events.loadMore && (
        <button type="button" onClick={() => void events.loadMore?.()} disabled={events.loadingMore}>
          Load more
        </button>
      )}
    </div>
  );
}

function AuditFilters({ filters, onApply }: { filters: Record<Filter, string>; onApply: (p: URLSearchParams) => void }) {
  const { api } = useSession();
  const projects = useLoad(() => api.GET("/api/v1/projects", { params: { query: { limit: 500 } } }), [api]);
  const [project, setProject] = useState(filters.project);

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const next = new URLSearchParams();
    for (const name of FILTERS) {
      let v = String(f.get(name) ?? "").trim();
      // Times are entered in local time and sent as instants.
      if ((name === "from" || name === "to") && v) v = new Date(v).toISOString();
      if (v) next.set(name, v);
    }
    onApply(next);
  };

  return (
    <form className="filters" role="search" aria-label="Filter audit events" onSubmit={onSubmit}>
      <label>
        Project
        <select name="project" value={project} onChange={(e) => setProject(e.target.value)}>
          <option value="">Any</option>
          {projects.data?.items.map((p) => (
            <option key={p.id} value={p.key}>
              {p.name}
            </option>
          ))}
        </select>
      </label>
      <label>
        Environment key
        <input name="env" defaultValue={filters.env} placeholder="e.g. prod" autoComplete="off" />
      </label>
      <label>
        Flag key
        {/* Flag keys are per project: the API needs one for this filter. */}
        <input name="flag" defaultValue={filters.flag} disabled={!project} placeholder={project ? "e.g. new-checkout" : "Choose a project first"} autoComplete="off" />
      </label>
      <label>
        Actor
        <input name="actor" defaultValue={filters.actor} placeholder="an email" autoComplete="off" />
      </label>
      <label>
        Action
        <input name="action" defaultValue={filters.action} list="audit-actions" placeholder="e.g. flag.value.updated" autoComplete="off" />
        <datalist id="audit-actions">
          {ACTIONS.map((a) => (
            <option key={a} value={a} />
          ))}
        </datalist>
      </label>
      <label>
        From
        <input name="from" type="datetime-local" defaultValue={filters.from && toLocalInput(filters.from)} />
      </label>
      <label>
        To
        <input name="to" type="datetime-local" defaultValue={filters.to && toLocalInput(filters.to)} />
      </label>
      <div className="row">
        <button type="submit">Apply filters</button>
        <button type="button" onClick={() => onApply(new URLSearchParams())}>
          Clear
        </button>
      </div>
    </form>
  );
}

/** Who acted: a person, a person through an API token, or Toggler itself. */
function Actor({ actor }: { actor: AuditEvent["actor"] }) {
  return (
    <span className="actor">
      <strong>{actor.display}</strong>
      {actor.type === "api_token" && <span className="badge">API token</span>}
      {actor.type === "system" && <span className="badge">automatic</span>}
    </span>
  );
}

/** Where an event happened: project, environment, and what it changed. */
function Where({ e }: { e: AuditEvent }) {
  return (
    <span className="where muted">
      {e.project && <Link to={`/projects/${e.project}`}>{e.project}</Link>}
      {e.environment && <> / {e.environment}</>}
      {e.target.type === "change_request" && (
        <>
          {" "}
          · <Link to={`/changes/${e.target.id}`}>change request</Link>
        </>
      )}
    </span>
  );
}

function EventRow({ event: e }: { event: AuditEvent }) {
  const hasDiff = e.before !== null || e.after !== null;
  return (
    <li className={e.emergency ? "event emergency-event" : "event"}>
      <div className="row">
        <time dateTime={e.created_at}>{when(e.created_at)}</time>
        <Actor actor={e.actor} />
        <code>{e.action}</code>
        <Where e={e} />
        {e.emergency && <span className="badge danger">Emergency</span>}
      </div>
      {e.emergency && (
        <p className="reason">
          <strong>Reason:</strong> {e.reason}
        </p>
      )}
      {hasDiff && (
        <details>
          <summary>Before and after</summary>
          <BeforeAfter before={e.before} after={e.after} label={`Before and after ${e.action}`} />
        </details>
      )}
    </li>
  );
}
