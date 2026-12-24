import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it } from "vitest";
import { admin, json, member, problem, renderApp, scripted, signedIn, type User } from "../test/scripted";

afterEach(cleanup);
let clipboard: string[];
beforeEach(() => {
  clipboard = [];
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText: async (t: string) => void clipboard.push(t) },
  });
});

const dana: User = { ...member, id: "0190c3c0-0000-7000-8000-0000000000d1", email: "dana@example.com" };
const LINK = { url: "http://toggler.test/set-password#token=abc", expires_at: "2026-12-31T10:00:00Z" };
const page = (items: User[]) => json(200, "UserPage", { items, next_cursor: null });

function usersPage(routes: Parameters<typeof scripted>[0] = {}, users: User[] = [admin, dana]) {
  const s = scripted({ ...signedIn(admin), "GET /api/v1/users": () => page(users), ...routes });
  renderApp(s.api, "/users");
  return s;
}

const row = async (email: string) => {
  const table = await screen.findByRole("table", { name: "Users" });
  return within(table).getByText(email).closest("tr") as HTMLElement;
};

it("lists users, with no role or disable controls on your own row", async () => {
  const s = usersPage();

  const mine = await row("admin@example.com");
  expect(within(mine).getByText("you")).toBeTruthy();
  expect(within(mine).queryByRole("combobox")).toBeNull();
  expect(within(mine).queryByRole("button")).toBeNull();
  const theirs = await row("dana@example.com");
  expect((within(theirs).getByRole("combobox", { name: "Role of dana@example.com" }) as HTMLSelectElement).value).toBe("member");
  expect(s.unexpected).toEqual([]);
});

it("adds a user and shows their password link once", async () => {
  const eve: User = { ...member, id: "0190c3c0-0000-7000-8000-0000000000e1", email: "eve@example.com", role: "admin" };
  const s = usersPage({ "POST /api/v1/users": () => json(201, "NewUser", { ...eve, password_link: LINK }) });

  const form = await screen.findByRole("form", { name: "Add a user" });
  await userEvent.type(within(form).getByLabelText("Email"), "eve@example.com");
  await userEvent.selectOptions(within(form).getByLabelText("Role"), "admin");
  await userEvent.click(within(form).getByRole("button", { name: "Add user" }));

  const panel = await screen.findByRole("region", { name: "Password link for eve@example.com" });
  expect((within(panel).getByRole("textbox", { name: "Password link" }) as HTMLInputElement).value).toBe(LINK.url);
  expect(s.callsTo("POST /api/v1/users")[0]!.body).toEqual({ email: "eve@example.com", role: "admin" });
  // In the list, in email order.
  const emails = within(screen.getByRole("table", { name: "Users" })).getAllByRole("row").slice(1).map((r) => (r as HTMLTableRowElement).cells[0]!.firstChild!.textContent);
  expect(emails).toEqual(["admin@example.com", "dana@example.com", "eve@example.com"]);
  await userEvent.click(within(panel).getByRole("button", { name: "Copy link" }));
  await waitFor(() => expect(clipboard).toEqual([LINK.url]));
  await userEvent.click(within(panel).getByRole("button", { name: "I've stored it" }));
  expect(screen.queryByDisplayValue(LINK.url)).toBeNull();
});

it("changes a role, and shows why when the server refuses", async () => {
  const s = usersPage({
    "PATCH /api/v1/users/:id": [
      ({ body }) => json(200, "User", { ...dana, ...body }),
      () => problem(409, "the last enabled admin can't be demoted"),
    ],
  });

  const select = within(await row("dana@example.com")).getByRole("combobox", { name: "Role of dana@example.com" });
  await userEvent.selectOptions(select, "admin");
  await waitFor(() => expect((select as HTMLSelectElement).value).toBe("admin"));
  expect(s.callsTo("PATCH /api/v1/users/:id")[0]).toMatchObject({ params: { id: dana.id }, body: { role: "admin" } });

  await userEvent.selectOptions(select, "member");
  expect(await screen.findByText(/can't be demoted/)).toBeTruthy();
  expect((select as HTMLSelectElement).value).toBe("admin");
});

it("disables and enables a user", async () => {
  const s = usersPage({
    "PATCH /api/v1/users/:id": ({ body }) => json(200, "User", { ...dana, disabled_at: body.disabled ? "2026-12-24T11:00:00Z" : null }),
  });

  await userEvent.click(within(await row("dana@example.com")).getByRole("button", { name: "Disable dana@example.com" }));
  expect(within(await row("dana@example.com")).getByText("disabled")).toBeTruthy();
  await userEvent.click(within(await row("dana@example.com")).getByRole("button", { name: "Enable dana@example.com" }));
  await waitFor(async () => expect(within(await row("dana@example.com")).queryByText("disabled")).toBeNull());
  expect(s.callsTo("PATCH /api/v1/users/:id").map((c) => c.body)).toEqual([{ disabled: true }, { disabled: false }]);
});

it("resets a password only after confirming, then shows the new link", async () => {
  const s = usersPage({ "POST /api/v1/users/:id/reset-password": () => Response.json({ password_link: LINK }) });
  const resets = () => s.callsTo("POST /api/v1/users/:id/reset-password");

  await userEvent.click(within(await row("dana@example.com")).getByRole("button", { name: "Reset password of dana@example.com" }));
  const confirm = screen.getByRole("group", { name: /confirm resetting the password of dana/i });
  expect(confirm.textContent).toMatch(/signed out at once/);
  await userEvent.click(within(confirm).getByRole("button", { name: "Cancel" }));
  expect(resets()).toHaveLength(0);

  await userEvent.click(within(await row("dana@example.com")).getByRole("button", { name: "Reset password of dana@example.com" }));
  await userEvent.click(screen.getByRole("button", { name: "Yes, reset" }));
  const panel = await screen.findByRole("region", { name: "Password link for dana@example.com" });
  expect((within(panel).getByRole("textbox") as HTMLInputElement).value).toBe(LINK.url);
  expect(resets()[0]!.params.id).toBe(dana.id);
});

it("is linked in the header for admins only", async () => {
  usersPage();
  expect((await screen.findByRole("link", { name: "Users" })).getAttribute("href")).toBe("/users");
  cleanup();

  const s = scripted({ ...signedIn(member), "GET /api/v1/projects": () => json(200, "ProjectPage", { items: [], next_cursor: null }) });
  renderApp(s.api, "/projects");
  await screen.findByRole("link", { name: "API tokens" });
  expect(screen.queryByRole("link", { name: "Users" })).toBeNull();
});

it("tells a member who opens the page that it is for admins", async () => {
  const s = scripted({ ...signedIn(member) });
  renderApp(s.api, "/users");
  expect(await screen.findByText("Only admins can manage users.")).toBeTruthy();
  expect(s.unexpected).toEqual([]);
});
