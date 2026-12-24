import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { aFlag, anEnv, aProject, json, problem, renderApp, scripted, signedIn, type Flag } from "../test/scripted";

afterEach(cleanup);

const shop = {
  ...aProject(),
  // Listed out of order: the page orders columns by sort_order.
  environments: [anEnv({ key: "prod", name: "Production", sort_order: 2 }), anEnv({ key: "staging", name: "Staging", sort_order: 1 })],
};
const flags = (items: Flag[], next: string | null = null) => json(200, "FlagPage", { items, next_cursor: next });
const checkout = aFlag({ key: "new-checkout", name: "New checkout", values: { staging: true, prod: false }, revisions: { staging: 2, prod: 1 } });
const banner = aFlag({ key: "banner", name: "Banner", type: "string", values: { staging: "Hi", prod: "Hello" } });
const limits = aFlag({ key: "limits", name: "Limits", type: "object", values: { staging: { seats: 5 }, prod: { seats: 10 } } });

function routes(list: (q: URLSearchParams) => Response | Promise<Response>) {
  return scripted({
    ...signedIn(),
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", shop),
    "GET /api/v1/projects/:project/flags": ({ query }) => list(query),
    "POST /api/v1/projects/:project/flags": ({ body }) =>
      json(201, "Flag", aFlag({ key: body.key, name: body.name ?? body.key, type: body.type, values: { staging: body.value, prod: body.value } })),
  });
}

function rows() {
  const table = screen.getByRole("table", { name: /flags/i });
  return within(table).getAllByRole("row").map((r) => [...within(r).queryAllByRole("columnheader"), ...within(r).queryAllByRole("cell")].map((c) => c.textContent));
}

it("lists flags with a value column per environment, in environment order", async () => {
  const s = routes(() => flags([banner, limits, checkout]));
  renderApp(s.api, "/projects/shop");

  await screen.findByRole("link", { name: "banner" });
  expect(rows()).toEqual([
    ["Flag", "Staging", "Production"],
    ["bannerBanner", "Hi", "Hello"],
    ["limitsLimits", '{"seats":5}', '{"seats":10}'],
    ["new-checkoutNew checkout", "On", "Off"],
  ]);
  expect(screen.getByRole("link", { name: "new-checkout" }).getAttribute("href")).toBe("/projects/shop/flags/new-checkout");
  expect(s.unexpected).toEqual([]);
});

it("searches by key or name on the server", async () => {
  const s = routes((q) => (q.get("search") === "check" ? flags([checkout]) : flags([banner, checkout])));
  renderApp(s.api, "/projects/shop");

  await screen.findByRole("link", { name: "banner" });
  await userEvent.type(screen.getByRole("searchbox", { name: /search/i }), "check");

  await screen.findByRole("link", { name: "new-checkout" });
  expect(screen.queryByRole("link", { name: "banner" })).toBeNull();
  expect(s.callsTo("GET /api/v1/projects/:project/flags").at(-1)!.query.get("search")).toBe("check");
});

it("shows the latest search's answer even when an earlier one arrives last", async () => {
  const later = (ms: number, r: Response) => new Promise<Response>((done) => setTimeout(() => done(r), ms));
  const s = routes((q) =>
    q.get("search") === "c" ? later(100, flags([banner, checkout])) : flags(q.get("search") ? [checkout] : [banner, checkout]),
  );
  renderApp(s.api, "/projects/shop");

  await screen.findByRole("link", { name: "banner" });
  await userEvent.type(screen.getByRole("searchbox", { name: /search/i }), "ch");
  await screen.findByRole("link", { name: "new-checkout" });
  await new Promise((r) => setTimeout(r, 150)); // the answer for "c" has landed by now

  expect(screen.queryByRole("link", { name: "banner" })).toBeNull();
});

it("shows archived flags instead when asked", async () => {
  const old = aFlag({ key: "old-promo", archived_at: "2026-12-20T10:00:00Z" });
  const s = routes((q) => (q.get("archived") === "true" ? flags([old]) : flags([checkout])));
  renderApp(s.api, "/projects/shop");

  await screen.findByRole("link", { name: "new-checkout" });
  await userEvent.click(screen.getByRole("checkbox", { name: /archived/i }));

  await screen.findByRole("link", { name: "old-promo" });
  expect(screen.queryByRole("link", { name: "new-checkout" })).toBeNull();
});

it("loads more flags a page at a time", async () => {
  const s = routes((q) => (q.get("cursor") === "c1" ? flags([checkout]) : flags([banner], "c1")));
  renderApp(s.api, "/projects/shop");

  await screen.findByRole("link", { name: "banner" });
  await userEvent.click(screen.getByRole("button", { name: /load more/i }));
  await screen.findByRole("link", { name: "new-checkout" });
});

it("creates a flag of any type with its initial value for every environment", async () => {
  const s = routes(() => flags([]));
  renderApp(s.api, "/projects/shop");

  await screen.findByText(/no flags/i);
  await userEvent.type(screen.getByLabelText(/^key/i), "max-upload");
  await userEvent.selectOptions(screen.getByLabelText(/^type/i), "number");
  await userEvent.type(screen.getByLabelText(/initial value/i), "50");
  await userEvent.click(screen.getByRole("button", { name: /create flag/i }));

  await screen.findByRole("link", { name: "max-upload" });
  expect(s.callsTo("POST /api/v1/projects/:project/flags")[0]!.body).toEqual({ key: "max-upload", type: "number", value: 50 });
});

it("won't create a flag whose initial value doesn't fit its type", async () => {
  const s = routes(() => flags([]));
  renderApp(s.api, "/projects/shop");

  await screen.findByText(/no flags/i);
  await userEvent.type(screen.getByLabelText(/^key/i), "limits");
  await userEvent.selectOptions(screen.getByLabelText(/^type/i), "object");
  await userEvent.type(screen.getByLabelText(/initial value/i), "[[1, 2]");
  await userEvent.click(screen.getByRole("button", { name: /create flag/i }));

  expect((await screen.findByRole("alert")).textContent).toMatch(/JSON object/i);
  expect(s.callsTo("POST /api/v1/projects/:project/flags")).toEqual([]);
});

it("shows why the server refused a new flag", async () => {
  const s = scripted({
    ...signedIn(),
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", shop),
    "GET /api/v1/projects/:project/flags": () => flags([]),
    "POST /api/v1/projects/:project/flags": () => problem(409, 'a flag with key "banner" already exists'),
  });
  renderApp(s.api, "/projects/shop");

  await screen.findByText(/no flags/i);
  await userEvent.type(screen.getByLabelText(/^key/i), "banner");
  await userEvent.selectOptions(screen.getByLabelText(/^type/i), "string");
  await userEvent.click(screen.getByRole("button", { name: /create flag/i }));

  expect((await screen.findByRole("alert")).textContent).toMatch(/already exists/);
});

it("explains that flags need an environment first", async () => {
  const s = scripted({
    ...signedIn(),
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", { ...aProject(), environments: [] }),
    "GET /api/v1/projects/:project/flags": () => flags([]),
  });
  renderApp(s.api, "/projects/shop");

  const link = await screen.findByRole("link", { name: /create an environment/i });
  expect(link.getAttribute("href")).toBe("/projects/shop/environments");
  expect(screen.queryByRole("button", { name: /create flag/i })).toBeNull();
});

const daysAgo = (n: number) => new Date(Date.now() - n * 24 * 3600 * 1000).toISOString();

it("marks flags with no evaluations for 30 days as stale", async () => {
  const used = aFlag({ key: "used", created_at: daysAgo(90), last_evaluated_at: daysAgo(2) });
  const forgotten = aFlag({ key: "forgotten", created_at: daysAgo(90), last_evaluated_at: daysAgo(40) });
  const never = aFlag({ key: "never", created_at: daysAgo(90) });
  const fresh = aFlag({ key: "fresh", created_at: daysAgo(1) });
  const s = routes(() => flags([forgotten, fresh, never, used]));
  renderApp(s.api, "/projects/shop");

  await screen.findByRole("link", { name: "used" });
  const staleKeys = rows().slice(1).filter((r) => r[0]!.includes("Stale")).map((r) => r[0]!.replace(/Stale.*/, ""));
  expect(staleKeys).toEqual(["forgotten", "never"]);
  expect(s.callsTo("GET /api/v1/projects/:project/flags")[0]!.query.has("stale")).toBe(false);
});

it("filters stale flags on the server with the chosen threshold", async () => {
  const forgotten = aFlag({ key: "forgotten", created_at: daysAgo(90), last_evaluated_at: daysAgo(40) });
  const used = aFlag({ key: "used", created_at: daysAgo(90), last_evaluated_at: daysAgo(2) });
  const s = routes((q) => {
    const stale = q.get("stale");
    if (stale === null) return flags([forgotten, used]);
    const days = Number(q.get("stale_days"));
    if (days > 90) return problem(400, "stale_days must be between 1 and 90 (USAGE_RETENTION_DAYS)");
    const isStale = (f: Flag) => Date.parse(f.last_evaluated_at!) < Date.now() - days * 24 * 3600 * 1000;
    return flags([forgotten, used].filter((f) => isStale(f) === (stale === "true")));
  });
  const list = () => s.callsTo("GET /api/v1/projects/:project/flags").at(-1)!.query;
  renderApp(s.api, "/projects/shop");

  await screen.findByRole("link", { name: "used" });
  await userEvent.selectOptions(screen.getByRole("combobox", { name: /usage/i }), "Stale only");
  await waitForGone("used");
  expect(list().get("stale")).toBe("true");
  expect(list().get("stale_days")).toBe("30");

  const threshold = screen.getByRole("spinbutton", { name: /stale after/i });
  await userEvent.clear(threshold); // an empty threshold keeps the last valid one
  expect(threshold.getAttribute("aria-invalid")).toBe("true");
  await userEvent.type(threshold, "45");
  await waitForGone("forgotten");
  expect(list().get("stale_days")).toBe("45");
  expect(screen.getByText("No flags match.")).toBeTruthy();

  await userEvent.selectOptions(screen.getByRole("combobox", { name: /usage/i }), "In use only");
  await screen.findByRole("link", { name: "forgotten" });
  expect(list().get("stale")).toBe("false");

  await userEvent.clear(threshold);
  await userEvent.type(threshold, "120");
  expect(await screen.findByText(/stale_days must be between 1 and 90/)).toBeTruthy();
  expect(s.unexpected).toEqual([]);
});

async function waitForGone(key: string) {
  await waitFor(() => expect(screen.queryByRole("link", { name: key })).toBeNull());
}
