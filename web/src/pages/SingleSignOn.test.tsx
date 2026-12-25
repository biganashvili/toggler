import { cleanup, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { json, member, noContent, noLicense, problem, renderApp, scripted, signedIn, type LicenseState } from "../test/scripted";

afterEach(cleanup);

const REDIRECT = "https://toggler.example.com/api/v1/sso/oidc/callback";
const provider = { name: "Okta", issuer: "https://acme.okta.com", client_id: "abc", updated_at: "2026-12-25T10:00:00Z" };

const samlUnset = { provider: null, acs_url: "https://toggler.example.com/api/v1/sso/saml/acs", sp_entity_id: "https://toggler.example.com/api/v1/sso/saml" };
const samlProvider = {
  name: "Entra", entity_id: "https://sts.example.com/1", sso_url: "https://login.example.com/1/saml2", certificate_valid_until: "2029-01-01T00:00:00Z",
  subject_attribute: "", trust_emails: true, updated_at: "2026-12-25T10:00:00Z",
};

const withAccess = (access: "available" | "read_only"): LicenseState => ({
  ...noLicense(),
  features: noLicense().features.map((f) => (f.feature === "sso" ? { ...f, access } : f)),
});
const licensed = (access: "available" | "read_only" = "available") => ({
  ...signedIn(),
  "GET /api/v1/license": () => json(200, "LicenseState", withAccess(access)),
  "GET /api/v1/sso/oidc": () => json(200, "OIDCSettings", { provider: null, redirect_url: REDIRECT }),
  "GET /api/v1/sso/saml": () => json(200, "SAMLSettings", samlUnset),
});

const signedOut = (oidc: { name: string } | null, saml: { name: string } | null = null) => ({
  "GET /api/v1/me": () => problem(401, "not logged in"),
  "GET /api/v1/setup": () => json(200, "SetupStatus", { needed: false }),
  "GET /api/v1/sso": () => json(200, "SSOOptions", { oidc, saml }),
});

it("offers the provider on the login page", async () => {
  const s = scripted(signedOut({ name: "Okta" }));
  renderApp(s.api);

  const link = await screen.findByRole("link", { name: "Log in with Okta" });
  expect(link.getAttribute("href")).toBe("/api/v1/sso/oidc/login");
  expect(screen.getByLabelText("Password")).toBeTruthy();
});

it("offers both providers if both are set", async () => {
  renderApp(scripted(signedOut({ name: "Okta" }, { name: "Entra" })).api);
  expect((await screen.findByRole("link", { name: "Log in with Entra" })).getAttribute("href")).toBe("/api/v1/sso/saml/login");
  expect(screen.getByRole("link", { name: "Log in with Okta" })).toBeTruthy();
});

it("offers only the password without a license or a provider", async () => {
  for (const sso of [() => problem(402, "this is a paid feature"), () => json(200, "SSOOptions", { oidc: null, saml: null })]) {
    const s = scripted({ ...signedOut(null), "GET /api/v1/sso": sso });
    renderApp(s.api);
    await screen.findByRole("heading", { name: "Log in" });
    await new Promise((r) => setTimeout(r, 0));
    expect(s.callsTo("GET /api/v1/sso")).toHaveLength(1);
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    cleanup();
  }
});

it("explains why a login through the provider failed", async () => {
  renderApp(scripted(signedOut({ name: "Okta" })).api, "/?sso_error=email_not_verified");
  expect(await screen.findByText(/hasn't verified your email/i)).toBeTruthy();
  cleanup();
  renderApp(scripted(signedOut({ name: "Okta" })).api, "/?sso_error=something-new");
  expect(await screen.findByText(/single sign-on failed/i)).toBeTruthy();
});

it("lets an admin set the provider, with the redirect URL to register", async () => {
  const s = scripted({
    ...licensed(),
    "GET /api/v1/sso/oidc": [
      () => json(200, "OIDCSettings", { provider: null, redirect_url: REDIRECT }),
      () => json(200, "OIDCSettings", { provider, redirect_url: REDIRECT }),
    ],
    "PUT /api/v1/sso/oidc": [() => problem(422, "issuer could not be used"), () => json(200, "OIDCSettings", { provider, redirect_url: REDIRECT })],
  });
  renderApp(s.api, "/sso");

  expect(((await screen.findByLabelText("Redirect URL")) as HTMLInputElement).value).toBe(REDIRECT);
  await userEvent.type(within(screen.getByRole("form", { name: "OpenID Connect provider" })).getByLabelText("Name"), "Okta");
  await userEvent.type(screen.getByLabelText("Issuer URL"), provider.issuer);
  await userEvent.type(screen.getByLabelText("Client ID"), "abc");
  await userEvent.type(screen.getByLabelText("Client secret"), "s3cret");
  await userEvent.click(screen.getByRole("button", { name: "Turn on OpenID Connect" }));
  expect((await screen.findByRole("alert")).textContent).toBe("issuer could not be used");
  await userEvent.click(screen.getByRole("button", { name: "Turn on OpenID Connect" }));

  expect(await screen.findByRole("button", { name: "Save" })).toBeTruthy();
  expect(s.callsTo("PUT /api/v1/sso/oidc")[1]!.body).toEqual({ name: "Okta", issuer: provider.issuer, client_id: "abc", client_secret: "s3cret" });
  expect(s.unexpected).toEqual([]);
});

it("keeps the secret unless the issuer changes, and turns off after asking", async () => {
  const s = scripted({
    ...licensed(),
    "GET /api/v1/sso/oidc": [
      () => json(200, "OIDCSettings", { provider, redirect_url: REDIRECT }),
      () => json(200, "OIDCSettings", { provider: { ...provider, name: "Acme", updated_at: "2026-12-25T11:00:00Z" }, redirect_url: REDIRECT }),
      () => json(200, "OIDCSettings", { provider: null, redirect_url: REDIRECT }),
    ],
    "PUT /api/v1/sso/oidc": () => json(200, "OIDCSettings", { provider, redirect_url: REDIRECT }),
    "DELETE /api/v1/sso/oidc": () => noContent(),
  });
  renderApp(s.api, "/sso");

  const secret = () => screen.getByLabelText("Client secret") as HTMLInputElement;
  const name = within(await screen.findByRole("form", { name: "OpenID Connect provider" })).getByLabelText("Name");
  expect(secret().required).toBe(false);
  await userEvent.type(screen.getByLabelText("Issuer URL"), "x");
  expect(secret().required).toBe(true);
  await userEvent.type(screen.getByLabelText("Issuer URL"), "{Backspace}");
  await userEvent.clear(name);
  await userEvent.type(name, "Acme");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByDisplayValue("Acme");
  expect(s.callsTo("PUT /api/v1/sso/oidc")[0]!.body).toEqual({ name: "Acme", issuer: provider.issuer, client_id: "abc" });

  await userEvent.click(screen.getByRole("button", { name: "Turn off OpenID Connect" }));
  expect(s.callsTo("DELETE /api/v1/sso/oidc")).toHaveLength(0);
  await userEvent.click(screen.getByRole("button", { name: "Yes, turn off" }));
  expect(await screen.findByRole("button", { name: "Turn on OpenID Connect" })).toBeTruthy();
});

it("sets a SAML provider, keeps its metadata, and turns it off after asking", async () => {
  const set = { ...samlUnset, provider: samlProvider };
  const s = scripted({
    ...licensed(),
    "GET /api/v1/sso/saml": [
      () => json(200, "SAMLSettings", samlUnset),
      () => json(200, "SAMLSettings", set),
      () => json(200, "SAMLSettings", { ...set, provider: { ...samlProvider, subject_attribute: "oid", updated_at: "2026-12-25T11:00:00Z" } }),
      () => json(200, "SAMLSettings", samlUnset),
    ],
    "PUT /api/v1/sso/saml": [() => problem(422, "metadata has no signing certificate"), () => json(200, "SAMLSettings", set)],
    "DELETE /api/v1/sso/saml": () => noContent(),
  });
  renderApp(s.api, "/sso");
  const form = async () => within(await screen.findByRole("form", { name: "SAML provider" }));

  let f = await form();
  expect((f.getByLabelText("ACS URL") as HTMLInputElement).value).toBe(samlUnset.acs_url);
  expect((f.getByLabelText("Entity ID") as HTMLInputElement).value).toBe(samlUnset.sp_entity_id);
  const trust = f.getByLabelText(/only sends email addresses it has verified/) as HTMLInputElement;
  expect(trust.checked).toBe(false);
  await userEvent.type(f.getByLabelText("Name"), "Entra");
  await userEvent.type(f.getByLabelText("Provider metadata (XML)"), "<xml/>");
  await userEvent.click(trust);
  await userEvent.click(f.getByRole("button", { name: "Turn on SAML" }));
  expect((await f.findByRole("alert")).textContent).toBe("metadata has no signing certificate");
  await userEvent.click(f.getByRole("button", { name: "Turn on SAML" }));
  await screen.findByText(/sts\.example\.com/);
  expect(s.callsTo("PUT /api/v1/sso/saml")[1]!.body).toEqual({ name: "Entra", metadata: "<xml/>", subject_attribute: "", trust_emails: true });

  f = await form();
  expect((f.getByLabelText("Provider metadata (XML)") as HTMLTextAreaElement).required).toBe(false);
  await userEvent.type(f.getByLabelText("Account ID attribute (optional)"), "oid");
  await userEvent.click(f.getByRole("button", { name: "Save" }));
  await screen.findByDisplayValue("oid");
  expect(s.callsTo("PUT /api/v1/sso/saml")[2]!.body).toEqual({ name: "Entra", subject_attribute: "oid", trust_emails: true });

  await userEvent.click(screen.getByRole("button", { name: "Turn off SAML" }));
  expect(s.callsTo("DELETE /api/v1/sso/saml")).toHaveLength(0);
  await userEvent.click(screen.getByRole("button", { name: "Yes, turn off" }));
  expect(await screen.findByRole("button", { name: "Turn on SAML" })).toBeTruthy();
  expect(s.unexpected).toEqual([]);
});

it("points to the license while locked, and changes nothing while read-only", async () => {
  const locked = scripted(signedIn());
  renderApp(locked.api, "/sso");
  expect(await screen.findByRole("link", { name: "Install a license" })).toBeTruthy();
  expect(locked.unexpected).toEqual([]);
  cleanup();

  const s = scripted({ ...licensed("read_only"), "GET /api/v1/sso/oidc": () => json(200, "OIDCSettings", { provider, redirect_url: REDIRECT }) });
  renderApp(s.api, "/sso");
  expect(((await screen.findByLabelText("Client ID")) as HTMLInputElement).disabled).toBe(true);
  expect(screen.queryByRole("button", { name: /save|turn off/i })).toBeNull();
});

it("is for admins only", async () => {
  const s = scripted({ ...licensed(), "GET /api/v1/me": () => json(200, "User", member) });
  renderApp(s.api, "/sso");
  expect(await screen.findByText(/only admins/i)).toBeTruthy();
  expect(screen.queryByRole("link", { name: "Single sign-on" })).toBeNull();
  expect(s.unexpected).toEqual([]);
});
