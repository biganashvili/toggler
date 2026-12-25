import createClient from "openapi-fetch";
import type { components, paths } from "./schema";

export type User = components["schemas"]["User"];
export type Problem = components["schemas"]["Problem"];
export type Flag = components["schemas"]["Flag"];
export type FlagType = components["schemas"]["FlagType"];
export type FlagValue = components["schemas"]["FlagValue"];
export type Project = components["schemas"]["Project"];
export type ProjectDetail = components["schemas"]["ProjectDetail"];
export type Environment = components["schemas"]["Environment"];
export type EnvironmentEdit = components["schemas"]["EnvironmentEdit"];
export type AuditEvent = components["schemas"]["AuditEvent"];
export type LicenseState = components["schemas"]["LicenseState"];
export type OIDCSettings = components["schemas"]["OIDCSettings"];
export type SAMLSettings = components["schemas"]["SAMLSettings"];
export type PaidFeature = components["schemas"]["PaidFeature"];

/**
 * A typed client for the public REST API, generated from api/openapi.yaml.
 * The UI calls the server only through this (PLAN T2).
 */
export function createApi(opts: { baseUrl?: string; fetch?: (input: Request) => Promise<Response> } = {}) {
  return createClient<paths>({
    baseUrl: opts.baseUrl ?? window.location.origin,
    fetch: opts.fetch,
    credentials: "same-origin",
  });
}

export type Api = ReturnType<typeof createApi>;

/** The message to show for a problem+json error body. */
export function problemMessage(error: unknown): string {
  const p = error as Partial<Problem> | undefined;
  return p?.detail || p?.title || "Something went wrong.";
}
