import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { aFlag, anEnv, anEvent, aProject, json, member, problem, renderApp, scripted, signedIn, type Flag } from "../test/scripted";

afterEach(cleanup);

const staging = anEnv({ key: "staging", name: "Staging", sort_order: 1 });
const prod = anEnv({ key: "prod", name: "Production", sort_order: 2, protected: true, required_approvals: 2 });
const shop = { ...aProject(), environments: [prod, staging] };

const T = "2026-12-24T11:00:00Z";
const noUsage = { from: "2026-11-25", to: "2026-12-24", last_evaluated_at: null, daily: [] };
const valueOf = (f: Flag, env: string, value: unknown, revision: number) =>
  json(200, "FlagValue", { flag: f.key, environment: env, type: f.type, value, revision, updated_at: T });

/** The flag page for f, with the routes a test adds. */
function flagPage(f: Flag, routes: Parameters<typeof scripted>[0] = {}) {
  const s = scripted({
    ...signedIn(),
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", shop),
    "GET /api/v1/projects/:project/flags/:flag": () => json(200, "Flag", f),
    "GET /api/v1/audit": () => json(200, "AuditEventPage", { items: [], next_cursor: null }),
    "GET /api/v1/projects/:project/flags/:flag/usage": () => json(200, "FlagUsage", noUsage),
    "GET /api/v1/change-requests": () => json(200, "ChangeRequestPage", { items: [], next_cursor: null }),
    ...routes,
  });
  renderApp(s.api, `/projects/shop/flags/${f.key}`);
  return s;
}

/** The card for one environment's value. */
const card = async (name: string) => (await screen.findByRole("region", { name })) as HTMLElement;
const puts = (s: ReturnType<typeof scripted>) => s.callsTo("PUT /api/v1/projects/:project/flags/:flag/values/:env");

it("shows the flag and an editor per environment, in environment order", async () => {
  const f = aFlag({ name: "New checkout", description: "The redesigned checkout", values: { staging: true, prod: false }, revisions: { staging: 3, prod: 1 } });
  const s = flagPage(f);

  expect(await screen.findByRole("heading", { name: "new-checkout" })).toBeTruthy();
  expect(screen.getByText("The redesigned checkout")).toBeTruthy();
  const regions = screen.getAllByRole("region").map((r) => r.getAttribute("aria-label"));
  expect(regions.slice(0, 2)).toEqual(["Staging", "Production"]);
  expect((within(await card("Staging")).getByRole("switch") as HTMLInputElement).checked).toBe(true);
  expect((within(await card("Production")).getByRole("switch") as HTMLInputElement).checked).toBe(false);
  expect(s.unexpected).toEqual([]);
});

it("saves a value with the revision it was loaded at", async () => {
  const f = aFlag({ values: { staging: false, prod: false }, revisions: { staging: 3, prod: 1 } });
  const s = flagPage(f, { "PUT /api/v1/projects/:project/flags/:flag/values/:env": ({ body }) => valueOf(f, "staging", body.value, 4) });

  const c = await card("Staging");
  const save = within(c).getByRole("button", { name: /save/i }) as HTMLButtonElement;
  expect(save.disabled).toBe(true); // nothing changed yet
  await userEvent.click(within(c).getByRole("switch"));
  await userEvent.click(save);

  expect(await within(c).findByRole("status")).toHaveProperty("textContent", expect.stringMatching(/saved/i));
  expect(puts(s)[0]).toMatchObject({ params: { env: "staging" }, body: { value: true, expected_revision: 3 } });
  // The next save builds on the new revision.
  await userEvent.click(within(c).getByRole("switch"));
  await userEvent.click(save);
  await within(c).findByText(/saved/i);
  expect(puts(s)[1]!.body).toMatchObject({ value: false, expected_revision: 4 });
});

it("edits text and number values", async () => {
  const banner = aFlag({ key: "banner", type: "string", values: { staging: "Hi", prod: "Hi" }, revisions: { staging: 1, prod: 1 } });
  const s = flagPage(banner, { "PUT /api/v1/projects/:project/flags/:flag/values/:env": ({ body }) => valueOf(banner, "staging", body.value, 2) });

  const box = within(await card("Staging")).getByRole("textbox", { name: /value/i });
  await userEvent.clear(box);
  await userEvent.type(box, "Hello");
  await userEvent.click(within(await card("Staging")).getByRole("button", { name: /save/i }));
  await within(await card("Staging")).findByText(/saved/i);
  expect(puts(s)[0]!.body).toMatchObject({ value: "Hello" });
});

it("refuses a number that isn't one", async () => {
  const limit = aFlag({ key: "limit", type: "number", values: { staging: 50, prod: 50 }, revisions: { staging: 1, prod: 1 } });
  const s = flagPage(limit);

  const c = await card("Staging");
  const box = within(c).getByRole("textbox", { name: /value/i });
  await userEvent.clear(box);
  await userEvent.type(box, "fifty");

  expect(within(c).getByText(/enter a number/i)).toBeTruthy();
  expect((within(c).getByRole("button", { name: /save/i }) as HTMLButtonElement).disabled).toBe(true);
  expect(puts(s)).toEqual([]);
});

it("validates JSON before saving an object value", async () => {
  const limits = aFlag({ key: "limits", type: "object", values: { staging: { seats: 5 }, prod: { seats: 5 } }, revisions: { staging: 1, prod: 1 } });
  const s = flagPage(limits, { "PUT /api/v1/projects/:project/flags/:flag/values/:env": ({ body }) => valueOf(limits, "staging", body.value, 2) });

  const c = await card("Staging");
  const box = within(c).getByRole("textbox", { name: /value/i });
  await userEvent.clear(box);
  await userEvent.type(box, '{{"seats": 10,}');
  expect(within(c).getByText(/not valid JSON/i)).toBeTruthy();
  expect((within(c).getByRole("button", { name: /save/i }) as HTMLButtonElement).disabled).toBe(true);

  await userEvent.clear(box);
  await userEvent.type(box, '{{"seats": 10}');
  await userEvent.click(within(c).getByRole("button", { name: /save/i }));
  await within(c).findByText(/saved/i);
  expect(puts(s)[0]!.body).toMatchObject({ value: { seats: 10 }, expected_revision: 1 });
});

it("on a conflict, shows the current value and saves on top of it next time", async () => {
  const f = aFlag({ values: { staging: false, prod: false }, revisions: { staging: 3, prod: 1 } });
  const s = flagPage(f, {
    "PUT /api/v1/projects/:project/flags/:flag/values/:env": [
      () =>
        problem(409, "the value changed since revision 3", {
          current: { flag: f.key, environment: "staging", type: "boolean", value: true, revision: 5, updated_at: T },
        }),
      ({ body }) => valueOf(f, "staging", body.value, 6),
    ],
  });

  const c = await card("Staging");
  await userEvent.click(within(c).getByRole("switch"));
  await userEvent.click(within(c).getByRole("button", { name: /save/i }));

  const alert = await within(c).findByRole("alert");
  expect(alert.textContent).toMatch(/changed this value since you loaded it/i);
  expect(alert.textContent).toMatch(/now On/);
  // The draft is kept, so saving again replaces the current value on purpose.
  expect((within(c).getByRole("switch") as HTMLInputElement).checked).toBe(true);
  await userEvent.click(within(c).getByRole("switch"));
  await userEvent.click(within(c).getByRole("button", { name: /save/i }));
  await within(c).findByText(/saved/i);
  expect(puts(s)[1]!.body).toMatchObject({ value: false, expected_revision: 5 });
});

it("in a protected environment, requests the change with a comment", async () => {
  const f = aFlag({ values: { staging: false, prod: false }, revisions: { staging: 1, prod: 7 } });
  const s = flagPage(f, {
    "PUT /api/v1/projects/:project/flags/:flag/values/:env": ({ body }) =>
      json(202, "ChangeRequest", {
        id: "0190c3c0-0000-7000-8000-0000000000aa", kind: "set_value", project: "shop", flag: f.key, environment: "prod",
        status: "pending", comment: body.comment, base_revision: 7, base_value: false, proposed_value: body.value,
        required_approvals: 2, requested_by: { id: "0190c3c0-0000-7000-8000-0000000000ab", email: "admin@example.com" },
        reviews: [], created_at: T, expires_at: T, applied_at: null, applied_by: null,
      }),
  });

  const c = await card("Production");
  expect(within(c).getByText(/protected/i)).toBeTruthy();
  await userEvent.click(within(c).getByRole("switch"));
  await userEvent.type(within(c).getByLabelText(/comment/i), "Launch day");
  await userEvent.click(within(c).getByRole("button", { name: /request change/i }));

  const status = await within(c).findByRole("status");
  expect(status.textContent).toMatch(/protected, so nothing changed yet: a change request was created.*2 approvals/i);
  expect(within(status).getByRole("link", { name: "View request" }).getAttribute("href")).toBe("/changes/0190c3c0-0000-7000-8000-0000000000aa");
  expect(puts(s)[0]).toMatchObject({ params: { env: "prod" }, body: { value: true, expected_revision: 7, comment: "Launch day" } });
  // Nothing applied yet: the editor shows the served value again.
  expect((within(c).getByRole("switch") as HTMLInputElement).checked).toBe(false);
});

const unprotected = { ...aProject(), environments: [staging] };
const archivedAt = "2026-12-24T12:00:00Z";
const changeRequest = (f: Flag) =>
  json(202, "ChangeRequest", {
    id: "0190c3c0-0000-7000-8000-0000000000ba", kind: "archive", project: "shop", flag: f.key, environment: null,
    status: "pending", comment: "", base_revision: null, base_value: { archived: false }, proposed_value: { archived: true },
    required_approvals: 2, requested_by: { id: "0190c3c0-0000-7000-8000-0000000000bb", email: "admin@example.com" },
    reviews: [], created_at: T, expires_at: T, applied_at: null, applied_by: null,
  });

it("archives a flag, which then can't be edited until restored", async () => {
  const f = aFlag({ values: { staging: true }, revisions: { staging: 1 } });
  const s = flagPage(f, {
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", unprotected),
    "POST /api/v1/projects/:project/flags/:flag/archive": () => json(200, "Flag", { ...f, archived_at: archivedAt }),
    "POST /api/v1/projects/:project/flags/:flag/restore": () => json(200, "Flag", { ...f, archived_at: null }),
  });

  await userEvent.click(await screen.findByRole("button", { name: /^archive/i }));

  expect(await screen.findByText(/archived/i, { selector: ".badge" })).toBeTruthy();
  expect((within(await card("Staging")).getByRole("switch") as HTMLInputElement).disabled).toBe(true);
  await userEvent.click(screen.getByRole("button", { name: /^restore/i }));
  await screen.findByRole("button", { name: /^archive/i });
  expect((within(await card("Staging")).getByRole("switch") as HTMLInputElement).disabled).toBe(false);
  expect(s.callsTo("POST /api/v1/projects/:project/flags/:flag/archive")).toHaveLength(1);
});

it("requests archiving when the project has a protected environment", async () => {
  const f = aFlag();
  flagPage(f, { "POST /api/v1/projects/:project/flags/:flag/archive": () => changeRequest(f) });

  await userEvent.click(await screen.findByRole("button", { name: /^archive/i }));

  expect((await screen.findByRole("status")).textContent).toMatch(/archive request created/i);
  expect(screen.queryByText(/archived/i, { selector: ".badge" })).toBeNull();
});

it("deletes an archived flag after confirming, and returns to the flag list", async () => {
  const f = aFlag({ archived_at: archivedAt, values: { staging: true }, revisions: { staging: 1 } });
  const s = flagPage(f, {
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", unprotected),
    "DELETE /api/v1/projects/:project/flags/:flag": () => new Response(null, { status: 204 }),
    "GET /api/v1/projects/:project/flags": () => json(200, "FlagPage", { items: [], next_cursor: null }),
  });

  expect(await screen.findByText(/archived/i, { selector: ".badge" })).toBeTruthy();
  await userEvent.click(screen.getByRole("button", { name: /^delete/i }));
  expect(s.callsTo("DELETE /api/v1/projects/:project/flags/:flag")).toEqual([]);
  await userEvent.click(screen.getByRole("button", { name: /yes, delete/i }));

  await screen.findByRole("searchbox", { name: /search flags/i });
  expect(s.callsTo("DELETE /api/v1/projects/:project/flags/:flag")).toHaveLength(1);
});

it("only offers delete for an archived flag", async () => {
  flagPage(aFlag());
  await screen.findByRole("button", { name: /^archive/i });
  expect(screen.queryByRole("button", { name: /^delete/i })).toBeNull();
});

it("shows why archiving failed", async () => {
  const f = aFlag();
  flagPage(f, { "POST /api/v1/projects/:project/flags/:flag/archive": () => problem(409, "an archive request for this flag is already pending") });

  await userEvent.click(await screen.findByRole("button", { name: /^archive/i }));
  expect((await screen.findByRole("alert")).textContent).toMatch(/already pending/);
});

it("shows the flag's history from the audit log, newest first, and refreshes it after a change", async () => {
  const f = aFlag({ values: { staging: false, prod: false }, revisions: { staging: 2, prod: 1 } });
  const created = anEvent({ action: "flag.created", created_at: "2026-12-20T09:00:00Z", after: { key: f.key, type: "boolean", value: false } });
  const flipped = anEvent({
    action: "flag.value.updated", environment: "staging", before: false, after: true, created_at: "2026-12-21T09:00:00Z",
    actor: { type: "user", id: null, display: "dana@example.com" },
  });
  const flippedBack = anEvent({ action: "flag.value.updated", environment: "staging", before: true, after: false, created_at: "2026-12-22T09:00:00Z" });
  const override = anEvent({ action: "flag.value.updated", environment: "prod", before: false, after: true, emergency: true, reason: "Incident 42" });
  const s = flagPage(f, {
    "GET /api/v1/audit": [
      () => json(200, "AuditEventPage", { items: [override, flippedBack, flipped, created], next_cursor: null }),
      () => json(200, "AuditEventPage", { items: [anEvent({ action: "flag.value.updated", environment: "staging", before: false, after: true }), override, flippedBack, flipped, created], next_cursor: null }),
    ],
    "PUT /api/v1/projects/:project/flags/:flag/values/:env": ({ body }) => valueOf(f, "staging", body.value, 3),
  });

  const history = await screen.findByRole("list", { name: /history/i });
  await within(history).findByText(/created the flag/i);
  const lines = () => within(history).getAllByRole("listitem").map((li) => li.textContent);
  expect(lines()[0]).toMatch(/admin@example\.com.*changed Production from Off to On.*emergency: Incident 42/i);
  expect(lines()[2]).toMatch(/dana@example\.com.*changed Staging from Off to On/);
  expect(lines()).toHaveLength(4);
  expect(s.callsTo("GET /api/v1/audit")[0]!.query.get("project")).toBe("shop");
  expect(s.callsTo("GET /api/v1/audit")[0]!.query.get("flag")).toBe(f.key);

  const c = await card("Staging");
  await userEvent.click(within(c).getByRole("switch"));
  await userEvent.click(within(c).getByRole("button", { name: /save/i }));
  await within(c).findByText(/saved/i);
  await waitFor(() => expect(lines()).toHaveLength(5));
});

it("shows an earlier flag's history by its own values and marks it as earlier", async () => {
  const f = aFlag({ key: "limit", type: "boolean", values: { staging: true, prod: true }, revisions: { staging: 1, prod: 1 } });
  const old = "0190c3c0-0000-7000-8000-00000000eeee";
  flagPage(f, {
    "GET /api/v1/audit": () =>
      json(200, "AuditEventPage", {
        items: [
          anEvent({ action: "flag.created", target: { type: "flag", id: f.id } }),
          anEvent({ action: "flag.deleted", target: { type: "flag", id: old } }),
          anEvent({ action: "flag.value.updated", environment: "staging", before: 5, after: 10, target: { type: "flag", id: old } }),
        ],
        next_cursor: null,
      }),
  });

  const history = await screen.findByRole("list", { name: /history/i });
  const lines = within(history).getAllByRole("listitem").map((li) => li.textContent);
  expect(lines[0]).not.toMatch(/earlier flag/i);
  expect(lines[1]).toMatch(/deleted the flag.*earlier flag with this key/i);
  expect(lines[2]).toMatch(/changed Staging from 5 to 10.*earlier flag with this key/i);
});

it("accepts only JSON number syntax for a number value", async () => {
  const limit = aFlag({ key: "limit", type: "number", values: { staging: 50, prod: 50 }, revisions: { staging: 1, prod: 1 } });
  flagPage(limit);

  const c = await card("Staging");
  const box = within(c).getByRole("textbox", { name: /value/i });
  for (const bad of ["0x1F", "1_000", " ", "1e", "+5"]) {
    await userEvent.clear(box);
    await userEvent.type(box, bad);
    expect((within(c).getByRole("button", { name: /save/i }) as HTMLButtonElement).disabled, bad).toBe(true);
  }
  for (const good of ["-2.5", "1e3", "0"]) {
    await userEvent.clear(box);
    await userEvent.type(box, good);
    expect((within(c).getByRole("button", { name: /save/i }) as HTMLButtonElement).disabled, good).toBe(false);
  }
});

it("shows when the flag was last evaluated and its daily usage", async () => {
  const last = "2026-12-24T09:30:00Z";
  const f = aFlag({ last_evaluated_at: last });
  const s = flagPage(f, {
    "GET /api/v1/projects/:project/flags/:flag/usage": () =>
      json(200, "FlagUsage", {
        from: "2026-11-25", to: "2026-12-24", last_evaluated_at: last,
        daily: [
          { day: "2026-12-22", environment: "staging", evaluations: 40 },
          { day: "2026-12-24", environment: "staging", evaluations: 1200 },
          { day: "2026-12-24", environment: "prod", evaluations: 640 },
        ],
      }),
  });

  const usage = await screen.findByRole("region", { name: "Usage" });
  expect(within(usage).getByText(/last evaluated/i).querySelector("time")?.getAttribute("dateTime")).toBe(last);
  const day = await within(usage).findByLabelText(/Dec 24: 1,840 evaluations/);
  expect(s.callsTo("GET /api/v1/projects/:project/flags/:flag/usage")[0]!.query.get("days")).toBe("30");

  // Hovering a day, or focusing it, shows its total split by environment.
  await userEvent.hover(day);
  const tip = within(usage).getByRole("tooltip");
  expect(tip.textContent).toContain("1,840 evaluations");
  expect(tip.textContent).toContain("1,200 Staging");
  expect(tip.textContent).toContain("640 Production");
  await userEvent.unhover(day);
  expect(within(usage).queryByRole("tooltip")).toBeNull();
  fireEvent.focus(within(usage).getByLabelText(/Dec 22: 40 evaluations/));
  expect(within(usage).getByRole("tooltip").textContent).toContain("40 evaluations");

  // The table view holds every number too, by day and environment.
  const table = within(usage).getByRole("table", { name: "Daily evaluations", hidden: true });
  const cells = within(table).getAllByRole("row", { hidden: true }).map((r) => r.textContent);
  expect(cells).toEqual(["DayStagingProductionTotal", "Dec 2240040", "Dec 241,2006401,840"]);
});

it("says when nothing has been evaluated", async () => {
  flagPage(aFlag({ created_at: new Date().toISOString() }));

  const usage = await screen.findByRole("region", { name: "Usage" });
  expect(within(usage).getByText(/never evaluated/i)).toBeTruthy();
  expect(await within(usage).findByText(/no evaluations reported in the last 30 days/i)).toBeTruthy();
  expect(screen.queryByText("Stale")).toBeNull(); // a new flag isn't stale
});

it("marks a flag stale after 30 days without evaluations", async () => {
  const longAgo = new Date(Date.now() - 45 * 24 * 3600 * 1000).toISOString();
  flagPage(aFlag({ created_at: longAgo, last_evaluated_at: longAgo }));

  await screen.findByRole("heading", { name: "new-checkout" });
  expect(screen.getByText("Stale").getAttribute("title")).toMatch(/30 days/);
});

const aRequest = (f: Flag, o: Record<string, unknown> = {}) => ({
  id: "0190c3c0-0000-7000-8000-0000000000ca", kind: "set_value" as const, project: "shop", flag: f.key, environment: "prod" as string | null,
  status: "pending" as const, comment: "", base_revision: 7, base_value: false, proposed_value: true, required_approvals: 2,
  requested_by: { id: "0190c3c0-0000-7000-8000-0000000000cb", email: "dana@example.com" },
  reviews: [] as never[], created_at: T, expires_at: "2027-01-07T11:00:00Z", applied_at: null, applied_by: null, ...o,
});

it("lists the flag's pending requests by environment, linking to each", async () => {
  const f = aFlag({ values: { staging: false, prod: false }, revisions: { staging: 1, prod: 7 } });
  const other = aFlag({ key: "other" });
  flagPage(f, {
    "GET /api/v1/change-requests": ({ query }) =>
      query.get("project") === "shop" && query.get("status") === "pending"
        ? json(200, "ChangeRequestPage", {
            items: [aRequest(f), aRequest(other, { id: "0190c3c0-0000-7000-8000-0000000000cc" }),
              aRequest(f, { id: "0190c3c0-0000-7000-8000-0000000000cd", kind: "archive", environment: null, base_revision: null, base_value: { archived: false }, proposed_value: { archived: true } })],
            next_cursor: null,
          })
        : problem(400, "unexpected query"),
  });

  const pending = within(await card("Production")).getByRole("region", { name: "Pending changes" });
  expect(pending.textContent).toMatch(/1 pending change.*Off → On.*dana@example.com, 0 of 2 approvals/);
  expect(within(pending).getByRole("link").getAttribute("href")).toBe("/changes/0190c3c0-0000-7000-8000-0000000000ca");
  expect(within(await card("Staging")).queryByRole("region", { name: "Pending changes" })).toBeNull();
  // The archive request covers the whole flag, so it shows by the lifecycle buttons.
  const all = screen.getAllByRole("region", { name: "Pending changes" });
  expect(all.some((r) => /Archive the flag/.test(r.textContent ?? ""))).toBe(true);
});

it("lets an admin override a protected value in an emergency, with a reason", async () => {
  const f = aFlag({ values: { staging: false, prod: false }, revisions: { staging: 1, prod: 7 } });
  const s = flagPage(f, {
    "PUT /api/v1/projects/:project/flags/:flag/values/:env": ({ body }) => valueOf(f, "prod", body.value, 8),
  });

  const c = await card("Production");
  expect(within(c).getByRole("button", { name: "Emergency override…" })).toHaveProperty("disabled", true); // nothing to change yet
  await userEvent.click(within(c).getByRole("switch"));
  await userEvent.click(within(c).getByRole("button", { name: "Emergency override…" }));

  const dialog = within(c).getByRole("dialog", { name: "Emergency override in Production" });
  expect(dialog.textContent).toMatch(/Set new-checkout to On in Production now, without approval\?/);
  expect(dialog.textContent).toMatch(/recorded as an emergency/);
  const go = within(dialog).getByRole("button", { name: "Override now" });
  expect(go).toHaveProperty("disabled", true); // the reason is required
  await userEvent.type(within(dialog).getByLabelText(/reason/i), "   ");
  expect(go).toHaveProperty("disabled", true);
  await userEvent.type(within(dialog).getByLabelText(/reason/i), "checkout is down");
  await userEvent.click(go);

  expect((await within(c).findByRole("status")).textContent).toMatch(/Overridden/);
  expect(within(c).queryByRole("dialog")).toBeNull();
  expect(puts(s)[0]).toMatchObject({
    params: { env: "prod" },
    query: expect.any(URLSearchParams),
    body: { value: true, expected_revision: 7, reason: "checkout is down" },
  });
  expect(puts(s)[0]!.query.get("emergency")).toBe("true");
  expect((within(c).getByRole("switch") as HTMLInputElement).checked).toBe(true);
});

it("offers the emergency override to admins only, and only where protected", async () => {
  const f = aFlag({ values: { staging: false, prod: false }, revisions: { staging: 1, prod: 7 } });
  flagPage(f);
  expect(within(await card("Staging")).queryByRole("button", { name: /emergency/i })).toBeNull();
  cleanup();

  const s = scripted({
    ...signedIn(member),
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", shop),
    "GET /api/v1/projects/:project/flags/:flag": () => json(200, "Flag", f),
    "GET /api/v1/audit": () => json(200, "AuditEventPage", { items: [], next_cursor: null }),
    "GET /api/v1/projects/:project/flags/:flag/usage": () => json(200, "FlagUsage", noUsage),
    "GET /api/v1/change-requests": () => json(200, "ChangeRequestPage", { items: [], next_cursor: null }),
  });
  renderApp(s.api, `/projects/shop/flags/${f.key}`);
  const c = await card("Production");
  expect(within(c).getByRole("button", { name: /request change/i })).toBeTruthy();
  expect(within(c).queryByRole("button", { name: /emergency/i })).toBeNull();
});
