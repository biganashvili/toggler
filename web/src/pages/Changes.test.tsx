import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import type { ChangeRequest } from "../components/changes";
import { admin, anEnv, aProject, json, member, problem, renderApp, scripted, signedIn } from "../test/scripted";

afterEach(cleanup);

const T = "2026-12-24T10:00:00Z";
const LATER = "2099-01-07T10:00:00Z";
const dana = { id: "0190c3c0-0000-7000-8000-0000000000d1", email: "dana@example.com" };
const eve = { id: "0190c3c0-0000-7000-8000-0000000000e1", email: "eve@example.com" };
const aCR = (o: Partial<ChangeRequest> = {}): ChangeRequest => ({
  id: "0190c3c0-0000-7000-8000-0000000000c1", kind: "set_value", project: "shop", flag: "new-checkout", environment: "prod",
  status: "pending", comment: "launch", base_revision: 3, base_value: false, proposed_value: true, required_approvals: 2,
  requested_by: dana, reviews: [], created_at: T, expires_at: LATER, applied_at: null, applied_by: null, ...o,
});
const page = (items: ChangeRequest[]) => json(200, "ChangeRequestPage", { items, next_cursor: null });
const shop = { ...aProject(), environments: [anEnv({ key: "prod", name: "Production" }), anEnv({ key: "staging", name: "Staging", sort_order: 2 })] };

function inbox(routes: Parameters<typeof scripted>[0], path = "/changes") {
  const s = scripted({
    ...signedIn(admin),
    "GET /api/v1/projects": () => json(200, "ProjectPage", { items: [aProject(), aProject({ key: "blog", name: "Blog" })], next_cursor: null }),
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", shop),
    ...routes,
  });
  renderApp(s.api, path);
  return s;
}

it("is an inbox of pending requests, with each one's change, flag and approvals", async () => {
  const s = inbox({
    "GET /api/v1/change-requests": () =>
      page([aCR(), aCR({ id: "0190c3c0-0000-7000-8000-0000000000c2", kind: "archive", environment: null, base_revision: null, base_value: { archived: false }, proposed_value: { archived: true }, reviews: [{ by: eve, decision: "approve", comment: "", created_at: T }] })]),
  });

  const table = await screen.findByRole("table", { name: "Change requests" });
  const rows = within(table).getAllByRole("row").slice(1);
  expect(within(rows[0]!).getByRole("link", { name: "Off → On" }).getAttribute("href")).toBe("/changes/0190c3c0-0000-7000-8000-0000000000c1");
  expect(within(rows[0]!).getByRole("link", { name: "new-checkout" }).getAttribute("href")).toBe("/projects/shop/flags/new-checkout");
  expect(rows[0]!.textContent).toMatch(/launch.*Production|prod/);
  expect(rows[0]!.textContent).toMatch(/0 of 2 approvals.*Pending/);
  expect(rows[1]!.textContent).toMatch(/Archive the flag.*All.*1 of 2 approvals/);
  expect(s.callsTo("GET /api/v1/change-requests")[0]!.query.get("status")).toBe("pending");
  expect(s.unexpected).toEqual([]);
});

it("filters by status, project and environment, in the address", async () => {
  const s = inbox({ "GET /api/v1/change-requests": () => page([]) });
  const query = () => s.callsTo("GET /api/v1/change-requests").at(-1)!.query;

  expect(await screen.findByText("Nothing is waiting for review.")).toBeTruthy();
  const filters = screen.getByRole("search", { name: "Filter change requests" });
  await userEvent.selectOptions(within(filters).getByLabelText(/status/i), "Out of date");
  await waitFor(() => expect(query().get("status")).toBe("stale"));
  await userEvent.selectOptions(within(filters).getByLabelText(/project/i), "Shop");
  await waitFor(() => expect(query().get("project")).toBe("shop"));
  await userEvent.selectOptions(await within(filters).findByLabelText(/environment/i), "Staging");
  await waitFor(() => expect(query().get("env")).toBe("staging"));
  await userEvent.selectOptions(within(filters).getByLabelText(/status/i), "All");
  await waitFor(() => expect(query().has("status")).toBe(false));
  expect(screen.getByText("No change requests match.")).toBeTruthy();
});

it("starts from the filters in the address", async () => {
  const s = inbox({ "GET /api/v1/change-requests": () => page([aCR({ status: "stale" })]) }, "/changes?status=stale&project=shop&env=prod");

  const row = within(await screen.findByRole("table", { name: "Change requests" })).getAllByRole("row")[1]!;
  expect(row.dataset.status).toBe("stale");
  expect(within(row).getByText("Out of date")).toBeTruthy();
  const q = s.callsTo("GET /api/v1/change-requests")[0]!.query;
  expect([q.get("status"), q.get("project"), q.get("env")]).toEqual(["stale", "shop", "prod"]);
});

/** The page of request cr, as user, with the routes a test adds. */
function detail(cr: ChangeRequest, routes: Parameters<typeof scripted>[0] = {}, user = admin) {
  const s = scripted({ ...signedIn(user), "GET /api/v1/change-requests/:id": () => json(200, "ChangeRequest", cr), ...routes });
  renderApp(s.api, `/changes/${cr.id}`);
  return s;
}

it("shows the diff, the reviews and who asked", async () => {
  detail(aCR({ reviews: [{ by: eve, decision: "approve", comment: "looks right", created_at: T }] }));

  const change = await screen.findByLabelText("Change");
  expect(within(change).getByText("Before (revision 3)")).toBeTruthy();
  expect(change.textContent).toMatch(/Before \(revision 3\)Off.*AfterOn/);
  const reviews = screen.getByRole("region", { name: "Reviews" });
  expect(reviews.textContent).toMatch(/eve@example.com approved.*looks right/);
  expect(screen.getByText("1 of 2 approvals")).toBeTruthy();
  expect(screen.getByText(/dana@example.com/)).toBeTruthy();
  expect(screen.getByText("launch")).toBeTruthy();
});

it("lets a reviewer approve with a comment", async () => {
  const s = detail(aCR(), {
    "POST /api/v1/change-requests/:id/approve": ({ body }) =>
      json(200, "ChangeRequest", aCR({ reviews: [{ by: { id: admin.id, email: admin.email }, decision: "approve", comment: body.comment, created_at: T }] })),
  });

  const review = await screen.findByRole("region", { name: "Review" });
  await userEvent.type(within(review).getByLabelText(/comment/i), "ship it");
  await userEvent.click(within(review).getByRole("button", { name: "Approve" }));

  expect(await screen.findByText("You approved this.")).toBeTruthy();
  expect(screen.getByText("1 of 2 approvals")).toBeTruthy();
  expect(s.callsTo("POST /api/v1/change-requests/:id/approve")[0]!.body).toEqual({ comment: "ship it" });
});

it("lets a reviewer reject", async () => {
  const s = detail(aCR(), {
    "POST /api/v1/change-requests/:id/reject": () =>
      json(200, "ChangeRequest", aCR({ status: "rejected", reviews: [{ by: { id: admin.id, email: admin.email }, decision: "reject", comment: "", created_at: T }] })),
  });

  await userEvent.click(within(await screen.findByRole("region", { name: "Review" })).getByRole("button", { name: "Reject" }));

  expect(await screen.findByText("Rejected")).toBeTruthy();
  expect(screen.queryByRole("region", { name: "Review" })).toBeNull();
  expect(s.callsTo("POST /api/v1/change-requests/:id/reject")).toHaveLength(1);
});

it("offers the requester only to cancel", async () => {
  const s = detail(aCR({ requested_by: { id: member.id, email: member.email } }), {
    "POST /api/v1/change-requests/:id/cancel": () => json(200, "ChangeRequest", aCR({ status: "cancelled", requested_by: { id: member.id, email: member.email } })),
  }, member);

  const mine = await screen.findByRole("region", { name: "Your request" });
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
  await userEvent.click(within(mine).getByRole("button", { name: "Cancel request" }));

  expect(await screen.findByText("Cancelled")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Cancel request" })).toBeNull();
  expect(s.callsTo("POST /api/v1/change-requests/:id/cancel")).toHaveLength(1);
});

it("shows an out-of-date request clearly, with no actions", async () => {
  detail(aCR({ status: "stale" }));

  expect(await screen.findByText("Out of date")).toBeTruthy();
  const why = screen.getByRole("status");
  expect(why.dataset.status).toBe("stale");
  expect(why.textContent).toMatch(/value changed after this was requested.*can no longer apply/);
  expect(within(screen.getByRole("main")).queryByRole("button")).toBeNull();
});

it("when an approval finds the request out of date, says why and shows it as it is now", async () => {
  const s = detail(aCR(), {
    "POST /api/v1/change-requests/:id/approve": () => problem(409, "the value changed since this was requested; the request is now stale"),
  });
  // The reload after the 409 finds it stale.
  let reads = 0;
  s.api.use({
    onResponse({ request, response }) {
      if (new URL(request.url).pathname.endsWith("/change-requests/" + aCR().id) && ++reads > 1) {
        return json(200, "ChangeRequest", aCR({ status: "stale" }));
      }
      return response;
    },
  });

  await userEvent.click(within(await screen.findByRole("region", { name: "Review" })).getByRole("button", { name: "Approve" }));

  expect(await screen.findByText("Out of date")).toBeTruthy();
  expect(screen.getByText(/the request is now stale/)).toBeTruthy();
});

it("doesn't offer to review an expired request", async () => {
  detail(aCR({ expires_at: "2020-01-01T00:00:00Z" }));
  expect(await screen.findByText(/has expired and can no longer be reviewed/)).toBeTruthy();
  expect(within(screen.getByRole("main")).queryByRole("button")).toBeNull();
});

it("is linked in the header", async () => {
  inbox({ "GET /api/v1/change-requests": () => page([]) });
  expect((await screen.findByRole("link", { name: "Changes" })).getAttribute("href")).toBe("/changes");
});
