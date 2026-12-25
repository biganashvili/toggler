import { cleanup, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { json, member, noContent, noLicense, renderApp, scripted, signedIn } from "../test/scripted";

afterEach(cleanup);

const base_url = "https://toggler.example.com/api/v1/scim/v2";
const token = { prefix: "ffp_ab12", created_at: "2026-12-25T10:00:00Z", last_used_at: null };
const licensed = (access: "available" | "read_only" = "available") => ({
  ...signedIn(),
  "GET /api/v1/license": () =>
    json(200, "LicenseState", { ...noLicense(), features: noLicense().features.map((f) => (f.feature === "scim" ? { ...f, access } : f)) }),
});

it("creates a token, shows it once, and revokes it after asking", async () => {
  const s = scripted({
    ...licensed(),
    "GET /api/v1/scim/token": [
      () => json(200, "SCIMSettings", { base_url, token: null }),
      () => json(200, "SCIMSettings", { base_url, token }),
      () => json(200, "SCIMSettings", { base_url, token: null }),
    ],
    "POST /api/v1/scim/token": () => json(201, "NewSCIMToken", { base_url, token, plain_token: "ffp_ab12secret" }),
    "DELETE /api/v1/scim/token": () => noContent(),
  });
  renderApp(s.api, "/provisioning");

  expect(((await screen.findByLabelText("SCIM base URL")) as HTMLInputElement).value).toBe(base_url);
  await userEvent.click(screen.getByRole("button", { name: "Create token" }));
  expect(((await screen.findByLabelText("SCIM token")) as HTMLInputElement).value).toBe("ffp_ab12secret");
  await userEvent.click(await screen.findByRole("button", { name: "Revoke token" }));
  expect(s.callsTo("DELETE /api/v1/scim/token")).toHaveLength(0);
  await userEvent.click(screen.getByRole("button", { name: "Yes, revoke" }));
  expect(await screen.findByRole("button", { name: "Create token" })).toBeTruthy();
  expect(screen.queryByLabelText("SCIM token")).toBeNull();
  expect(s.unexpected).toEqual([]);
});

it("asks before replacing a token", async () => {
  const s = scripted({
    ...licensed(),
    "GET /api/v1/scim/token": () => json(200, "SCIMSettings", { base_url, token }),
    "POST /api/v1/scim/token": () => json(201, "NewSCIMToken", { base_url, token, plain_token: "ffp_new" }),
  });
  renderApp(s.api, "/provisioning");
  await userEvent.click(await screen.findByRole("button", { name: "Replace token" }));
  expect(s.callsTo("POST /api/v1/scim/token")).toHaveLength(0);
  await userEvent.click(screen.getByRole("button", { name: "Yes, replace" }));
  expect(await screen.findByDisplayValue("ffp_new")).toBeTruthy();
});

it("points to the license while locked, and says what stops while read-only", async () => {
  const locked = scripted(signedIn());
  renderApp(locked.api, "/provisioning");
  expect(await screen.findByRole("link", { name: "Install a license" })).toBeTruthy();
  expect(locked.unexpected).toEqual([]);
  cleanup();

  renderApp(scripted({ ...licensed("read_only"), "GET /api/v1/scim/token": () => json(200, "SCIMSettings", { base_url, token }) }).api, "/provisioning");
  expect(await screen.findByText(/can still disable and delete users/)).toBeTruthy();
  await screen.findByLabelText("SCIM base URL");
  expect(screen.queryByRole("button", { name: /token/i })).toBeNull();
});

it("is for admins only", async () => {
  const s = scripted({ ...licensed(), "GET /api/v1/me": () => json(200, "User", member) });
  renderApp(s.api, "/provisioning");
  expect(await screen.findByText(/only admins/i)).toBeTruthy();
  expect(s.unexpected).toEqual([]);
});
