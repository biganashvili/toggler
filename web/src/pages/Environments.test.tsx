import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { admin, anEnv, aProject, json, member, problem, renderApp, scripted, signedIn, type Environment, type User } from "../test/scripted";

afterEach(cleanup);

/**
 * A project whose environments change as PATCH and POST say, so the page's
 * reload shows the result. Only what these tests need.
 */
function project(user: User, envs: Environment[]) {
  const s = scripted({
    ...signedIn(user),
    "GET /api/v1/projects/:project": () => json(200, "ProjectDetail", { ...aProject(), environments: envs }),
    "POST /api/v1/projects/:project/environments": ({ body }) => {
      const e = anEnv({ key: body.key, name: body.name ?? body.key, sort_order: envs.length + 1 });
      envs.push(e);
      return json(201, "Environment", e);
    },
    "PATCH /api/v1/projects/:project/environments/:env": ({ params, body }) => {
      const e = envs.find((x) => x.key === params.env)!;
      if (body.protected === false && !body.reason) return problem(422, "reason: required to turn protection off");
      if (body.position) {
        const rest = envs.filter((x) => x !== e).sort((a, b) => a.sort_order - b.sort_order);
        rest.splice(body.position - 1, 0, e);
        rest.forEach((x, i) => (x.sort_order = i + 1));
      }
      Object.assign(e, { name: body.name ?? e.name, protected: body.protected ?? e.protected, required_approvals: body.required_approvals ?? e.required_approvals });
      return json(200, "Environment", e);
    },
  });
  renderApp(s.api, "/projects/shop/environments");
  return s;
}

const threeEnvs = () => [
  anEnv({ key: "dev", name: "Development", sort_order: 1 }),
  anEnv({ key: "staging", name: "Staging", sort_order: 2 }),
  anEnv({ key: "prod", name: "Production", sort_order: 3, protected: true, required_approvals: 2 }),
];

const names = () =>
  within(screen.getByRole("list", { name: /environments/i }))
    .getAllByRole("listitem")
    .map((li) => within(li).getByRole("heading").textContent);

it("lists environments in order with their protection", async () => {
  project(member, threeEnvs());

  await screen.findByRole("heading", { name: "Development" });
  expect(names()).toEqual(["Development", "Staging", "Production"]);
  expect(screen.getByText(/protected: 2 approvals/i)).toBeTruthy();
});

it("creates an environment copying values from the chosen source", async () => {
  const s = project(member, threeEnvs());

  await screen.findByRole("heading", { name: "Development" });
  expect((screen.getByLabelText(/copy values from/i) as HTMLSelectElement).value).toBe("dev");
  await userEvent.type(screen.getByLabelText(/^key/i), "qa");
  await userEvent.type(screen.getByLabelText(/^name/i), "QA");
  await userEvent.selectOptions(screen.getByLabelText(/copy values from/i), "staging");
  await userEvent.click(screen.getByRole("button", { name: /create environment/i }));

  await screen.findByRole("heading", { name: "QA" });
  expect(s.callsTo("POST /api/v1/projects/:project/environments")[0]!.body).toEqual({ key: "qa", name: "QA", source: "staging" });
});

it("renames an environment", async () => {
  const s = project(member, threeEnvs());

  const staging = (await screen.findByRole("heading", { name: "Staging" })).closest("li")!;
  await userEvent.click(within(staging).getByRole("button", { name: /rename/i }));
  const name = within(staging).getByRole("textbox", { name: /name/i });
  await userEvent.clear(name);
  await userEvent.type(name, "Pre-production{Enter}");

  await screen.findByRole("heading", { name: "Pre-production" });
  expect(s.callsTo("PATCH /api/v1/projects/:project/environments/:env")[0]).toMatchObject({ params: { env: "staging" }, body: { name: "Pre-production" } });
});

it("moves an environment up or down", async () => {
  const s = project(member, threeEnvs());

  const prod = (await screen.findByRole("heading", { name: "Production" })).closest("li")!;
  await userEvent.click(within(prod).getByRole("button", { name: /^move .+ up$/i }));

  await waitFor(() => expect(names()).toEqual(["Development", "Production", "Staging"]));
  expect(s.callsTo("PATCH /api/v1/projects/:project/environments/:env")[0]!.body).toEqual({ position: 2 });
  const first = screen.getByRole("heading", { name: "Development" }).closest("li")!;
  expect((within(first).getByRole("button", { name: /^move .+ up$/i }) as HTMLButtonElement).disabled).toBe(true);
});

it("lets an admin protect an environment with required approvals", async () => {
  const s = project(admin, threeEnvs());

  const staging = (await screen.findByRole("heading", { name: "Staging" })).closest("li")!;
  await userEvent.click(within(staging).getByRole("checkbox", { name: /protected/i }));
  const approvals = within(staging).getByRole("spinbutton", { name: /approvals/i });
  await userEvent.clear(approvals);
  await userEvent.type(approvals, "2");
  await userEvent.click(within(staging).getByRole("button", { name: /save protection/i }));

  expect(await within(staging).findByText(/protected: 2 approvals/i)).toBeTruthy();
  expect(s.callsTo("PATCH /api/v1/projects/:project/environments/:env")[0]).toMatchObject({
    params: { env: "staging" },
    body: { protected: true, required_approvals: 2 },
  });
});

it("asks an admin for a reason before turning protection off", async () => {
  const s = project(admin, threeEnvs());

  const prod = (await screen.findByRole("heading", { name: "Production" })).closest("li")!;
  await userEvent.click(within(prod).getByRole("checkbox", { name: /protected/i }));
  await userEvent.click(within(prod).getByRole("button", { name: /save protection/i }));
  expect((await within(prod).findByRole("alert")).textContent).toMatch(/reason/i);
  expect(s.callsTo("PATCH /api/v1/projects/:project/environments/:env")).toEqual([]);

  await userEvent.type(within(prod).getByLabelText(/reason/i), "Incident 42: hotfix");
  await userEvent.click(within(prod).getByRole("button", { name: /save protection/i }));

  expect(await within(prod).findByText(/not protected/i)).toBeTruthy();
  expect(s.callsTo("PATCH /api/v1/projects/:project/environments/:env")[0]!.body).toEqual({ protected: false, reason: "Incident 42: hotfix" });
});

it("shows members the protection without the controls", async () => {
  project(member, threeEnvs());

  await screen.findByRole("heading", { name: "Production" });
  expect(screen.queryByRole("checkbox", { name: /protected/i })).toBeNull();
  expect(screen.queryByRole("button", { name: /save protection/i })).toBeNull();
});

it("moves by list position, even if sort orders have gaps", async () => {
  const s = project(member, [
    anEnv({ key: "dev", name: "Development", sort_order: 10 }),
    anEnv({ key: "prod", name: "Production", sort_order: 30 }),
  ]);

  const prod = (await screen.findByRole("heading", { name: "Production" })).closest("li")!;
  await userEvent.click(within(prod).getByRole("button", { name: /^move .+ up$/i }));

  await waitFor(() => expect(s.callsTo("PATCH /api/v1/projects/:project/environments/:env")).toHaveLength(1));
  expect(s.callsTo("PATCH /api/v1/projects/:project/environments/:env")[0]!.body).toEqual({ position: 1 });
});
