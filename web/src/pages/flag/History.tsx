import type { AuditEvent, Flag } from "../../api/client";
import { when } from "../../components/text";
import { showValue } from "../../components/values";
import { ErrorText, LoadMore, usePaged } from "../../load";
import { useSession } from "../../session";
import { envName, useProject } from "../Project";
import { Badge, CardTitle, card, cx, hint, muted } from "../../ui";

/** The flag's changes from the audit log, newest first. */
export function History({ flag, changes }: { flag: Flag; changes: number }) {
  const { api } = useSession();
  const { project } = useProject();
  const list = usePaged(
    (cursor) => api.GET("/api/v1/audit", { params: { query: { project: project.key, flag: flag.key, cursor, limit: 20 } } }),
    [api, project.key, flag.key, changes],
  );

  return (
    <section className={card}>
      <CardTitle level="h3">History</CardTitle>
      <ErrorText error={list.error} />
      {list.items && list.items.length === 0 && <p className={muted}>No changes recorded yet.</p>}
      {list.items && list.items.length > 0 && (
        <ol aria-label="History" className="grid divide-y divide-border">
          {list.items.map((e) => (
            <li key={e.id} className="py-2.5 first:pt-0 last:pb-0">
              <time className={cx("block", hint)} dateTime={e.created_at}>
                {when(e.created_at)}
              </time>{" "}
              <strong>{e.actor.display}</strong> {describe(e, (key) => (key === null ? "" : envName(project, key)))}
              {e.target.id !== flag.id && <span className={muted}> (an earlier flag with this key)</span>}
              {e.emergency && <Badge tone="danger" className="ml-2 whitespace-normal">emergency: {e.reason}</Badge>}
            </li>
          ))}
        </ol>
      )}
      <LoadMore list={list} />
    </section>
  );
}

/**
 * What an event did, in words. Values show by their own JSON type: the
 * history can include an earlier flag with this key and another type.
 */
function describe(e: AuditEvent, envName: (key: string | null) => string): string {
  switch (e.action) {
    case "flag.created":
      return "created the flag";
    case "flag.value.updated":
      return `changed ${envName(e.environment)} from ${showValue(undefined, e.before)} to ${showValue(undefined, e.after)}`;
    case "flag.updated":
      return "edited the name or description";
    case "flag.archived":
      return "archived the flag";
    case "flag.restored":
      return "restored the flag";
    case "flag.deleted":
      return "deleted the flag";
    default:
      return e.action;
  }
}
