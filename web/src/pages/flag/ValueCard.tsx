import { useState } from "react";
import { problemMessage, type Environment, type Flag, type FlagValue } from "../../api/client";
import { isChangeRequest, type ChangeRequest } from "../../components/changes";
import { approvals } from "../../components/text";
import { parseValue, showValue, toText, ValueEditor } from "../../components/values";
import { can } from "../../access";
import { ErrorText, useSubmit } from "../../load";
import { useSession } from "../../session";
import { useProject } from "../Project";
import { Pending, RequestNotice } from "./notices";
import { Button, CardTitle, Input, Label, Textarea, card, muted, row } from "../../ui";

type Notice = { kind: "status" | "alert"; text: string; request?: string } | undefined;

/** The value in one environment: edit, then save or request the change. */
export function ValueCard({ flag, env, onChanged, pending }: { flag: Flag; env: Environment; onChanged: () => void; pending: ChangeRequest[] }) {
  const { api, user } = useSession();
  const [overriding, setOverriding] = useState(false);
  const { project } = useProject();
  const [base, setBase] = useState({ value: flag.values[env.key], revision: flag.revisions[env.key] ?? 0 });
  const [draft, setDraft] = useState(toText(flag.type, base.value));
  const [comment, setComment] = useState("");
  const [notice, setNotice] = useState<Notice>();
  const { busy, submit } = useSubmit();
  const mayEdit = can(user, "edit", project.key, env.key);
  const locked = flag.archived_at !== null || !mayEdit;
  const parsed = parseValue(flag.type, draft);
  const dirty = draft !== toText(flag.type, base.value);
  // A value now in effect: it becomes the base, and the draft starts from it.
  const applied = (v: FlagValue, text: string) => {
    setBase({ value: v.value, revision: v.revision });
    setDraft(toText(flag.type, v.value));
    setNotice({ kind: "status", text });
    onChanged();
  };

  const save = () =>
    submit(async () => {
      if (!parsed.ok) return;
      setNotice(undefined);
      const r = await api.PUT("/api/v1/projects/{project}/flags/{flag}/values/{env}", {
        params: { path: { project: project.key, flag: flag.key, env: env.key } },
        body: { value: parsed.value, expected_revision: base.revision, ...(env.protected && comment && { comment }) },
      });
      if (isChangeRequest(r.data)) {
        setNotice({
          kind: "status",
          text: `This environment is protected, so nothing changed yet: a change request was created. It applies once it has ${approvals(env.required_approvals)}.`,
          request: r.data.id,
        });
        setDraft(toText(flag.type, base.value));
        setComment("");
        onChanged();
        return;
      }
      if (r.data) {
        applied(r.data, "Saved.");
        return;
      }
      const current = r.error && "current" in r.error ? r.error.current : undefined;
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
    <section aria-label={env.name} className={card}>
      <CardTitle level="h3">{env.name}</CardTitle>
      {env.protected && <p className={muted}>Protected: changes need {approvals(env.required_approvals)}.</p>}
      {!mayEdit && <p className={muted}>Your role doesn't let you change this environment.</p>}
      <ValueEditor type={flag.type} label="Value" text={draft} onText={setDraft} disabled={locked || busy} />
      {env.protected && (
        <Label>
          Comment for reviewers
          <Input value={comment} onChange={(e) => setComment(e.target.value)} disabled={locked || busy} />
        </Label>
      )}
      <div className={row}>
        <Button variant="primary" onClick={() => void save()} disabled={locked || busy || !dirty || !parsed.ok}>
          {env.protected ? "Request change" : "Save"}
        </Button>
        {env.protected && user.role === "admin" && !overriding && (
          <Button variant="danger" onClick={() => setOverriding(true)} disabled={locked || busy || !dirty || !parsed.ok}>
            Emergency override…
          </Button>
        )}
      </div>
      {overriding && parsed.ok && (
        <EmergencyOverride
          flag={flag}
          env={env}
          value={parsed.value}
          revision={base.revision}
          onCancel={() => setOverriding(false)}
          onDone={(v) => {
            setOverriding(false);
            applied(v, "Overridden. The change is live, and recorded as an emergency.");
          }}
        />
      )}
      <Pending requests={pending} />
      {notice?.kind === "status" && <RequestNotice text={notice.text} request={notice.request} />}
      {notice?.kind === "alert" && <ErrorText error={notice.text} />}
    </section>
  );
}

/**
 * The admin's emergency override: applies the value at once in a protected
 * environment, with a reason that goes in the audit log and the emergency
 * webhook (PLAN A5).
 */
function EmergencyOverride({
  flag,
  env,
  value,
  revision,
  onCancel,
  onDone,
}: {
  flag: Flag;
  env: Environment;
  value: unknown;
  revision: number;
  onCancel: () => void;
  onDone: (v: FlagValue) => void;
}) {
  const { api } = useSession();
  const { project } = useProject();
  const [reason, setReason] = useState("");
  const { error, busy, submit } = useSubmit();

  const apply = () =>
    submit(async () => {
      const r = await api.PUT("/api/v1/projects/{project}/flags/{flag}/values/{env}", {
        params: { path: { project: project.key, flag: flag.key, env: env.key }, query: { emergency: true } },
        body: { value, expected_revision: revision, reason: reason.trim() },
      });
      // An override applies at once: the answer is never a change request.
      if (!r.data || isChangeRequest(r.data)) return problemMessage(r.error);
      onDone(r.data);
    });

  return (
    <div
      className="grid gap-3 rounded-lg border border-destructive/30 bg-destructive/5 p-4"
      role="dialog"
      aria-label={`Emergency override in ${env.name}`}
    >
      <p>
        <strong>
          Set {flag.key} to {showValue(flag.type, value)} in {env.name} now, without approval?
        </strong>{" "}
        Pending requests for this value become out of date. The override is recorded as an emergency in the audit log and sent to the emergency
        webhook.
      </p>
      <Label>
        Reason (required)
        <Textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={2} required disabled={busy} />
      </Label>
      <div className={row}>
        <Button variant="danger" onClick={() => void apply()} disabled={busy || reason.trim() === ""}>
          Override now
        </Button>
        <Button onClick={onCancel} disabled={busy}>
          Cancel
        </Button>
      </div>
      <ErrorText error={error} />
    </div>
  );
}
