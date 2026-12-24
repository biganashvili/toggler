import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it } from "vitest";
import type { components } from "../api/schema";
import { json, member, noContent, problem, renderApp, scripted, signedIn } from "../test/scripted";

type APIToken = components["schemas"]["APIToken"];

afterEach(cleanup);
let clipboard: string[];
beforeEach(() => {
  clipboard = [];
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText: async (t: string) => void clipboard.push(t) },
  });
});

const T = "2026-12-24T10:00:00Z";
const aToken = (o: Partial<APIToken> = {}): APIToken => ({
  id: "0190c3c0-0000-7000-8000-0000000000f1", name: "CI deploys", prefix: "fft_ab12", created_at: T,
  last_used_at: null, expires_at: null, revoked_at: null, status: "active", ...o,
});
const NEW = "fft_NewTokenNewTokenNewTokenNewTokenNewToken";
const list = (items: APIToken[]) => Response.json({ items });

function tokensPage(lists: APIToken[][], routes: Parameters<typeof scripted>[0] = {}) {
  const s = scripted({ ...signedIn(member), "GET /api/v1/tokens": lists.map((l) => () => list(l)), ...routes });
  renderApp(s.api, "/tokens");
  return s;
}

const rows = async () => within(await screen.findByRole("table", { name: "API tokens" })).getAllByRole("row").slice(1);

it("lists your tokens with when each was last used and its state", async () => {
  const s = tokensPage([
    [
      aToken({ last_used_at: "2026-12-24T12:00:00Z", expires_at: "2027-03-24T10:00:00Z" }),
      aToken({ id: "0190c3c0-0000-7000-8000-0000000000f2", name: "laptop", prefix: "fft_cd34" }),
      aToken({ id: "0190c3c0-0000-7000-8000-0000000000f3", name: "old", status: "revoked", revoked_at: T }),
    ],
  ]);

  const [ci, laptop, old] = await rows();
  const cells = (r: HTMLElement) => [...(r as HTMLTableRowElement).cells].slice(0, 4).map((c) => c.textContent);
  expect(cells(ci!)).toEqual(["CI deploys", "fft_ab12…", new Date("2026-12-24T12:00:00Z").toLocaleString(), expect.stringMatching(/^Expires /)]);
  expect(cells(laptop!)).toEqual(["laptop", "fft_cd34…", "Never", "Never expires"]);
  expect(cells(old!)[3]).toMatch(/^Revoked /);
  expect(within(old!).queryByRole("button")).toBeNull();
  expect(s.unexpected).toEqual([]);
});

it("creates a token with the chosen expiry and shows it once", async () => {
  const s = tokensPage([[], [aToken()]], {
    "POST /api/v1/tokens": () => json(201, "CreatedAPIToken", { ...aToken(), token: NEW }),
  });

  expect(await screen.findByText("No tokens yet.")).toBeTruthy();
  const form = screen.getByRole("form", { name: "Create a token" });
  await userEvent.type(within(form).getByLabelText("Name"), "CI deploys");
  await userEvent.selectOptions(within(form).getByLabelText("Expires after"), "1 year");
  await userEvent.click(within(form).getByRole("button", { name: "Create token" }));

  const panel = await screen.findByRole("region", { name: "New API token" });
  expect((within(panel).getByRole("textbox", { name: "API token" }) as HTMLInputElement).value).toBe(NEW);
  expect(s.callsTo("POST /api/v1/tokens")[0]!.body).toEqual({ name: "CI deploys", expires_in: 365 * 86400 });
  await rows(); // the list reloaded
  await userEvent.click(within(panel).getByRole("button", { name: "Copy token" }));
  await userEvent.click(within(panel).getByRole("button", { name: "Copy as curl" }));
  await waitFor(() => expect(clipboard).toEqual([NEW, `curl -H "Authorization: Bearer ${NEW}" ${window.location.origin}/api/v1/me`]));
  await userEvent.click(within(panel).getByRole("button", { name: "I've stored it" }));
  expect(screen.queryByDisplayValue(NEW)).toBeNull();
});

it("creates a token that never expires", async () => {
  const s = tokensPage([[]], { "POST /api/v1/tokens": () => problem(422, "name: must be 1 to 100 characters") });

  const form = await screen.findByRole("form", { name: "Create a token" });
  await userEvent.type(within(form).getByLabelText("Name"), "x");
  await userEvent.selectOptions(within(form).getByLabelText("Expires after"), "Never");
  await userEvent.click(within(form).getByRole("button", { name: "Create token" }));

  expect(await within(form).findByText(/must be 1 to 100 characters/)).toBeTruthy();
  expect(s.callsTo("POST /api/v1/tokens")[0]!.body).toEqual({ name: "x", expires_in: null });
});

it("revokes a token only after confirming", async () => {
  const s = tokensPage([[aToken()], [aToken({ status: "revoked", revoked_at: T })]], {
    "DELETE /api/v1/tokens/:id": () => noContent(),
  });
  const deletes = () => s.callsTo("DELETE /api/v1/tokens/:id");

  const [ci] = await rows();
  await userEvent.click(within(ci!).getByRole("button", { name: "Revoke CI deploys" }));
  const confirm = screen.getByRole("group", { name: "Confirm revoking CI deploys" });
  expect(confirm.textContent).toMatch(/401 at once/);
  await userEvent.click(within(confirm).getByRole("button", { name: "Cancel" }));
  expect(deletes()).toHaveLength(0);

  await userEvent.click(within(ci!).getByRole("button", { name: "Revoke CI deploys" }));
  await userEvent.click(screen.getByRole("button", { name: "Yes, revoke" }));
  await screen.findByText(/^Revoked /);
  expect(deletes()[0]!.params.id).toBe(aToken().id);
});

it("is linked in the header", async () => {
  tokensPage([[]]);
  expect((await screen.findByRole("link", { name: "API tokens" })).getAttribute("href")).toBe("/tokens");
});
