import type { components } from "../api/schema";
import { showValue } from "./values";
import { approvals } from "./text";

export type ChangeRequest = components["schemas"]["ChangeRequest"];
export type ChangeRequestStatus = components["schemas"]["ChangeRequestStatus"];

export const STATUSES: ChangeRequestStatus[] = ["pending", "applied", "rejected", "stale", "cancelled", "expired"];

const LABELS: Record<ChangeRequestStatus, string> = {
  pending: "Pending",
  applied: "Applied",
  rejected: "Rejected",
  stale: "Out of date",
  cancelled: "Cancelled",
  expired: "Expired",
};

/** What each status means, for the request's page. */
export const STATUS_HELP: Record<ChangeRequestStatus, string> = {
  pending: "Waiting for approval.",
  applied: "Approved and applied.",
  rejected: "A reviewer rejected it; nothing changed.",
  stale:
    "The value changed after this was requested (another change was applied, or an emergency override), so it can no longer apply. Request the change again if it is still wanted.",
  cancelled: "The requester withdrew it; nothing changed.",
  expired: "Nobody approved it in time; nothing changed. Request it again if it is still wanted.",
};

/** A request's status as a badge; out-of-date ones stand out. */
export function StatusBadge({ status }: { status: ChangeRequestStatus }) {
  const tone = status === "stale" ? "badge stale" : status === "rejected" ? "badge danger" : status === "applied" ? "badge ok" : "badge";
  return <span className={tone}>{LABELS[status]}</span>;
}

export const statusLabel = (s: ChangeRequestStatus) => LABELS[s];

const archived = (v: unknown) => typeof v === "object" && v !== null && (v as { archived?: boolean }).archived === true;

/** One line: what the request does. */
/**
 * Whether an answer that may be the change itself or the request it became
 * (200 or 202, SPEC §5) is the request.
 */
export function isChangeRequest(data: object | undefined): data is ChangeRequest {
  return data !== undefined && "required_approvals" in data && "reviews" in data;
}

export function changeSummary(cr: ChangeRequest): string {
  if (cr.kind === "archive") return archived(cr.proposed_value) ? "Archive the flag" : "Restore the flag";
  return `${showValue(undefined, cr.base_value)} → ${showValue(undefined, cr.proposed_value)}`;
}

/** The value before and after, side by side. */
export function Diff({ cr }: { cr: ChangeRequest }) {
  if (cr.kind === "archive") {
    return (
      <p className="diff-line">
        <strong>{changeSummary(cr)}</strong> in every environment.
      </p>
    );
  }
  return <BeforeAfter before={cr.base_value} after={cr.proposed_value} beforeLabel={`Before (revision ${cr.base_revision})`} />;
}

/** A value as text: objects pretty-printed, nothing as "—". */
const show = (v: unknown) => (v === null || v === undefined ? "—" : typeof v === "object" ? JSON.stringify(v, null, 2) : showValue(undefined, v));

/** Two values side by side, before and after a change. */
export function BeforeAfter({ before, after, beforeLabel = "Before", label = "Change" }: { before: unknown; after: unknown; beforeLabel?: string; label?: string }) {
  return (
    <dl className="diff" aria-label={label}>
      <div className="before">
        <dt>{beforeLabel}</dt>
        <dd>
          <pre>{show(before)}</pre>
        </dd>
      </div>
      <div className="after">
        <dt>After</dt>
        <dd>
          <pre>{show(after)}</pre>
        </dd>
      </div>
    </dl>
  );
}

/** "1 of 2 approvals". */
export function approvalCount(cr: ChangeRequest): string {
  const n = cr.reviews.filter((r) => r.decision === "approve").length;
  return `${n} of ${approvals(cr.required_approvals)}`;
}
