import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { problemMessage, type LicenseState, type User } from "../api/client";
import type { components } from "../api/schema";
import { ShownOnce } from "../components/secret";
import { ErrorText, LoadMore, useLoad, usePaged, useSubmit } from "../load";
import { useSession } from "../session";
import { when } from "../components/text";
import { ConfirmInline } from "../components/confirm";
import { Badge, Button, CardTitle, Input, Label, PageTitle, Select, Table, card, hint, muted, page, row } from "../ui";

type PasswordLink = components["schemas"]["PasswordLink"];
type Role = User["role"];
type CustomRole = { id: string; name: string };

/** The roles, in the order they're offered, with their labels. */
const ROLES: { value: Role; label: string }[] = [
  { value: "member", label: "Member" },
  { value: "admin", label: "Admin" },
];

const isRole = (v: unknown): v is Role => ROLES.some((r) => r.value === v);
const roleLabel = (role: Role) => ROLES.find((r) => r.value === role)?.label ?? role;

function RoleOptions() {
  return (
    <>
      {ROLES.map((r) => (
        <option key={r.value} value={r.value}>
          {r.label}
        </option>
      ))}
    </>
  );
}

const byEmail = (a: User, b: User) => a.email.localeCompare(b.email);

/** Admin only: the install's users. */
export function UsersPage({ license }: { license?: LicenseState }) {
  const { user } = useSession();
  if (user.role !== "admin") {
    return (
      <div className={page}>
        <PageTitle>Users</PageTitle>
        <p>Only admins can manage users.</p>
      </div>
    );
  }
  const access = license?.features.find((f) => f.feature === "roles")?.access;
  return access === "available" ? <WithCustomRoles /> : <ManageUsers customRoles={[]} />;
}

/** The users, with the custom roles a license lets admins give them. */
function WithCustomRoles() {
  const { api } = useSession();
  const roles = useLoad(() => api.GET("/api/v1/roles"), [api]);
  return (
    <>
      <ErrorText error={roles.error} />
      <ManageUsers customRoles={roles.data?.items ?? []} />
    </>
  );
}

function ManageUsers({ customRoles }: { customRoles: CustomRole[] }) {
  const { api, user: me } = useSession();
  const users = usePaged((cursor) => api.GET("/api/v1/users", { params: { query: { cursor } } }), [api]);
  // Rows changed on this page, by id, over the loaded ones.
  const [edited, setEdited] = useState<Record<string, User>>({});
  const [link, setLink] = useState<{ email: string; link: PasswordLink }>();

  const changed = (u: User) => setEdited((e) => ({ ...e, [u.id]: u }));

  return (
    <div className={page}>
      <PageTitle>Users</PageTitle>
      <p className={muted}>
        Toggler sends no email. A new user, or one whose password you reset, gets a one-time link: send it to them, and they set their own
        password with it.
      </p>
      <AddUser
        onAdded={(u, l) => {
          users.add(u, byEmail);
          setLink({ email: u.email, link: l });
        }}
      />
      {link && <LinkPanel email={link.email} link={link.link} onDone={() => setLink(undefined)} />}
      <ErrorText error={users.error} />
      {users.items && (
        <Table aria-label="Users">
          <thead>
            <tr>
              <th>Email</th>
              <th>Role</th>
              <th>Added</th>
              <th>
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {users.items.map((u) => (
              <UserRow key={u.id} customRoles={customRoles} user={edited[u.id] ?? u} self={u.id === me.id} onChanged={changed} onLink={(l) => setLink({ email: u.email, link: l })} />
            ))}
          </tbody>
        </Table>
      )}
      <LoadMore list={users} />
    </div>
  );
}

function AddUser({ onAdded }: { onAdded: (u: User, link: PasswordLink) => void }) {
  const { api } = useSession();
  const { error, busy, submit } = useSubmit();

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = e.currentTarget;
    const f = new FormData(form);
    const role = f.get("role");
    if (!isRole(role)) return; // the select only offers roles
    void submit(async () => {
      const r = await api.POST("/api/v1/users", { body: { email: String(f.get("email")), role } });
      if (!r.data) return problemMessage(r.error);
      const { password_link, ...u } = r.data;
      form.reset();
      onAdded(u, password_link);
    });
  };

  return (
    <form className={card} onSubmit={onSubmit} aria-label="Add a user">
      <CardTitle>Add a user</CardTitle>
      <div className="flex flex-wrap items-end gap-3">
        <Label>
          Email
          <Input name="email" type="email" required autoComplete="off" />
        </Label>
        <Label>
          Role
          <Select name="role" defaultValue="member">
            <RoleOptions />
          </Select>
        </Label>
        <Button type="submit" variant="primary" disabled={busy}>
          Add user
        </Button>
      </div>
      <p className={hint}>Members manage flags and review changes. Admins also manage users, SDK keys, protection and the license. To limit a member, make a <Link to="/roles">custom role</Link>.</p>
      <ErrorText error={error} />
    </form>
  );
}

function LinkPanel({ email, link, onDone }: { email: string; link: PasswordLink; onDone: () => void }) {
  return (
    <ShownOnce
      title={`Password link for ${email}`}
      label="Password link"
      value={link.url}
      note={
        <>
          <strong>Send this link to {email} now.</strong> It is shown only once. It works once, until {when(link.expires_at)}, and lets them
          set their own password.
        </>
      }
      copies={[{ label: "Copy link", text: link.url }]}
      onDone={onDone}
    />
  );
}

function UserRow({ user: u, customRoles, self, onChanged, onLink }: { user: User; customRoles: CustomRole[]; self: boolean; onChanged: (u: User) => void; onLink: (l: PasswordLink) => void }) {
  const { api } = useSession();
  const { error, busy, submit } = useSubmit();
  const [confirmingReset, setConfirmingReset] = useState(false);
  const path = { id: u.id };
  const disabled = u.disabled_at !== null;

  const edit = (body: { role?: Role; disabled?: boolean }) =>
    submit(async () => {
      const r = await api.PATCH("/api/v1/users/{id}", { params: { path }, body });
      if (!r.data) return problemMessage(r.error);
      onChanged(r.data);
    });

  // A value is a built-in role or a custom one's id. Choosing Member or
  // Admin also takes a custom role away.
  const setRole = (value: string) => {
    if (isRole(value)) return edit({ role: value });
    return submit(async () => {
      const r = await api.PUT("/api/v1/roles/{id}/users/{user}", { params: { path: { id: value, user: u.id } } });
      if (!r.data) return problemMessage(r.error);
      onChanged(r.data);
    });
  };
  // Without a license, the custom role they have still shows.
  const current = u.custom_role;
  const offered = current && !customRoles.some((r) => r.id === current.id) ? [...customRoles, current] : customRoles;

  const reset = () =>
    submit(async () => {
      const r = await api.POST("/api/v1/users/{id}/reset-password", { params: { path } });
      if (!r.data) return problemMessage(r.error);
      setConfirmingReset(false);
      onLink(r.data.password_link);
    });

  return (
    <tr className={disabled ? "opacity-60" : undefined}>
      <td>
        {u.email}
        {self && <Badge className="ml-2">you</Badge>}
        {disabled && <Badge tone="danger" className="ml-2">disabled</Badge>}
      </td>
      <td>
        {self ? (
          // Changing your own role, or disabling yourself, would lock you
          // out of this page; another admin can.
          <span>{roleLabel(u.role)}</span>
        ) : (
          <Label inline>
            <span className="sr-only">Role of {u.email}</span>
            <Select value={current?.id ?? u.role} onChange={(e) => void setRole(e.target.value)} disabled={busy}>
              <RoleOptions />
              {offered.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.name}
                </option>
              ))}
            </Select>
          </Label>
        )}
      </td>
      <td>{when(u.created_at)}</td>
      <td>
        {/* Resetting your own password would sign you out before you could copy the link. */}
        {!self && !confirmingReset && (
          <div className={row}>
            <Button onClick={() => setConfirmingReset(true)} disabled={busy} aria-label={`Reset password of ${u.email}`}>
              Reset password
            </Button>
            <Button
              variant={disabled ? "default" : "danger"}
              onClick={() => void edit({ disabled: !disabled })}
              disabled={busy}
              aria-label={`${disabled ? "Enable" : "Disable"} ${u.email}`}
            >
              {disabled ? "Enable" : "Disable"}
            </Button>
          </div>
        )}
        {confirmingReset && (
          <ConfirmInline
            label={`Confirm resetting the password of ${u.email}`}
            confirm="Yes, reset"
            busy={busy}
            onConfirm={reset}
            onCancel={() => setConfirmingReset(false)}
          >
            Their password stops working and they are signed out at once.
          </ConfirmInline>
        )}
        <ErrorText error={error} />
      </td>
    </tr>
  );
}
