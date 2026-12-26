import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";
import type { AuditEvent, LicenseState } from "../api/client";
import { BeforeAfter } from "../components/changes";
import { ErrorText, LoadMore, usePaged } from "../load";
import { useSession } from "../session";
import { when } from "../components/text";
import { ProjectOptions, useAllProjects } from "../components/projects";
import { Badge, Button, Input, Label, PageTitle, Select, card, cx, empty, hint, muted, page, row } from "../ui";

/**
 * The actions the server records, to suggest in the action filter. An
 * emergency override is a flag.value.updated marked emergency.
 */
const ACTIONS = [
  "api_token.created", "api_token.revoked",
  "audit_retention.removed", "audit_retention.updated", "audit_stream.removed", "audit_stream.updated",
  "change_request.applied", "change_request.approved", "change_request.cancelled", "change_request.created",
  "change_request.expired", "change_request.rejected", "change_request.stale",
  "environment.created", "environment.protection_changed", "environment.updated",
  "flag.archived", "flag.created", "flag.deleted", "flag.restored", "flag.updated", "flag.value.updated",
  "license.installed",
  "project.archived", "project.created", "project.updated",
  "role.created", "role.default_changed", "role.deleted", "role.updated",
  "scim_token.created", "scim_token.revoked",
  "sdk_key.created", "sdk_key.revoked", "sdk_key.rotated",
  "sso.oidc.removed", "sso.oidc.updated", "sso.saml.removed", "sso.saml.updated",
  "user.created", "user.deprovisioned", "user.identity_linked", "user.password_changed", "user.password_reset", "user.password_set", "user.updated",
];

/** The filters the API takes, as kept in the address. */
const FILTERS = ["project", "env", "flag", "actor", "action", "from", "to"] as const;
type Filter = (typeof FILTERS)[number];


/** An ISO time as a datetime-local input shows it, in local time. */
function toLocalInput(iso: string): string {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** The audit log: who changed what, with the API's filters. */
export function AuditPage({ license }: { license?: LicenseState }) {
  const { api, user } = useSession();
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
  const access = license?.features.find((f) => f.feature === "audit_export")?.access;
  const download = (format: string) => {
    const q = new URLSearchParams({ format });
    for (const f of FILTERS) if (filters[f]) q.set(f, filters[f]);
    return `/api/v1/audit/export?${q}`;
  };

  return (
    <div className={page}>
      <PageTitle>Audit log</PageTitle>
      <p className={muted}>Every change, by whom, newest first.</p>
      {user.role === "admin" && (
        <p className={row}>
          {access && access !== "locked" && (
            <>
              <a href={download("csv")} download>Download CSV</a>
              <a href={download("json")} download>Download JSON</a>
            </>
          )}
          <Link to="/audit/export">Export and retention</Link>
        </p>
      )}
      <AuditFilters key={params.toString()} filters={filters} onApply={(next) => setParams(next)} />
      <ErrorText error={events.error} />
      {events.items && events.items.length === 0 && <p className={empty}>{active ? "No events match these filters." : "Nothing has been recorded yet."}</p>}
      {events.items && events.items.length > 0 && (
        <ol className="divide-y divide-border overflow-hidden rounded-2xl border border-border bg-card shadow-xs" aria-label="Audit events">
          {events.items.map((e) => (
            <EventRow key={e.id} event={e} />
          ))}
        </ol>
      )}
      <LoadMore list={events} />
    </div>
  );
}

function AuditFilters({ filters, onApply }: { filters: Record<Filter, string>; onApply: (p: URLSearchParams) => void }) {
  const projects = useAllProjects();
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
    <form className={cx(card, "items-end sm:grid-cols-2 lg:grid-cols-4")} role="search" aria-label="Filter audit events" onSubmit={onSubmit}>
      <Label>
        Project
        <Select name="project" value={project} onChange={(e) => setProject(e.target.value)}>
          <option value="">Any</option>
          <ProjectOptions projects={projects.data?.items} />
        </Select>
      </Label>
      <Label>
        Environment key
        <Input name="env" defaultValue={filters.env} placeholder="e.g. prod" autoComplete="off" />
      </Label>
      <Label>
        Flag key
        {/* Flag keys are per project: the API needs one for this filter. */}
        <Input name="flag" defaultValue={filters.flag} disabled={!project} placeholder={project ? "e.g. new-checkout" : "Choose a project first"} autoComplete="off" />
      </Label>
      <Label>
        Actor
        <Input name="actor" defaultValue={filters.actor} placeholder="an email" autoComplete="off" />
      </Label>
      <Label>
        Action
        <Input name="action" defaultValue={filters.action} list="audit-actions" placeholder="e.g. flag.value.updated" autoComplete="off" />
        <datalist id="audit-actions">
          {ACTIONS.map((a) => (
            <option key={a} value={a} />
          ))}
        </datalist>
      </Label>
      <Label>
        From
        <Input name="from" type="datetime-local" defaultValue={filters.from && toLocalInput(filters.from)} />
      </Label>
      <Label>
        To
        <Input name="to" type="datetime-local" defaultValue={filters.to && toLocalInput(filters.to)} />
      </Label>
      <div className={row}>
        <Button type="submit" variant="primary">Apply filters</Button>
        <Button onClick={() => onApply(new URLSearchParams())}>
          Clear
        </Button>
      </div>
    </form>
  );
}

/** Who acted: a person, a person through an API token, or Toggler itself. */
function Actor({ actor }: { actor: AuditEvent["actor"] }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <strong>{actor.display}</strong>
      {actor.type === "api_token" && <Badge>API token</Badge>}
      {actor.type === "system" && <Badge>automatic</Badge>}
    </span>
  );
}

/** Where an event happened: project, environment, and what it changed. */
function Where({ e }: { e: AuditEvent }) {
  return (
    <span className={muted}>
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
    <li data-emergency={e.emergency} className={cx("grid gap-2 px-5 py-3.5", e.emergency && "bg-destructive/5 shadow-[inset_4px_0_0_var(--destructive)]")}>
      <div className={row}>
        <time dateTime={e.created_at} className={hint}>{when(e.created_at)}</time>
        <Actor actor={e.actor} />
        <code>{e.action}</code>
        <Where e={e} />
        {e.emergency && <Badge tone="danger">Emergency</Badge>}
      </div>
      {e.emergency && (
        <p>
          <strong>Reason:</strong> {e.reason}
        </p>
      )}
      {hasDiff && (
        <details>
          <summary>Before and after</summary>
          <div className="mt-3"><BeforeAfter before={e.before} after={e.after} label={`Before and after ${e.action}`} /></div>
        </details>
      )}
    </li>
  );
}
