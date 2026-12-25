import { useState, type FormEvent } from "react";
import { problemMessage } from "../api/client";
import type { components } from "../api/schema";
import { ShownOnce } from "../components/secret";
import { ErrorText, useLoad, useSubmit } from "../load";
import { useSession } from "../session";
import { when } from "../components/text";
import { ConfirmInline } from "../components/confirm";
import { Button, CardTitle, Input, Label, PageTitle, Select, Table, card, empty, muted, page } from "../ui";

type APIToken = components["schemas"]["APIToken"];

const DAY = 86400;
/** Expiry choices for a new token, in seconds; "" never expires. */
const EXPIRIES = [
  { label: "90 days", value: String(90 * DAY) },
  { label: "30 days", value: String(30 * DAY) },
  { label: "1 year", value: String(365 * DAY) },
  { label: "Never", value: "" },
];


function state(t: APIToken): string {
  switch (t.status) {
    case "active":
      return t.expires_at ? `Expires ${when(t.expires_at)}` : "Never expires";
    case "expired":
      return `Expired ${when(t.expires_at!)}`;
    case "revoked":
      return `Revoked ${when(t.revoked_at!)}`;
  }
}

/** Everyone's own API tokens, for automation that acts as them. */
export function TokensPage() {
  const { api } = useSession();
  const tokens = useLoad(() => api.GET("/api/v1/tokens"), [api]);
  const [issued, setIssued] = useState<string>();

  return (
    <div className={page}>
      <PageTitle>API tokens</PageTitle>
      <p className={muted}>
        A token lets scripts and CI use the API as you: with your permissions, and your approval rules. Send it as{" "}
        <code>Authorization: Bearer &lt;token&gt;</code>. Revoke a token you no longer use, or one that may have leaked.
      </p>
      <CreateToken
        onCreated={async (t) => {
          setIssued(t);
          await tokens.reload();
        }}
      />
      {issued && (
        <ShownOnce
          title="New API token"
          label="API token"
          value={issued}
          note={
            <>
              <strong>Copy this token now.</strong> It is shown only once; Toggler keeps just its hash.
            </>
          }
          copies={[
            { label: "Copy token", text: issued },
            { label: "Copy as curl", text: `curl -H "Authorization: Bearer ${issued}" ${window.location.origin}/api/v1/me` },
          ]}
          onDone={() => setIssued(undefined)}
        />
      )}
      <ErrorText error={tokens.error} />
      {tokens.data && tokens.data.items.length === 0 && <p className={empty}>No tokens yet.</p>}
      {tokens.data && tokens.data.items.length > 0 && (
        <Table aria-label="API tokens">
          <thead>
            <tr>
              <th>Name</th>
              <th>Token</th>
              <th>Last used</th>
              <th>State</th>
              <th>
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {tokens.data.items.map((t) => (
              <TokenRow key={t.id} token={t} onChanged={tokens.reload} />
            ))}
          </tbody>
        </Table>
      )}
    </div>
  );
}

function CreateToken({ onCreated }: { onCreated: (token: string) => Promise<void> }) {
  const { api } = useSession();
  const { error, busy, submit } = useSubmit();

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = e.currentTarget;
    const f = new FormData(form);
    const expires = String(f.get("expires"));
    void submit(async () => {
      const r = await api.POST("/api/v1/tokens", {
        body: { name: String(f.get("name")), expires_in: expires ? Number(expires) : null },
      });
      if (!r.data) return problemMessage(r.error);
      form.reset();
      await onCreated(r.data.token);
    });
  };

  return (
    <form className={card} onSubmit={onSubmit} aria-label="Create a token">
      <CardTitle>Create a token</CardTitle>
      <div className="flex flex-wrap items-end gap-3">
        <Label>
          Name
          <Input name="name" required maxLength={100} placeholder="CI deploys" autoComplete="off" />
        </Label>
        <Label>
          Expires after
          <Select name="expires" defaultValue={EXPIRIES[0]!.value}>
            {EXPIRIES.map((x) => (
              <option key={x.label} value={x.value}>
                {x.label}
              </option>
            ))}
          </Select>
        </Label>
        <Button type="submit" variant="primary" disabled={busy}>
          Create token
        </Button>
      </div>
      <ErrorText error={error} />
    </form>
  );
}

function TokenRow({ token: t, onChanged }: { token: APIToken; onChanged: () => Promise<void> }) {
  const { api } = useSession();
  const { error, busy, submit } = useSubmit();
  const [confirming, setConfirming] = useState(false);
  const usable = t.status === "active";

  const revoke = () =>
    submit(async () => {
      const r = await api.DELETE("/api/v1/tokens/{id}", { params: { path: { id: t.id } } });
      if (!r.response.ok) return problemMessage(r.error);
      setConfirming(false);
      await onChanged();
    });

  return (
    <tr className={usable ? undefined : "opacity-60"}>
      <td>{t.name}</td>
      <td>
        <code>{t.prefix}…</code>
      </td>
      <td>{t.last_used_at ? when(t.last_used_at) : "Never"}</td>
      <td>{state(t)}</td>
      <td>
        {usable && !confirming && (
          <Button variant="danger" onClick={() => setConfirming(true)} aria-label={`Revoke ${t.name}`}>
            Revoke
          </Button>
        )}
        {confirming && (
          <ConfirmInline label={`Confirm revoking ${t.name}`} confirm="Yes, revoke" busy={busy} onConfirm={revoke} onCancel={() => setConfirming(false)}>
            Revoke {t.name} now? Anything using it gets 401 at once.
          </ConfirmInline>
        )}
        <ErrorText error={error} />
      </td>
    </tr>
  );
}
