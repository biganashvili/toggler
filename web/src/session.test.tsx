import { cleanup, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { aProject, json, problem, renderApp, scripted, signedIn } from "./test/scripted";

afterEach(cleanup);

it("sends the user back to log in when their session ends mid-use", async () => {
  const s = scripted({
    ...signedIn(),
    "GET /api/v1/projects": () => json(200, "ProjectPage", { items: [aProject()], next_cursor: null }),
    "POST /api/v1/projects": () => problem(401, "not logged in"),
    "GET /api/v1/setup": () => json(200, "SetupStatus", { needed: false }),
  });
  renderApp(s.api, "/projects");

  await screen.findByRole("link", { name: "Shop" });
  await userEvent.type(screen.getByLabelText(/^key/i), "blog");
  await userEvent.click(screen.getByRole("button", { name: /create project/i }));

  expect(await screen.findByRole("heading", { name: /log in/i })).toBeTruthy();
  expect(screen.getByText(/session has ended/i)).toBeTruthy();
});
