import { Link } from "react-router";
import { approvalCount, changeSummary, type ChangeRequest } from "../../components/changes";

/** The pending change requests for a value, or for the whole flag. */
export function Pending({ requests }: { requests: ChangeRequest[] }) {
  if (requests.length === 0) return null;
  return (
    <div className="pending" role="region" aria-label="Pending changes">
      <strong>{requests.length === 1 ? "1 pending change" : `${requests.length} pending changes`}</strong>
      <ul className="plain">
        {requests.map((cr) => (
          <li key={cr.id}>
            <Link to={`/changes/${cr.id}`}>{changeSummary(cr)}</Link> <span className="muted">by {cr.requested_by.email}, {approvalCount(cr)}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

/** A status line, with a link to the change request it is about, if any. */
export function RequestNotice({ text, request }: { text: string; request?: string }) {
  return (
    <p role="status">
      {text} {request && <Link to={`/changes/${request}`}>View request</Link>}
    </p>
  );
}
