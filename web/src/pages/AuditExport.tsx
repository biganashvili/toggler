import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { problemMessage, type LicenseState } from "../api/client";
import { ConfirmInline } from "../components/confirm";
import { when } from "../components/text";
import { ErrorText, useLoad, useSubmit } from "../load";
import { useSession } from "../session";
import { Button, CardTitle, Input, Label, PageTitle, card, hint, muted, narrowPage, notice, row } from "../ui";

/** Admin only: streams audit events elsewhere and limits how long they are kept (a paid feature). */
export function AuditExportPage({ license }: { license?: LicenseState }) {
  const { user } = useSession();
  const access = license?.features.find((f) => f.feature === "audit_export")?.access;
  return (
    <div className={narrowPage}>
      <PageTitle>Audit export and retention</PageTitle>
      {user.role !== "admin" ? (
        <p>Only admins can set up audit export.</p>
      ) : access === "locked" ? (
        <p>
          Audit export is a paid feature. <Link to="/license">Install a license</Link> that covers it to send audit events to your monitoring
          and security tools, download them, and delete old ones. Until then they are kept with no time limit.
        </p>
      ) : (
        access && (
          <>
            {access === "read_only" && (
              <p role="status" className={notice("warning")}>
                The license has expired: streaming is paused and old events are no longer deleted. Events wait and are sent once a new license is
                installed. Downloads still work.
              </p>
            )}
            <Stream readOnly={access === "read_only"} />
            <Retention readOnly={access === "read_only"} />
            <p>
              To download events as CSV or JSON, filter the <Link to="/audit">audit log</Link>.
            </p>
          </>
        )
      )}
    </div>
  );
}

function Stream({ readOnly }: { readOnly: boolean }) {
  const { api } = useSession();
  const state = useLoad(() => api.GET("/api/v1/audit/export/stream"), [api]);
  const { error, busy, submit } = useSubmit();
  const [confirming, setConfirming] = useState(false);
  const stream = state.data?.stream;

  const save = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const secret = String(f.get("secret"));
    void submit(async () => {
      const r = await api.PUT("/api/v1/audit/export/stream", {
        body: { url: String(f.get("url")).trim(), ...(secret ? { secret } : {}) },
      });
      if (!r.data) return problemMessage(r.error);
      await state.reload();
    });
  };
  const stop = () =>
    submit(async () => {
      const r = await api.DELETE("/api/v1/audit/export/stream");
      if (!r.response.ok) return problemMessage(r.error);
      setConfirming(false);
      await state.reload();
    });

  return (
    <>
      <ErrorText error={state.error} />
      {state.data && (
        <form key={stream ? `${stream.created_at} ${stream.url}` : ""} className={card} onSubmit={save} aria-label="Audit stream">
          <CardTitle>Stream events</CardTitle>
          <p className={muted}>Sends every audit event from now on to a webhook or a syslog server.</p>
          <Label>
            Destination
            <Input
              name="url" required defaultValue={stream?.url} disabled={readOnly} autoComplete="off" spellCheck={false}
              placeholder="https://siem.example.com/toggler or tls://siem.example.com:6514"
            />
          </Label>
          <Label>
            Signing secret
            <Input name="secret" type="password" minLength={16} disabled={readOnly} autoComplete="new-password" />
          </Label>
          <p className={hint}>
            For a webhook, at least 16 characters; the receiver checks <code>X-Signature</code> with it. Syslog doesn't use it.
            {stream && " Leave it empty to keep the current one."}
          </p>
          {stream && (
            <p>
              {stream.pending === 0 ? "Nothing is waiting." : `${stream.pending} waiting to be sent.`}{" "}
              {stream.last_delivered_at ? `Last delivered ${when(stream.last_delivered_at)}.` : "Nothing delivered yet."}{" "}
              <Button onClick={() => void state.reload()}>Refresh</Button>
            </p>
          )}
          {stream?.last_error && <ErrorText error={`The last delivery failed and will be tried again: ${stream.last_error}`} />}
          {!readOnly && (
            <div className={row}>
              <Button type="submit" variant="primary" disabled={busy}>{stream ? "Save" : "Start streaming"}</Button>
              {stream && !confirming && (
                <Button variant="danger" onClick={() => setConfirming(true)}>Stop streaming</Button>
              )}
            </div>
          )}
          {confirming && (
            <ConfirmInline label="Confirm stopping" confirm="Yes, stop" busy={busy} onConfirm={stop} onCancel={() => setConfirming(false)}>
              Events still waiting won't be sent. They stay in the audit log.
            </ConfirmInline>
          )}
          <ErrorText error={error} />
        </form>
      )}
    </>
  );
}

function Retention({ readOnly }: { readOnly: boolean }) {
  const { api } = useSession();
  const policy = useLoad(() => api.GET("/api/v1/audit/retention"), [api]);
  const { error, busy, submit } = useSubmit();
  const [asked, setAsked] = useState<number>();
  const days = policy.data?.days;

  const ask = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    setAsked(Number(new FormData(e.currentTarget).get("days")));
  };
  const save = () =>
    submit(async () => {
      const r = await api.PUT("/api/v1/audit/retention", { body: { days: asked! } });
      if (!r.data) return problemMessage(r.error);
      setAsked(undefined);
      await policy.reload();
    });
  const remove = () =>
    submit(async () => {
      const r = await api.DELETE("/api/v1/audit/retention");
      if (!r.response.ok) return problemMessage(r.error);
      await policy.reload();
    });

  return (
    <>
      <ErrorText error={policy.error} />
      {policy.data && (
        <form key={days ?? ""} className={card} onSubmit={ask} aria-label="Audit retention">
          <CardTitle>Retention</CardTitle>
          <p>{days ? `Events older than ${days} days are deleted.` : "Events are kept with no time limit."}</p>
          <Label>
            Days to keep events
            <Input name="days" type="number" min={30} max={3650} required defaultValue={days ?? undefined} disabled={readOnly} />
          </Label>
          {!readOnly && asked === undefined && (
            <div className={row}>
              <Button type="submit" variant="primary" disabled={busy}>Set retention</Button>
              {days && <Button onClick={() => void remove()} disabled={busy}>Keep with no time limit</Button>}
            </div>
          )}
          {asked !== undefined && (
            <ConfirmInline label="Confirm retention" confirm="Yes, delete older events" busy={busy} onConfirm={save} onCancel={() => setAsked(undefined)}>
              Events older than {asked} days are deleted at once, and from then on as they age. This can't be undone.
            </ConfirmInline>
          )}
          <ErrorText error={error} />
        </form>
      )}
    </>
  );
}
