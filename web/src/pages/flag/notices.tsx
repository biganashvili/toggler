import { Link } from "react-router";
import { approvalCount, changeSummary, type ChangeRequest } from "../../components/changes";
import { cx, muted, notice } from "../../ui";

/** The pending change requests for a value, or for the whole flag. */
export function Pending({ requests }: { requests: ChangeRequest[] }) {
  if (requests.length === 0) return null;
  return (
    <div className={cx("grid gap-1", notice("warning"))} role="region" aria-label="Pending changes">
      <strong>{requests.length === 1 ? "1 pending change" : `${requests.length} pending changes`}</strong>
      <ul className="grid gap-1 text-foreground">
        {requests.map((cr) => (
          <li key={cr.id}>
            <Link to={`/changes/${cr.id}`}>{changeSummary(cr)}</Link>{" "}
            <span className={muted}>
              by {cr.requested_by.email}, {approvalCount(cr)}
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
}

/** A status line, with a link to the change request it is about, if any. */
export function RequestNotice({ text, request }: { text: string; request?: string }) {
  return (
    <p role="status" className={notice("success")}>
      {text} {request && <Link to={`/changes/${request}`}>View request</Link>}
    </p>
  );
}
