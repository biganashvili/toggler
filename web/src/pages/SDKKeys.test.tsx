import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it } from "vitest";
import type { components } from "../api/schema";
import { snippet } from "../components/snippets";
import { anEnv, aProject, json, member, noContent, problem, renderApp, scripted, signedIn } from "../test/scripted";

type SDKKey = components["schemas"]["SDKKey"];

afterEach(cleanup);
let clipboard: string[];
beforeEach(() => {
  clipboard = [];
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText: async (t: string) => void clipboard.push(t) },
  });
});

const prod = anEnv({ key: "prod", name: "Production", sort_order: 2 });
const staging = anEnv({ key: "staging", name: "Staging", sort_order: 1 });
const shop = { ...aProject(), environments: [prod, staging] };
const T = "2026-12-24T10:00:00Z";
const aKey = (o: Partial<SDKKey> = {}): SDKKey => ({
  id: "0190c3c0-0000-7000-8000-0000000000aa", prefix: "ffs_ab12", created_at: T, expires_at: null, revoked_at: null, status: "active", ...o,
});
const NEW = "ffs_NewKeyNewKeyNewKeyNewKeyNewKeyNewKeyNew";

/** The SDK keys page with keys per environment, as each successive GET answers. */
function keysPage(keys: Record<string, SDKKey[][]>, routes: Parameters<typeof scripted>[0] = {}, user = signedIn()) {
  const answers = Object.fromEntries(Object.entries(keys).map(([env, lists]) => [env, [...lists]]));
  const s = scripted({
    ...user,
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", shop),
    "GET /api/v1/projects/:project/environments/:env/sdk-keys": ({ params }) => {
      const lists = answers[params.env ?? ""] ?? [[]];
      const items = lists.length > 1 ? lists.shift()! : lists[0]!;
      return new Response(JSON.stringify({ items }), { status: 200, headers: { "Content-Type": "application/json" } });
    },
    ...routes,
  });
  renderApp(s.api, "/projects/shop/sdk-keys");
  return s;
}

const section = async (name: string) => (await screen.findByRole("region", { name })) as HTMLElement;

it("lists each environment's keys by prefix, in environment order", async () => {
  const s = keysPage({
    prod: [[aKey(), aKey({ id: "0190c3c0-0000-7000-8000-0000000000bb", prefix: "ffs_old1", status: "revoked", revoked_at: T })]],
  });

  const p = await section("Production");
  await within(p).findByText("ffs_ab12…");
  const rows = within(within(p).getByRole("table")).getAllByRole("row").slice(1);
  expect(rows.map((r) => within(r).getAllByRole("cell")[2]!.textContent)).toEqual(["Active", expect.stringMatching(/^Revoked /)]);
  // A revoked key has no actions.
  expect(within(rows[1]!).queryByRole("button")).toBeNull();
  expect(within(await section("Staging")).getByText("No keys yet.")).toBeTruthy();
  const regions = screen.getAllByRole("region").map((r) => r.getAttribute("aria-label"));
  expect(regions.slice(0, 2)).toEqual(["Staging", "Production"]);
  expect(s.unexpected).toEqual([]);
});

it("shows a new key once, with copy buttons", async () => {
  const s = keysPage(
    { prod: [[], [aKey()]] },
    { "POST /api/v1/projects/:project/environments/:env/sdk-keys": () => json(201, "CreatedSDKKey", { id: aKey().id, prefix: "ffs_ab12", key: NEW, created_at: T }) },
  );

  const p = await section("Production");
  await within(p).findByText("No keys yet.");
  await userEvent.click(within(p).getByRole("button", { name: "Create key" }));

  const issued = await within(p).findByRole("region", { name: "New SDK key" });
  expect((within(issued).getByRole("textbox", { name: "SDK key" }) as HTMLInputElement).value).toBe(NEW);
  expect(issued.textContent).toMatch(/shown only once/);
  await within(p).findByText("ffs_ab12…"); // the list reloaded
  await userEvent.click(within(issued).getByRole("button", { name: "Copy key" }));
  await userEvent.click(within(issued).getByRole("button", { name: "Copy as export line" }));
  await waitFor(() => expect(clipboard).toEqual([NEW, `export TOGGLER_SDK_KEY=${NEW}`]));
  expect(s.callsTo("POST /api/v1/projects/:project/environments/:env/sdk-keys")[0]!.params.env).toBe("prod");

  await userEvent.click(within(issued).getByRole("button", { name: "I've stored it" }));
  expect(within(p).queryByRole("region", { name: "New SDK key" })).toBeNull();
  expect(screen.queryByDisplayValue(NEW)).toBeNull(); // gone for good
});

it("rotates a key with the chosen changeover and shows the new key", async () => {
  const expiring = aKey({ status: "expiring", expires_at: "2026-12-24T11:00:00Z" });
  const s = keysPage(
    { prod: [[aKey()], [aKey({ id: "0190c3c0-0000-7000-8000-0000000000cc", prefix: "ffs_new1" }), expiring]] },
    {
      "POST /api/v1/projects/:project/environments/:env/sdk-keys/:id/rotate": () =>
        json(201, "RotatedSDKKey", { id: "0190c3c0-0000-7000-8000-0000000000cc", prefix: "ffs_new1", key: NEW, created_at: T, replaced: expiring }),
    },
  );

  const p = await section("Production");
  await within(p).findByText("ffs_ab12…");
  await userEvent.selectOptions(within(p).getByRole("combobox", { name: /changeover for ffs_ab12/i }), "Old key works for 1 hour");
  await userEvent.click(within(p).getByRole("button", { name: "Rotate ffs_ab12" }));

  expect((await within(p).findByRole("textbox", { name: "SDK key" }) as HTMLInputElement).value).toBe(NEW);
  await within(p).findByText(/^Works until /);
  const call = s.callsTo("POST /api/v1/projects/:project/environments/:env/sdk-keys/:id/rotate")[0]!;
  expect(call.params).toMatchObject({ env: "prod", id: aKey().id });
  expect(call.body).toEqual({ expires_in: 3600 });
});

it("defaults rotation to a 24-hour changeover", async () => {
  const s = keysPage(
    { prod: [[aKey()]] },
    { "POST /api/v1/projects/:project/environments/:env/sdk-keys/:id/rotate": () => problem(409, "SDK key ffs_ab12 is expired; create a new key instead") },
  );

  const p = await section("Production");
  await userEvent.click(await within(p).findByRole("button", { name: "Rotate ffs_ab12" }));

  expect(await within(p).findByText(/is expired; create a new key instead/)).toBeTruthy();
  expect(s.callsTo("POST /api/v1/projects/:project/environments/:env/sdk-keys/:id/rotate")[0]!.body).toEqual({ expires_in: 86400 });
});

it("revokes a key only after confirming", async () => {
  const s = keysPage(
    { prod: [[aKey()], [aKey({ status: "revoked", revoked_at: T })]] },
    { "DELETE /api/v1/projects/:project/environments/:env/sdk-keys/:id": () => noContent() },
  );
  const deletes = () => s.callsTo("DELETE /api/v1/projects/:project/environments/:env/sdk-keys/:id");

  const p = await section("Production");
  await userEvent.click(await within(p).findByRole("button", { name: "Revoke ffs_ab12" }));
  const confirm = within(p).getByRole("group", { name: /confirm revoking ffs_ab12/i });
  expect(confirm.textContent).toMatch(/401 at once/);
  await userEvent.click(within(confirm).getByRole("button", { name: "Cancel" }));
  expect(deletes()).toHaveLength(0);

  await userEvent.click(within(p).getByRole("button", { name: "Revoke ffs_ab12" }));
  await userEvent.click(within(p).getByRole("button", { name: "Yes, revoke" }));
  await within(p).findByText(/^Revoked /);
  expect(deletes()[0]!.params.id).toBe(aKey().id);
});

it("offers snippets for Go, Node, Java and OFREP that read the key from the environment", async () => {
  keysPage({ prod: [[aKey()]] });

  const p = await section("Production");
  await userEvent.click(within(p).getByText("Use a key in code"));
  for (const lang of ["Go", "Node", "Java", "OFREP"]) {
    await userEvent.click(within(p).getByRole("tab", { name: lang }));
    const code = within(p).getByRole("tabpanel", { name: `${lang} snippet` }).textContent!;
    expect(code).toContain(window.location.origin);
    expect(code).toContain("TOGGLER_SDK_KEY");
  }
  await userEvent.click(within(p).getByRole("button", { name: "Copy snippet" }));
  await waitFor(() => expect(clipboard[0]).toContain("/ofrep/v1/evaluate/flags/new-checkout"));
});

it("writes snippets that use each language's provider", () => {
  const url = "https://flags.example.com";
  expect(snippet("Go", url, "f")).toContain('toggler.New(toggler.Options{\n\tBaseURL: "https://flags.example.com"');
  expect(snippet("Node", url, "f")).toContain('new TogglerProvider({\n  baseUrl: "https://flags.example.com"');
  expect(snippet("Node", url, "f")).toContain("process.env.TOGGLER_SDK_KEY");
  expect(snippet("Java", url, "f")).toContain('TogglerOptions.builder("https://flags.example.com", System.getenv("TOGGLER_SDK_KEY"))');
  expect(snippet("OFREP", url, "f")).toContain('curl -X POST "https://flags.example.com/ofrep/v1/evaluate/flags/f"');
});

it("is an admin tab: members don't see it", async () => {
  const s = scripted({
    ...signedIn(member),
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", shop),
    "GET /api/v1/projects/:project/flags": () => json(200, "FlagPage", { items: [], next_cursor: null }),
  });
  renderApp(s.api, "/projects/shop");

  await screen.findByRole("link", { name: "Environments" });
  expect(screen.queryByRole("link", { name: "SDK keys" })).toBeNull();
});

it("is linked from the project tabs for admins", async () => {
  keysPage({});
  expect((await screen.findByRole("link", { name: "SDK keys" })).getAttribute("href")).toBe("/projects/shop/sdk-keys");
});
