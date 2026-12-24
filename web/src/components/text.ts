/** "1 approval", "2 approvals". */
export const approvals = (n: number) => `${n} ${n === 1 ? "approval" : "approvals"}`;

/** Project and environment keys, as the server checks them. */
export const SLUG_PATTERN = "[a-z0-9][a-z0-9\\-]{0,39}";

/** A time from the API, in the user's locale. */
export const when = (t: string) => new Date(t).toLocaleString();
