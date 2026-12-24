import { cleanup, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { admin, json, member, noLicense, problem, renderApp, scripted, signedIn, type LicenseState, type User } from "../test/scripted";

afterEach(cleanup);

const licensed = (status: LicenseState["status"], o: { expires?: string; features?: string[] } = {}): LicenseState => {
  const features = o.features ?? ["sso", "scim", "roles", "audit_export"];
  return {
    status,
    license: {
      id: "lic_1", licensee: "Acme Corp", issued_at: "2026-01-01T00:00:00Z", expires_at: o.expires ?? "2027-12-31T23:59:59Z",
      read_only_at: "2028-01-30T23:59:59Z", installed_at: "2026-12-20T09:00:00Z", features,
    },
    features: noLicense().features.map((f) => ({
      feature: f.feature,
      access: !features.includes(f.feature) ? "locked" : status === "expired" ? "read_only" : "available",
    })),
  };
};

function withLicense(user: User, ...states: LicenseState[]) {
  return scripted({
    ...signedIn(user),
    "GET /api/v1/license": states.map((st) => () => json(200, "LicenseState", st)),
    "GET /api/v1/projects": () => json(200, "ProjectPage", { items: [], next_cursor: null }),
  });
}

const featureAccess = () =>
  within(screen.getByRole("region", { name: /paid features/i }))
    .getAllByRole("listitem")
    .map((li) => li.textContent);

it("shows every paid feature locked without a license, and no install form for members", async () => {
  const s = withLicense(member, noLicense());
  renderApp(s.api, "/license");

  expect(await screen.findByText(/no license installed/i)).toBeTruthy();
  expect(featureAccess()).toEqual([
    "Single sign-on (OIDC and SAML)Locked",
    "User provisioning (SCIM)Locked",
    "Fine-grained rolesLocked",
    "Audit export and retentionLocked",
  ]);
  expect(screen.queryByRole("form", { name: /install a license/i })).toBeNull();
  expect(s.unexpected).toEqual([]);
});

it("lets an admin install a license, then shows what it unlocks", async () => {
  const fake = scripted({
    ...signedIn(admin),
    "GET /api/v1/license": [() => json(200, "LicenseState", noLicense()), () => json(200, "LicenseState", licensed("active", { features: ["sso", "roles"] }))],
    "PUT /api/v1/license": () => json(200, "LicenseState", licensed("active", { features: ["sso", "roles"] })),
  });
  renderApp(fake.api, "/license");

  await screen.findByText(/no license installed/i);
  await userEvent.type(screen.getByLabelText(/license file/i), "  toggler-license-v1.abc.def ");
  await userEvent.click(screen.getByRole("button", { name: /install license/i }));

  expect(await screen.findByRole("heading", { name: "Acme Corp" })).toBeTruthy();
  expect(screen.getByText(/valid until 2027-12-31/i)).toBeTruthy();
  expect(featureAccess()).toEqual([
    "Single sign-on (OIDC and SAML)Available",
    "User provisioning (SCIM)Locked",
    "Fine-grained rolesAvailable",
    "Audit export and retentionLocked",
  ]);
  expect(fake.callsTo("PUT /api/v1/license")[0]!.body).toEqual({ license: "toggler-license-v1.abc.def" });
  expect(fake.unexpected).toEqual([]);
});

it("shows why a license was refused", async () => {
  const s = scripted({
    ...signedIn(admin),
    "PUT /api/v1/license": () => problem(422, "license is not a valid Toggler license: check it was copied whole"),
  });
  renderApp(s.api, "/license");

  await screen.findByText(/no license installed/i);
  await userEvent.type(screen.getByLabelText(/license file/i), "garbage");
  await userEvent.click(screen.getByRole("button", { name: /install license/i }));

  expect((await screen.findByRole("alert")).textContent).toMatch(/not a valid toggler license/i);
});

it.each([
  ["expiring", /expires on 2027-01-10\. paid features keep working for 30 days/i],
  ["grace", /expired on 2027-01-10\. paid features become read-only on 2028-01-30/i],
  ["expired", /expired on 2027-01-10\. paid features are read-only until a new license is installed/i],
] as const)("warns on every page when the license is %s", async (status, text) => {
  const s = withLicense(admin, licensed(status, { expires: "2027-01-10T23:59:59Z" }));
  renderApp(s.api, "/projects");

  const banner = await screen.findByRole("status");
  expect(banner.textContent).toMatch(text);
  expect(within(banner).getByRole("link", { name: /install a new license/i }).getAttribute("href")).toBe("/license");
});

it("tells members to ask an admin", async () => {
  const s = withLicense(member, licensed("expiring"));
  renderApp(s.api, "/projects");

  expect((await screen.findByRole("status")).textContent).toMatch(/ask an admin/i);
});

it.each([["none"], ["active"]] as const)("shows no banner when the license is %s", async (status) => {
  const s = withLicense(admin, status === "none" ? noLicense() : licensed("active"));
  renderApp(s.api, "/projects");

  await screen.findByText(/no projects yet/i);
  expect(screen.queryByRole("status")).toBeNull();
});
