import { cleanup, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { act } from "react";
import { createMemoryRouter, RouterProvider } from "react-router";
import { render } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import { App } from "./App";
import { noContent, problem, renderApp, scripted } from "./test/scripted";

afterEach(cleanup);

const PASSWORD = "correct horse battery staple";

async function fill(password: string, confirm = password) {
  await userEvent.type(await screen.findByLabelText("New password"), password);
  await userEvent.type(screen.getByLabelText("Confirm password"), confirm);
  await userEvent.click(screen.getByRole("button", { name: "Set password" }));
}

it("sets the password with the link's token, then asks to log in", async () => {
  // No session needed: the link works signed out, and nothing else is asked.
  const s = scripted({
    "POST /api/v1/auth/set-password": () => noContent(),
    "GET /api/v1/me": () => problem(401, "not logged in"),
    "GET /api/v1/sso": () => problem(402, "this is a paid feature"),
  });
  renderApp(s.api, "/set-password#token=tok_123");

  await fill(PASSWORD);

  expect(await screen.findByText("Your password is set. Log in with it.")).toBeTruthy();
  expect(screen.getByRole("heading", { name: "Log in" })).toBeTruthy();
  expect(s.callsTo("POST /api/v1/auth/set-password")[0]!.body).toEqual({ token: "tok_123", password: PASSWORD });
  expect(s.unexpected).toEqual([]);
});

it("checks the passwords match before sending", async () => {
  const s = scripted({});
  renderApp(s.api, "/set-password#token=tok_123");

  await fill(PASSWORD, PASSWORD + "!");

  expect(await screen.findByText("The passwords do not match.")).toBeTruthy();
  expect(s.unexpected).toEqual([]);
});

it("shows why a spent or expired link is refused", async () => {
  const s = scripted({ "POST /api/v1/auth/set-password": () => problem(400, "this password link is invalid or has expired") });
  renderApp(s.api, "/set-password#token=used");

  await fill(PASSWORD);

  expect(await screen.findByText(/invalid or has expired/)).toBeTruthy();
});

it("says so when the link has no token", async () => {
  const s = scripted({});
  renderApp(s.api, "/set-password");
  expect(await screen.findByRole("alert")).toHaveProperty("textContent", "This link is incomplete. Ask an admin for a new one.");
  expect(s.unexpected).toEqual([]);
});

it("uses the newest link pasted into the same tab", async () => {
  const s = scripted({ "POST /api/v1/auth/set-password": () => noContent(), "GET /api/v1/me": () => problem(401, "not logged in") });
  const router = createMemoryRouter([{ path: "*", element: <App api={s.api} /> }], { initialEntries: ["/set-password#token=older"] });
  render(<RouterProvider router={router} />);
  await screen.findByLabelText("New password");

  // Only the fragment changes: the page stays, and so must the form.
  await act(() => router.navigate("/set-password#token=newer"));
  await fill(PASSWORD);

  await screen.findByText("Your password is set. Log in with it.");
  expect(s.callsTo("POST /api/v1/auth/set-password")[0]!.body.token).toBe("newer");
});
