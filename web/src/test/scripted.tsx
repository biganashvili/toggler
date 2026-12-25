import { render } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { App } from "../App";
import { createApi } from "../api/client";
import type { components } from "../api/schema";

type Schemas = components["schemas"];
export type Flag = Schemas["Flag"];
export type Environment = Schemas["Environment"];
export type Project = Schemas["Project"];
export type User = Schemas["User"];
export type AuditEvent = Schemas["AuditEvent"];
export type LicenseState = Schemas["LicenseState"];

/** A request the fake received: route params, query, and its JSON body. */
export type Received = { params: Record<string, string>; query: URLSearchParams; body: any };
type Handler = (req: Received) => Response | Promise<Response>;

/**
 * Scripted responses for one test: each test lists only the routes it needs,
 * keyed "METHOD /path/:param". A request nothing answers fails the test, so
 * a page can't quietly call something unexpected.
 */
export function scripted(routes: Record<string, Handler | Handler[]>) {
  const calls: (Received & { route: string })[] = [];
  const queues = new Map(Object.entries(routes).map(([k, v]) => [k, Array.isArray(v) ? [...v] : v]));
  const unexpected: string[] = [];

  const fetch = async (req: Request): Promise<Response> => {
    const url = new URL(req.url);
    const text = req.method === "GET" || req.method === "DELETE" ? "" : await req.clone().text();
    const body = text ? JSON.parse(text) : undefined;
    for (const [route, handler] of queues) {
      const [method, pattern] = route.split(" ") as [string, string];
      const params = match(pattern, url.pathname);
      if (method !== req.method || !params) continue;
      const received = { params, query: url.searchParams, body };
      calls.push({ route, ...received });
      // A list of handlers answers successive calls; the last one repeats.
      const h = Array.isArray(handler) ? (handler.length > 1 ? handler.shift()! : handler[0]!) : handler;
      return h(received);
    }
    unexpected.push(`${req.method} ${url.pathname}${url.search}`);
    return problem(500, `unscripted request ${req.method} ${url.pathname}`);
  };
  const api = createApi({ baseUrl: "http://toggler.test", fetch });
  return {
    api,
    /** The calls to one route, in order. */
    callsTo: (route: string) => calls.filter((c) => c.route === route),
    /** Requests no route answered; a test should end with none. */
    unexpected,
  };
}

function match(pattern: string, path: string): Record<string, string> | undefined {
  const p = pattern.split("/");
  const s = path.split("/");
  if (p.length !== s.length) return undefined;
  const params: Record<string, string> = {};
  for (let i = 0; i < p.length; i++) {
    if (p[i]!.startsWith(":")) params[p[i]!.slice(1)] = decodeURIComponent(s[i]!);
    else if (p[i] !== s[i]) return undefined;
  }
  return params;
}

/**
 * A JSON response whose body must match the named schema of the generated
 * OpenAPI types, so a fake can't drift from the contract.
 */
export function json<K extends keyof Schemas>(status: number, _schema: K, body: Schemas[K]): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

export function problem(status: number, detail: string, extra: Record<string, unknown> = {}): Response {
  return new Response(JSON.stringify({ type: "about:blank", title: "Error", status, detail, ...extra }), {
    status,
    headers: { "Content-Type": "application/problem+json" },
  });
}

export const noContent = () => new Response(null, { status: 204 });

const T0 = "2026-12-24T10:00:00Z";
let seq = 0;
const id = () => `0190c3c0-0000-7000-8000-${String(++seq).padStart(12, "0")}`;

export const admin: User = {
  id: id(), email: "admin@example.com", role: "admin", custom_role: null, created_at: T0, disabled_at: null,
  tenant: { id: id(), name: "default" },
};
export const member: User = { ...admin, id: id(), email: "member@example.com", role: "member" };

export const aProject = (o: Partial<Project> = {}): Project => ({ id: id(), key: "shop", name: "Shop", created_at: T0, ...o });

export const anEnv = (o: Partial<Environment> = {}): Environment => ({
  id: id(), key: "prod", name: "Production", sort_order: 1, protected: false, required_approvals: 0,
  version: 1, created_at: T0, ...o,
});

export const aFlag = (o: Partial<Flag> = {}): Flag => ({
  id: id(), key: "new-checkout", name: "New checkout", description: "", type: "boolean",
  values: { prod: false }, revisions: { prod: 1 }, created_at: T0, archived_at: null, last_evaluated_at: null, ...o,
});

export const anEvent = (o: Partial<AuditEvent> = {}): AuditEvent => ({
  id: id(), created_at: T0, actor: { type: "user", id: admin.id, display: admin.email }, action: "flag.created",
  target: { type: "flag", id: id() }, project: "shop", environment: null, before: null, after: null,
  emergency: false, reason: null, ...o,
});

/** No license installed: every paid feature locked. */
export const noLicense = (): LicenseState => ({
  status: "none", license: null,
  features: (["sso", "scim", "roles", "audit_export"] as const).map((feature) => ({ feature, access: "locked" as const })),
});

/** Signed in as user, with no license installed. */
export const signedIn = (user: User = admin) => ({
  "GET /api/v1/me": () => json(200, "User", user),
  "GET /api/v1/license": () => json(200, "LicenseState", noLicense()),
});

/** Renders the app at path. */
export function renderApp(api: ReturnType<typeof scripted>["api"], path = "/") {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <App api={api} />
    </MemoryRouter>,
  );
}
