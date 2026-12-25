import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import type { Permission } from "../access";
import { problemMessage, type LicenseState } from "../api/client";
import type { components } from "../api/schema";
import { ConfirmInline } from "../components/confirm";
import { ProjectOptions, useAllProjects } from "../components/projects";
import { ErrorText, useLoad, useSubmit } from "../load";
import { useSession } from "../session";
import { Button, CardTitle, Checkbox, Input, Label, PageTitle, Select, card, empty, hint, main, muted, narrowPage, notice, row } from "../ui";

type Role = components["schemas"]["CustomRoleDetail"];
type Grant = components["schemas"]["Grant"];

const PERMISSIONS: { value: Permission; label: string }[] = [
  { value: "manage", label: "Manage project" },
  { value: "edit", label: "Change values" },
  { value: "review", label: "Review changes" },
];

/** Admin only: custom roles, which limit what members can change (a paid feature). */
export function RolesPage({ license }: { license?: LicenseState }) {
  const { user } = useSession();
  const access = license?.features.find((f) => f.feature === "roles")?.access;
  return (
    <div className={narrowPage}>
      <PageTitle>Custom roles</PageTitle>
      {user.role !== "admin" ? (
        <p>Only admins can manage roles.</p>
      ) : access === "locked" ? (
        <p>
          Custom roles are a paid feature. <Link to="/license">Install a license</Link> that covers them to limit what members can change, by
          project and environment. Users who already have one keep their limits; make them a member under <Link to="/users">Users</Link> to lift
          them.
        </p>
      ) : (
        access && <Roles readOnly={access === "read_only"} />
      )}
    </div>
  );
}

function Roles({ readOnly }: { readOnly: boolean }) {
  const { api } = useSession();
  const roles = useLoad(() => api.GET("/api/v1/roles"), [api]);
  const [editing, setEditing] = useState<string>(); // a role's id, or "new"
  const saved = async () => {
    setEditing(undefined);
    await roles.reload();
  };

  return (
    <>
      <p className={muted}>
        A member with a custom role can see everything, but change only what the role allows. Give roles to people under{" "}
        <Link to="/users">Users</Link>.
      </p>
      {readOnly && <p role="status" className={notice("warning")}>The license has expired: roles stay in force, but can't be changed or given to anyone.</p>}
      <ErrorText error={roles.error} />
      {roles.data?.items.length === 0 && <p className={empty}>No custom roles yet.</p>}
      {roles.data && roles.data.items.length > 0 && (
        <ul className={main} aria-label="Custom roles">
          {roles.data.items.map((r) => (
            <li key={r.id} className={card}>
              {editing === r.id ? (
                <RoleForm role={r} onSaved={saved} onCancel={() => setEditing(undefined)} />
              ) : (
                <RoleSummary role={r} readOnly={readOnly} onEdit={() => setEditing(r.id)} onDeleted={roles.reload} />
              )}
            </li>
          ))}
        </ul>
      )}
      {roles.data && (roles.data.items.length > 0 || roles.data.default_role_id) && (
        <DefaultRole roles={roles.data.items} current={roles.data.default_role_id} readOnly={readOnly} onChanged={roles.reload} />
      )}
      {!readOnly &&
        roles.data &&
        (editing === "new" ? (
          <div className={card}>
            <RoleForm onSaved={saved} onCancel={() => setEditing(undefined)} />
          </div>
        ) : (
          <Button variant="primary" onClick={() => setEditing("new")}>New role</Button>
        ))}
    </>
  );
}

/** The role of users who arrive by themselves, through the identity provider. */
function DefaultRole({ roles, current, readOnly, onChanged }: { roles: Role[]; current: string | null; readOnly: boolean; onChanged: () => Promise<void> }) {
  const { api } = useSession();
  const { error, busy, submit } = useSubmit();
  const set = (id: string) =>
    submit(async () => {
      const r = await api.PUT("/api/v1/roles/default", { body: { role_id: id || null } });
      if (!r.data) return problemMessage(r.error);
      await onChanged();
    });
  return (
    <section className={card} aria-label="New users">
      <Label>
        Role for new users
        <Select value={current ?? ""} onChange={(e) => void set(e.target.value)} disabled={readOnly || busy}>
          <option value="">Member, without limits</option>
          {roles.map((r) => (
            <option key={r.id} value={r.id}>
              {r.name}
            </option>
          ))}
        </Select>
      </Label>
      <p className={hint}>
        For people who arrive through single sign-on or provisioning from now on. Users who are already here keep their role, and you choose one for
        users you add yourself.
      </p>
      <ErrorText error={error} />
    </section>
  );
}

/** A grant in words, such as "Change values in dev of shop". */
function describe(g: Grant) {
  const what = PERMISSIONS.filter((p) => g.permissions.includes(p.value)).map((p) => p.label).join(", ");
  return `${what}: ${g.environment ?? "every environment"} of ${g.project ?? "every project"}`;
}

function RoleSummary({ role, readOnly, onEdit, onDeleted }: { role: Role; readOnly: boolean; onEdit: () => void; onDeleted: () => Promise<void> }) {
  const { api } = useSession();
  const { error, busy, submit } = useSubmit();
  const [confirming, setConfirming] = useState(false);
  const remove = () =>
    submit(async () => {
      const r = await api.DELETE("/api/v1/roles/{id}", { params: { path: { id: role.id } } });
      if (!r.response.ok) return problemMessage(r.error);
      await onDeleted();
    });
  return (
    <>
      <CardTitle>{role.name}</CardTitle>
      <p className={muted}>{role.users === 1 ? "1 user" : `${role.users} users`}</p>
      {role.grants.length === 0 ? (
        <p>Can only read.</p>
      ) : (
        <ul className="list-disc pl-5">
          {role.grants.map((g, i) => (
            <li key={i}>{describe(g)}</li>
          ))}
        </ul>
      )}
      {!readOnly && !confirming && (
        <div className={row}>
          <Button onClick={onEdit} aria-label={`Edit ${role.name}`}>Edit</Button>
          <Button variant="danger" onClick={() => setConfirming(true)} aria-label={`Delete ${role.name}`}>Delete</Button>
        </div>
      )}
      {confirming && (
        <ConfirmInline label={`Confirm deleting ${role.name}`} confirm="Yes, delete" busy={busy} onConfirm={remove} onCancel={() => setConfirming(false)}>
          Delete this role? Only a role nobody has can be deleted.
        </ConfirmInline>
      )}
      <ErrorText error={error} />
    </>
  );
}

type Row = { id: number; project: string; environment: string; permissions: Permission[] };
let nextRow = 0;
const rowOf = (g?: Grant): Row => ({ id: nextRow++, project: g?.project ?? "", environment: g?.environment ?? "", permissions: g?.permissions ?? ["edit"] });

function RoleForm({ role, onSaved, onCancel }: { role?: Role; onSaved: () => Promise<void>; onCancel: () => void }) {
  const { api } = useSession();
  const projects = useAllProjects();
  const { error, busy, submit } = useSubmit();
  const [name, setName] = useState(role?.name ?? "");
  const [rows, setRows] = useState<Row[]>(() => (role ? role.grants.map(rowOf) : [rowOf()]));
  const change = (id: number, next: Partial<Row>) => setRows((rs) => rs.map((r) => (r.id === id ? { ...r, ...next } : r)));

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const body = {
      name: name.trim(),
      grants: rows.map((r) => ({ project: r.project || null, environment: r.environment.trim() || null, permissions: r.permissions })),
    };
    void submit(async () => {
      const r = role
        ? await api.PUT("/api/v1/roles/{id}", { params: { path: { id: role.id } }, body })
        : await api.POST("/api/v1/roles", { body });
      if (!r.data) return problemMessage(r.error);
      await onSaved();
    });
  };

  return (
    <form className={main} onSubmit={onSubmit} aria-label={role ? `Edit ${role.name}` : "New role"}>
      <Label>
        Role name
        <Input value={name} onChange={(e) => setName(e.target.value)} required maxLength={50} placeholder="e.g. Developer" autoComplete="off" />
      </Label>
      {rows.map((r, i) => (
        <fieldset key={r.id} className="rounded-lg border border-border px-4 pb-4">
          <legend className="px-1 text-xs font-medium text-muted-foreground">Allow {i + 1}</legend>
          <div className="flex flex-wrap items-end gap-3">
            <Label>
              Project
              <Select value={r.project} onChange={(e) => change(r.id, { project: e.target.value })}>
                <option value="">Every project</option>
                {/* Shown even if it is archived or not loaded yet. */}
                {r.project && !projects.data?.items.some((p) => p.key === r.project) && <option value={r.project}>{r.project}</option>}
                <ProjectOptions projects={projects.data?.items} />
              </Select>
            </Label>
            <Label>
              Environment key
              <Input value={r.environment} onChange={(e) => change(r.id, { environment: e.target.value })} placeholder="Every environment" autoComplete="off" />
            </Label>
            {PERMISSIONS.map((p) => (
              <Label key={p.value} inline>
                <Checkbox
                  checked={r.permissions.includes(p.value)}
                  onChange={(e) =>
                    change(r.id, { permissions: e.target.checked ? [...r.permissions, p.value] : r.permissions.filter((x) => x !== p.value) })
                  }
                />
                {p.label}
              </Label>
            ))}
            <Button onClick={() => setRows((rs) => rs.filter((x) => x.id !== r.id))} aria-label={`Remove allow ${i + 1}`}>Remove</Button>
          </div>
        </fieldset>
      ))}
      <Button onClick={() => setRows((rs) => [...rs, rowOf()])}>Allow more</Button>
      <p className={hint}>
        Whatever isn't allowed here is refused. Changing values in a protected environment makes a change request. Managing a project means its name and
        environments, and creating, describing and deleting flags; it is always for every environment. A new flag gets its first value in every
        environment. Archiving a flag also needs changing values in all of them.
      </p>
      <ErrorText error={error ?? projects.error} />
      <div className={row}>
        <Button type="submit" variant="primary" disabled={busy}>Save role</Button>
        <Button onClick={onCancel}>Cancel</Button>
      </div>
    </form>
  );
}
