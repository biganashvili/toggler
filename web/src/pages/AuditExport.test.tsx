import { cleanup, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { json, member, noContent, noLicense, renderApp, scripted, signedIn } from "../test/scripted";

afterEach(cleanup);

const url = "https://siem.example.com/in";
const stream = { url, created_at: "2026-12-25T10:00:00Z", pending: 0, last_delivered_at: "2026-12-25T10:00:01Z", last_error: null };
const licensed = (access: "available" | "read_only" = "available") => ({
  ...signedIn(),
  "GET /api/v1/license": () =>
    json(200, "LicenseState", { ...noLicense(), features: noLicense().features.map((f) => (f.feature === "audit_export" ? { ...f, access } : f)) }),
  "GET /api/v1/audit/export/stream": () => json(200, "AuditStreamState", { stream: null }),
  "GET /api/v1/audit/retention": () => json(200, "AuditRetention", { days: null }),
});

it("starts streaming, shows how it goes, and stops after asking", async () => {
  const s = scripted({
    ...licensed(),
    "GET /api/v1/audit/export/stream": [
      () => json(200, "AuditStreamState", { stream: null }),
      () => json(200, "AuditStreamState", { stream: { ...stream, pending: 3, last_error: "the receiver answered 500" } }),
      () => json(200, "AuditStreamState", { stream: null }),
    ],
    "PUT /api/v1/audit/export/stream": () => json(200, "AuditStreamState", { stream }),
    "DELETE /api/v1/audit/export/stream": () => noContent(),
  });
  renderApp(s.api, "/audit/export");

  await userEvent.type(await screen.findByLabelText("Destination"), url);
  await userEvent.type(screen.getByLabelText("Signing secret"), "0123456789abcdef");
  await userEvent.click(screen.getByRole("button", { name: "Start streaming" }));
  expect((await screen.findByRole("alert")).textContent).toMatch(/the receiver answered 500/);
  expect(screen.getByText(/3 waiting to be sent/)).toBeTruthy();
  expect(s.callsTo("PUT /api/v1/audit/export/stream")[0]!.body).toEqual({ url, secret: "0123456789abcdef" });

  await userEvent.click(screen.getByRole("button", { name: "Stop streaming" }));
  expect(s.callsTo("DELETE /api/v1/audit/export/stream")).toHaveLength(0);
  await userEvent.click(screen.getByRole("button", { name: "Yes, stop" }));
  expect(await screen.findByRole("button", { name: "Start streaming" })).toBeTruthy();
  expect(s.unexpected).toEqual([]);
});

it("keeps the secret when it is left empty", async () => {
  const s = scripted({
    ...licensed(),
    "GET /api/v1/audit/export/stream": () => json(200, "AuditStreamState", { stream }),
    "PUT /api/v1/audit/export/stream": () => json(200, "AuditStreamState", { stream }),
  });
  renderApp(s.api, "/audit/export");
  await userEvent.click(await screen.findByRole("button", { name: "Save" }));
  expect(s.callsTo("PUT /api/v1/audit/export/stream")[0]!.body).toEqual({ url });
});

it("asks before setting a retention that deletes events", async () => {
  const s = scripted({
    ...licensed(),
    "GET /api/v1/audit/retention": [
      () => json(200, "AuditRetention", { days: null }),
      () => json(200, "AuditRetention", { days: 90 }),
      () => json(200, "AuditRetention", { days: null }),
    ],
    "PUT /api/v1/audit/retention": () => json(200, "AuditRetention", { days: 90 }),
    "DELETE /api/v1/audit/retention": () => noContent(),
  });
  renderApp(s.api, "/audit/export");
  await userEvent.type(await screen.findByLabelText("Days to keep events"), "90");
  await userEvent.click(screen.getByRole("button", { name: "Set retention" }));
  expect(s.callsTo("PUT /api/v1/audit/retention")).toHaveLength(0);
  await userEvent.click(screen.getByRole("button", { name: "Yes, delete older events" }));
  expect(await screen.findByText("Events older than 90 days are deleted.")).toBeTruthy();
  expect(s.callsTo("PUT /api/v1/audit/retention")[0]!.body).toEqual({ days: 90 });
  await userEvent.click(screen.getByRole("button", { name: "Keep with no time limit" }));
  expect(await screen.findByText("Events are kept with no time limit.")).toBeTruthy();
});

it("points to the license while locked, and is read-only once it expired", async () => {
  const locked = scripted(signedIn());
  renderApp(locked.api, "/audit/export");
  expect(await screen.findByRole("link", { name: "Install a license" })).toBeTruthy();
  expect(locked.unexpected).toEqual([]);
  cleanup();

  renderApp(scripted(licensed("read_only")).api, "/audit/export");
  expect(await screen.findByText(/streaming is paused/)).toBeTruthy();
  expect(await screen.findByLabelText("Destination")).toHaveProperty("disabled", true);
  expect(await screen.findByLabelText("Days to keep events")).toHaveProperty("disabled", true);
  expect(screen.queryByRole("button", { name: /streaming|retention/i })).toBeNull();
});

it("is for admins only", async () => {
  const s = scripted({ ...licensed(), "GET /api/v1/me": () => json(200, "User", member) });
  renderApp(s.api, "/audit/export");
  expect(await screen.findByText(/only admins/i)).toBeTruthy();
  expect(s.unexpected).toEqual([]);
});
