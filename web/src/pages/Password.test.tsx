import { cleanup, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { member, noContent, problem, renderApp, scripted, signedIn } from "../test/scripted";

afterEach(cleanup);

const ROUTE = "POST /api/v1/me/password";

async function fill(current: string, password: string, confirm: string) {
  await userEvent.type(await screen.findByLabelText("Current password"), current);
  await userEvent.type(screen.getByLabelText(/^New password/), password);
  await userEvent.type(screen.getByLabelText("Confirm new password"), confirm);
  await userEvent.click(screen.getByRole("button", { name: "Change password" }));
}

it("lets anyone change their own password, from the menu", async () => {
  const s = scripted({ ...signedIn(member), "GET /api/v1/projects": () => problem(500, "not needed"), [ROUTE]: noContent });
  renderApp(s.api, "/projects");
  await userEvent.click(await screen.findByRole("link", { name: "Change password" }));

  await fill("old password 1", "new password 22", "new password 22");

  expect((await screen.findByRole("status")).textContent).toBe("Your password is changed.");
  expect(s.callsTo(ROUTE).map((c) => c.body)).toEqual([{ current_password: "old password 1", new_password: "new password 22" }]);
  expect(screen.getByLabelText<HTMLInputElement>("Current password").value).toBe("");
  expect(s.unexpected).toEqual([]);
});

it("shows why it was refused and stays logged in", async () => {
  const s = scripted({ ...signedIn(), [ROUTE]: () => problem(422, "current password is wrong") });
  renderApp(s.api, "/password");

  await fill("a wrong guess", "new password 22", "new password 22");

  expect((await screen.findByRole("alert")).textContent).toContain("current password is wrong");
  expect(screen.getByRole("heading", { name: "Change password" })).toBeTruthy();
});

it("sends nothing if the new passwords differ", async () => {
  const s = scripted({ ...signedIn(), [ROUTE]: noContent });
  renderApp(s.api, "/password");

  await fill("old password 1", "new password 22", "new password 23");

  expect((await screen.findByRole("alert")).textContent).toBe("The passwords do not match.");
  expect(s.callsTo(ROUTE)).toEqual([]);
});
