import { useState, type FormEvent } from "react";
import { problemMessage, type User } from "../api/client";
import type { components } from "../api/schema";
import { ShownOnce } from "../components/secret";
import { ErrorText, LoadMore, usePaged, useSubmit } from "../load";
import { useSession } from "../session";
import { when } from "../components/text";
import { ConfirmInline } from "../components/confirm";

type PasswordLink = components["schemas"]["PasswordLink"];
type Role = User["role"];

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
export function UsersPage() {
  const { user } = useSession();
  if (user.role !== "admin") {
    return (
      <div className="page">
        <h1>Users</h1>
        <p>Only admins can manage users.</p>
      </div>
    );
  }
  return <ManageUsers />;
}

function ManageUsers() {
  const { api, user: me } = useSession();
  const users = usePaged((cursor) => api.GET("/api/v1/users", { params: { query: { cursor } } }), [api]);
  // Rows changed on this page, by id, over the loaded ones.
  const [edited, setEdited] = useState<Record<string, User>>({});
  const [link, setLink] = useState<{ email: string; link: PasswordLink }>();

  const changed = (u: User) => setEdited((e) => ({ ...e, [u.id]: u }));

  return (
    <div className="page">
      <h1>Users</h1>
      <p className="muted">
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
        <table aria-label="Users" className="users">
          <thead>
            <tr>
              <th>Email</th>
              <th>Role</th>
              <th>Added</th>
              <th>
                <span className="visually-hidden">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {users.items.map((u) => (
              <UserRow key={u.id} user={edited[u.id] ?? u} self={u.id === me.id} onChanged={changed} onLink={(l) => setLink({ email: u.email, link: l })} />
            ))}
          </tbody>
        </table>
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
    <form className="card" onSubmit={onSubmit} aria-label="Add a user">
      <h2>Add a user</h2>
      <div className="row">
        <label>
          Email
          <input name="email" type="email" required autoComplete="off" />
        </label>
        <label>
          Role
          <select name="role" defaultValue="member">
            <RoleOptions />
          </select>
        </label>
        <button type="submit" disabled={busy}>
          Add user
        </button>
      </div>
      <p className="hint muted">Members manage flags and review changes. Admins also manage users, SDK keys, protection and the license.</p>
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

function UserRow({ user: u, self, onChanged, onLink }: { user: User; self: boolean; onChanged: (u: User) => void; onLink: (l: PasswordLink) => void }) {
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

  const reset = () =>
    submit(async () => {
      const r = await api.POST("/api/v1/users/{id}/reset-password", { params: { path } });
      if (!r.data) return problemMessage(r.error);
      setConfirmingReset(false);
      onLink(r.data.password_link);
    });

  return (
    <tr className={disabled ? "muted" : undefined}>
      <td>
        {u.email}
        {self && <span className="badge">you</span>}
        {disabled && <span className="badge danger">disabled</span>}
      </td>
      <td>
        {self ? (
          // Changing your own role, or disabling yourself, would lock you
          // out of this page; another admin can.
          <span>{roleLabel(u.role)}</span>
        ) : (
          <label className="inline">
            <span className="visually-hidden">Role of {u.email}</span>
            <select value={u.role} onChange={(e) => isRole(e.target.value) && void edit({ role: e.target.value })} disabled={busy}>
              <RoleOptions />
            </select>
          </label>
        )}
      </td>
      <td>{when(u.created_at)}</td>
      <td>
        {/* Resetting your own password would sign you out before you could copy the link. */}
        {!self && !confirmingReset && (
          <div className="row">
            <button type="button" onClick={() => setConfirmingReset(true)} disabled={busy} aria-label={`Reset password of ${u.email}`}>
              Reset password
            </button>
            <button
              type="button"
              className={disabled ? undefined : "danger"}
              onClick={() => void edit({ disabled: !disabled })}
              disabled={busy}
              aria-label={`${disabled ? "Enable" : "Disable"} ${u.email}`}
            >
              {disabled ? "Enable" : "Disable"}
            </button>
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
