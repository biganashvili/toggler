import { cleanup, render as rtlRender, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { MemoryRouter } from "react-router";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it } from "vitest";
import { App } from "./App";
import { createApi, type User as ApiUser } from "./api/client";

afterEach(cleanup);

// The app runs inside a router, as main.tsx renders it.
const render = (ui: ReactElement) => rtlRender(<MemoryRouter>{ui}</MemoryRouter>);

const BASE = "http://toggler.test";

type User = { email: string; password: string };

/**
 * An in-memory stand-in for the server's auth endpoints, answering the way
 * api/openapi.yaml documents. The session is a flag, as the real cookie is
 * invisible to the UI.
 */
function fakeServer(opts: { users?: User[]; loggedInAs?: string } = {}) {
  const users = [...(opts.users ?? [])];
  let session: string | undefined = opts.loggedInAs;
  const calls: string[] = [];

  const json = (status: number, body: unknown) =>
    new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  const problem = (status: number, title: string, detail: string) =>
    new Response(JSON.stringify({ type: "about:blank", title, status, detail }), {
      status,
      headers: { "Content-Type": "application/problem+json" },
    });
  const user = (email: string): ApiUser => ({
    id: "0190c3c0-0000-7000-8000-000000000001",
    email,
    role: "admin", custom_role: null,
    created_at: "2026-12-23T10:00:00Z",
    disabled_at: null,
    tenant: { id: "0190c3c0-0000-7000-8000-000000000000", name: "default" },
  });

  const fetch = async (input: Request): Promise<Response> => {
    const path = new URL(input.url).pathname;
    const route = `${input.method} ${path}`;
    calls.push(route);
    const body = input.method === "POST" ? await input.clone().text() : "";
    const creds = body ? (JSON.parse(body) as User) : undefined;
    switch (route) {
      case "GET /api/v1/setup":
        return json(200, { needed: users.length === 0 });
      case "POST /api/v1/setup":
        if (users.length > 0) return problem(409, "Conflict", "the install is already set up");
        if ((creds?.password ?? "").length < 12)
          return problem(422, "Unprocessable Entity", "the password must be at least 12 characters");
        users.push(creds!);
        return json(201, user(creds!.email));
      case "POST /api/v1/auth/login": {
        const u = users.find((x) => x.email === creds?.email && x.password === creds?.password);
        if (!u) return problem(401, "Unauthorized", "wrong email or password");
        session = u.email;
        return json(200, user(u.email));
      }
      case "POST /api/v1/auth/logout":
        session = undefined;
        return new Response(null, { status: 204 });
      case "GET /api/v1/projects":
        return session ? json(200, { items: [], next_cursor: null }) : problem(401, "Unauthorized", "not logged in");
      case "GET /api/v1/me":
        return session ? json(200, user(session)) : problem(401, "Unauthorized", "not logged in");
      default:
        return problem(404, "Not Found", `no route ${route}`);
    }
  };
  return { api: createApi({ baseUrl: BASE, fetch }), calls };
}

const admin = { email: "admin@example.com", password: "correct horse battery staple" };

describe("a new install", () => {
  it("creates the first admin with the setup wizard and logs them in", async () => {
    const { api } = fakeServer();
    render(<App api={api} />);

    await screen.findByRole("heading", { name: /set up toggler/i });
    await userEvent.type(screen.getByLabelText(/email/i), admin.email);
    await userEvent.type(screen.getByLabelText(/^password/i), admin.password);
    await userEvent.type(screen.getByLabelText(/confirm password/i), admin.password);
    await userEvent.click(screen.getByRole("button", { name: /create admin/i }));

    expect(await screen.findByText(admin.email)).toBeTruthy();
    expect(screen.getByRole("button", { name: /log out/i })).toBeTruthy();
  });

  it("leaves the new admin with a session that survives a reload", async () => {
    const { api } = fakeServer();
    const first = render(<App api={api} />);

    await screen.findByRole("heading", { name: /set up toggler/i });
    await userEvent.type(screen.getByLabelText(/email/i), admin.email);
    await userEvent.type(screen.getByLabelText(/^password/i), admin.password);
    await userEvent.type(screen.getByLabelText(/confirm password/i), admin.password);
    await userEvent.click(screen.getByRole("button", { name: /create admin/i }));
    await screen.findByText(admin.email);

    first.unmount();
    render(<App api={api} />);
    expect(await screen.findByText(admin.email)).toBeTruthy();
  });

  it("does not submit when the two passwords differ", async () => {
    const { api, calls } = fakeServer();
    render(<App api={api} />);

    await screen.findByRole("heading", { name: /set up toggler/i });
    await userEvent.type(screen.getByLabelText(/email/i), admin.email);
    await userEvent.type(screen.getByLabelText(/^password/i), admin.password);
    await userEvent.type(screen.getByLabelText(/confirm password/i), "something else entirely");
    await userEvent.click(screen.getByRole("button", { name: /create admin/i }));

    expect((await screen.findByRole("alert")).textContent).toMatch(/passwords do not match/i);
    expect(calls).not.toContain("POST /api/v1/setup");
  });

  it("shows the server's reason when setup is refused", async () => {
    const { api } = fakeServer();
    render(<App api={api} />);

    await screen.findByRole("heading", { name: /set up toggler/i });
    await userEvent.type(screen.getByLabelText(/email/i), admin.email);
    await userEvent.type(screen.getByLabelText(/^password/i), "short");
    await userEvent.type(screen.getByLabelText(/confirm password/i), "short");
    await userEvent.click(screen.getByRole("button", { name: /create admin/i }));

    expect((await screen.findByRole("alert")).textContent).toMatch(/at least 12 characters/);
  });
});

describe("an install that is set up", () => {
  it("shows the login form, then the signed-in shell", async () => {
    const { api } = fakeServer({ users: [admin] });
    render(<App api={api} />);

    await screen.findByRole("heading", { name: /log in/i });
    await userEvent.type(screen.getByLabelText(/email/i), admin.email);
    await userEvent.type(screen.getByLabelText(/password/i), admin.password);
    await userEvent.click(screen.getByRole("button", { name: /log in/i }));

    expect(await screen.findByText(admin.email)).toBeTruthy();
  });

  it("explains a failed login and stays on the form", async () => {
    const { api } = fakeServer({ users: [admin] });
    render(<App api={api} />);

    await screen.findByRole("heading", { name: /log in/i });
    await userEvent.type(screen.getByLabelText(/email/i), admin.email);
    await userEvent.type(screen.getByLabelText(/password/i), "wrong password here");
    await userEvent.click(screen.getByRole("button", { name: /log in/i }));

    expect((await screen.findByRole("alert")).textContent).toMatch(/wrong email or password/i);
    expect(screen.getByRole("heading", { name: /log in/i })).toBeTruthy();
  });

  it("goes straight to the shell with a live session, and logs out", async () => {
    const { api, calls } = fakeServer({ users: [admin], loggedInAs: admin.email });
    render(<App api={api} />);

    expect(await screen.findByText(admin.email)).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: /log out/i }));

    await screen.findByRole("heading", { name: /log in/i });
    expect(calls).toContain("POST /api/v1/auth/logout");
  });
});

describe("when the server can't be reached", () => {
  it("says so instead of showing a blank page", async () => {
    const api = createApi({
      baseUrl: BASE,
      fetch: async () => {
        throw new TypeError("Failed to fetch");
      },
    });
    render(<App api={api} />);

    expect((await screen.findByRole("alert")).textContent).toMatch(/can't reach the server/i);
  });
});
