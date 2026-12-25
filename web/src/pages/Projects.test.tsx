import { cleanup, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { aProject, json, problem, renderApp, scripted, signedIn } from "../test/scripted";

afterEach(cleanup);

const page = (items: ReturnType<typeof aProject>[], next: string | null = null) =>
  json(200, "ProjectPage", { items, next_cursor: next });

it("lists projects, linking to each", async () => {
  const s = scripted({
    ...signedIn(),
    "GET /api/v1/projects": () => page([aProject({ key: "blog", name: "Blog" }), aProject()]),
  });
  renderApp(s.api, "/");

  const list = await screen.findByRole("list", { name: /projects/i });
  const links = within(list).getAllByRole("link");
  expect(links.map((l) => [l.textContent, l.getAttribute("href")])).toEqual([
    ["Blog", "/projects/blog"],
    ["Shop", "/projects/shop"],
  ]);
  expect(s.unexpected).toEqual([]);
});

it("loads more projects a page at a time", async () => {
  const s = scripted({
    ...signedIn(),
    "GET /api/v1/projects": [
      () => page([aProject({ key: "a", name: "A" })], "next-1"),
      ({ query }) => (query.get("cursor") === "next-1" ? page([aProject({ key: "b", name: "B" })]) : problem(400, "bad cursor")),
    ],
  });
  renderApp(s.api, "/projects");

  await screen.findByRole("link", { name: "A" });
  await userEvent.click(screen.getByRole("button", { name: /load more/i }));
  await screen.findByRole("link", { name: "B" });
  expect(screen.queryByRole("button", { name: /load more/i })).toBeNull();
});

it("creates a project and opens it", async () => {
  const s = scripted({
    ...signedIn(),
    "GET /api/v1/projects": () => page([]),
    "POST /api/v1/projects": ({ body }) => json(201, "Project", aProject({ key: body.key, name: body.name })),
    "GET /api/v1/projects/:project": ({ params }) =>
      json(200, "ProjectDetail", { ...aProject({ key: params.project!, name: "API" }), environments: [] }),
    "GET /api/v1/projects/:project/flags": () => json(200, "FlagPage", { items: [], next_cursor: null }),
  });
  renderApp(s.api, "/projects");

  await screen.findByText(/no projects yet/i);
  await userEvent.type(screen.getByLabelText(/^key/i), "api");
  await userEvent.type(screen.getByLabelText(/^name/i), "API");
  await userEvent.click(screen.getByRole("button", { name: /create project/i }));

  expect(await screen.findByRole("heading", { name: "API" })).toBeTruthy();
  expect(s.callsTo("POST /api/v1/projects")[0]!.body).toEqual({ key: "api", name: "API" });
});

it("shows why a project could not be created", async () => {
  const s = scripted({
    ...signedIn(),
    "GET /api/v1/projects": () => page([]),
    "POST /api/v1/projects": () => problem(409, 'a project with key "shop" already exists'),
  });
  renderApp(s.api, "/projects");

  await screen.findByText(/no projects yet/i);
  await userEvent.type(screen.getByLabelText(/^key/i), "shop");
  await userEvent.click(screen.getByRole("button", { name: /create project/i }));

  expect((await screen.findByRole("alert")).textContent).toMatch(/already exists/);
});

it("opens the menu on narrow screens, and closes it once a page is chosen", async () => {
  const s = scripted({ ...signedIn(), "GET /api/v1/projects": () => page([]) });
  renderApp(s.api, "/projects");
  const button = await screen.findByRole("button", { name: "Menu" });
  expect(button.getAttribute("aria-expanded")).toBe("false");
  await userEvent.click(button);
  expect(button.getAttribute("aria-expanded")).toBe("true");
  await userEvent.click(screen.getByRole("link", { name: "Projects" }));
  expect(button.getAttribute("aria-expanded")).toBe("false");
});
