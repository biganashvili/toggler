import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { aFlag, anEnv, aProject, admin, json, member, noLicense, problem, renderApp, scripted, signedIn, type User } from "../test/scripted";

afterEach(cleanup);

const role = {
  id: "0190c3c0-0000-7000-8000-0000000000f1", name: "Developer", users: 1,
  grants: [
    { project: "shop", environment: null, permissions: ["manage" as const] },
    { project: "shop", environment: "dev", permissions: ["edit" as const] },
  ],
};
const licensed = (access: "available" | "read_only" = "available", user: User = admin) => ({
  ...signedIn(user),
  "GET /api/v1/license": () =>
    json(200, "LicenseState", { ...noLicense(), features: noLicense().features.map((f) => (f.feature === "roles" ? { ...f, access } : f)) }),
  "GET /api/v1/roles": () => json(200, "CustomRoleList", { items: [role], default_role_id: null }),
  "GET /api/v1/projects": () => json(200, "ProjectPage", { items: [aProject()], next_cursor: null }),
});

it("creates a role from what it allows", async () => {
  const s = scripted({ ...licensed(), "POST /api/v1/roles": () => json(201, "CustomRoleDetail", role) });
  renderApp(s.api, "/roles");
  expect(await screen.findByText("Change values: dev of shop")).toBeTruthy();

  await userEvent.click(screen.getByRole("button", { name: "New role" }));
  const form = await screen.findByRole("form", { name: "New role" });
  await userEvent.type(within(form).getByLabelText("Role name"), "Reviewer");
  await within(form).findByRole("option", { name: "Shop" });
  await userEvent.selectOptions(within(form).getByLabelText("Project"), "shop");
  await userEvent.type(within(form).getByLabelText("Environment key"), "prod");
  await userEvent.click(within(form).getByLabelText("Change values")); // on by default
  await userEvent.click(within(form).getByLabelText("Review changes"));
  await userEvent.click(within(form).getByRole("button", { name: "Save role" }));

  expect(await screen.findByRole("button", { name: "New role" })).toBeTruthy();
  expect(s.callsTo("POST /api/v1/roles")[0]!.body).toEqual({ name: "Reviewer", grants: [{ project: "shop", environment: "prod", permissions: ["review"] }] });
  expect(s.unexpected).toEqual([]);
});

it("edits a role, and shows why one in use isn't deleted", async () => {
  const s = scripted({
    ...licensed(),
    "PUT /api/v1/roles/:id": () => json(200, "CustomRoleDetail", role),
    "DELETE /api/v1/roles/:id": () => problem(409, "users still have this role"),
  });
  renderApp(s.api, "/roles");
  await userEvent.click(await screen.findByRole("button", { name: "Edit Developer" }));
  await userEvent.click(screen.getByRole("button", { name: "Remove allow 2" }));
  await userEvent.click(screen.getByRole("button", { name: "Save role" }));
  await userEvent.click(await screen.findByRole("button", { name: "Delete Developer" }));
  expect(s.callsTo("PUT /api/v1/roles/:id")[0]!.body).toEqual({ name: "Developer", grants: [role.grants[0]] });
  await userEvent.click(screen.getByRole("button", { name: "Yes, delete" }));
  expect(await screen.findByText("users still have this role")).toBeTruthy();
});

it("sets the role new users get", async () => {
  const s = scripted({
    ...licensed(),
    "GET /api/v1/roles": [
      () => json(200, "CustomRoleList", { items: [role], default_role_id: null }),
      () => json(200, "CustomRoleList", { items: [role], default_role_id: role.id }),
      () => json(200, "CustomRoleList", { items: [role], default_role_id: null }),
    ],
    "PUT /api/v1/roles/default": () => json(200, "CustomRoleList", { items: [role], default_role_id: role.id }),
  });
  renderApp(s.api, "/roles");
  const select = async () => (await screen.findByLabelText("Role for new users")) as HTMLSelectElement;
  await userEvent.selectOptions(await select(), "Developer");
  await waitFor(async () => expect((await select()).value).toBe(role.id));
  await userEvent.selectOptions(await select(), "Member, without limits");
  await waitFor(async () => expect((await select()).value).toBe(""));
  expect(s.callsTo("PUT /api/v1/roles/default").map((c) => c.body)).toEqual([{ role_id: role.id }, { role_id: null }]);
  expect(s.unexpected).toEqual([]);
});

it("gives a user a custom role on the users page, and takes it away without a license", async () => {
  const dana: User = { ...member, email: "dana@example.com" };
  const limited: User = { ...dana, custom_role: role };
  const s = scripted({
    ...licensed(),
    "GET /api/v1/users": () => json(200, "UserPage", { items: [dana], next_cursor: null }),
    "PUT /api/v1/roles/:id/users/:user": () => json(200, "User", limited),
  });
  renderApp(s.api, "/users");
  const select = (await screen.findByRole("combobox", { name: "Role of dana@example.com" })) as HTMLSelectElement;
  await within(select).findByRole("option", { name: "Developer" });
  await userEvent.selectOptions(select, "Developer");
  expect(s.callsTo("PUT /api/v1/roles/:id/users/:user")[0]!.params).toEqual({ id: role.id, user: dana.id });
  expect(select.value).toBe(role.id);
  cleanup();

  const without = scripted({
    ...signedIn(),
    "GET /api/v1/users": () => json(200, "UserPage", { items: [limited], next_cursor: null }),
    "PATCH /api/v1/users/:id": () => json(200, "User", dana),
  });
  renderApp(without.api, "/users");
  await userEvent.selectOptions(await screen.findByRole("combobox", { name: "Role of dana@example.com" }), "Member");
  expect(without.callsTo("PATCH /api/v1/users/:id")[0]!.body).toEqual({ role: "member" });
  expect(without.unexpected).toEqual([]);
});

it("hides from a limited user what their role would refuse", async () => {
  const limited: User = { ...member, custom_role: role };
  const flag = aFlag({ values: { dev: false, prod: false }, revisions: { dev: 1, prod: 1 } });
  const s = scripted({
    ...signedIn(limited),
    "GET /api/v1/projects/:project": () =>
      json(200, "ProjectDetail", { ...aProject(), environments: [anEnv({ key: "dev", name: "Dev" }), anEnv({ key: "prod", name: "Production", sort_order: 2 })] }),
    "GET /api/v1/projects/:project/flags/:flag": () => json(200, "Flag", flag),
    "GET /api/v1/projects/:project/flags/:flag/usage": () => problem(500, "not under test"),
    "GET /api/v1/change-requests": () => json(200, "ChangeRequestPage", { items: [], next_cursor: null }),
    "GET /api/v1/audit": () => json(200, "AuditEventPage", { items: [], next_cursor: null }),
  });
  renderApp(s.api, "/projects/shop/flags/new-checkout");
  const prod = await screen.findByRole("region", { name: "Production" });
  expect(within(prod).getByText(/role doesn't let you change/)).toBeTruthy();
  expect(within(screen.getByRole("region", { name: "Dev" })).queryByText(/role doesn't let you/)).toBeNull();
  expect(screen.queryByRole("button", { name: "Archive" })).toBeNull(); // it would change prod
});

it("points to the license while locked, is read-only once it expired, and is for admins", async () => {
  const locked = scripted(signedIn());
  renderApp(locked.api, "/roles");
  expect(await screen.findByRole("link", { name: "Install a license" })).toBeTruthy();
  expect(locked.unexpected).toEqual([]);
  cleanup();

  renderApp(scripted(licensed("read_only")).api, "/roles");
  expect(await screen.findByText(/roles stay in force/)).toBeTruthy();
  await screen.findByRole("heading", { name: "Developer" });
  expect(screen.queryByRole("button", { name: /role|developer/i })).toBeNull();
  cleanup();

  renderApp(scripted(licensed("available", member)).api, "/roles");
  expect(await screen.findByText(/only admins/i)).toBeTruthy();
});
