import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { anEvent, aProject, json, member, noLicense, renderApp, scripted, signedIn, type AuditEvent } from "../test/scripted";

afterEach(cleanup);

const page = (items: AuditEvent[], next: string | null = null) => json(200, "AuditEventPage", { items, next_cursor: next });

function auditPage(routes: Parameters<typeof scripted>[0], path = "/audit") {
  const s = scripted({
    ...signedIn(member),
    "GET /api/v1/projects": () => json(200, "ProjectPage", { items: [aProject(), aProject({ key: "blog", name: "Blog" })], next_cursor: null }),
    ...routes,
  });
  renderApp(s.api, path);
  return s;
}

const events = async () => within(await screen.findByRole("list", { name: "Audit events" })).getAllByRole("listitem");

it("lists events with who did what, where", async () => {
  const s = auditPage({
    "GET /api/v1/audit": () =>
      page([
        anEvent({ action: "flag.value.updated", environment: "prod", before: false, after: true, actor: { type: "api_token", id: "0190c3c0-0000-7000-8000-0000000000aa", display: "dana@example.com" } }),
        anEvent({ action: "change_request.expired", project: "shop", target: { type: "change_request", id: "0190c3c0-0000-7000-8000-0000000000cc" }, actor: { type: "system", id: null, display: "Toggler" } }),
        anEvent(),
      ]),
  });

  const [value, expired, created] = await events();
  expect(value!.textContent).toMatch(/dana@example.com.*API token.*flag\.value\.updated.*shop \/ prod/);
  expect(expired!.textContent).toMatch(/Toggler.*automatic.*change_request\.expired/);
  expect(within(expired!).getByRole("link", { name: "change request" }).getAttribute("href")).toBe("/changes/0190c3c0-0000-7000-8000-0000000000cc");
  expect(created!.textContent).toMatch(/admin@example.com.*flag\.created/);
  expect(within(created!).queryByText("API token")).toBeNull();
  expect(s.unexpected).toEqual([]);
});

it("shows each event's before and after", async () => {
  auditPage({
    "GET /api/v1/audit": () => page([anEvent({ action: "flag.updated", before: { name: "Checkout" }, after: { name: "New checkout" } }), anEvent({ action: "user.password_set" })]),
  });

  const [updated, noDiff] = await events();
  await userEvent.click(within(updated!).getByText("Before and after"));
  const diff = within(updated!).getByLabelText("Before and after flag.updated");
  expect(diff.textContent).toContain('"name": "Checkout"');
  expect(diff.textContent).toContain('"name": "New checkout"');
  // Nothing to compare: no diff offered.
  expect(within(noDiff!).queryByText("Before and after")).toBeNull();
});

it("marks emergency events, with the reason", async () => {
  auditPage({
    "GET /api/v1/audit": () => page([anEvent({ action: "flag.value.updated", environment: "prod", emergency: true, reason: "checkout is down", before: true, after: false }), anEvent()]),
  });

  const [emergency, normal] = await events();
  expect(emergency!.className).toMatch(/emergency/);
  expect(within(emergency!).getByText("Emergency")).toBeTruthy();
  expect(emergency!.textContent).toMatch(/Reason: checkout is down/);
  expect(normal!.className).not.toMatch(/emergency/);
  expect(within(normal!).queryByText("Emergency")).toBeNull();
});

it("filters by every filter the API takes, kept in the address", async () => {
  const s = auditPage({ "GET /api/v1/audit": () => page([]) });
  const last = () => s.callsTo("GET /api/v1/audit").at(-1)!.query;

  expect(await screen.findByText("Nothing has been recorded yet.")).toBeTruthy();
  const form = screen.getByRole("search", { name: "Filter audit events" });
  expect(within(form).getByLabelText("Flag key")).toHaveProperty("disabled", true); // needs a project
  await userEvent.selectOptions(within(form).getByLabelText("Project"), "Shop");
  await userEvent.type(within(form).getByLabelText("Environment key"), "prod");
  await userEvent.type(within(form).getByLabelText("Flag key"), "new-checkout");
  await userEvent.type(within(form).getByLabelText("Actor"), " dana@example.com ");
  await userEvent.type(within(form).getByLabelText("Action"), "flag.value.updated");
  await userEvent.type(within(form).getByLabelText("From"), "2026-12-01T09:30");
  await userEvent.type(within(form).getByLabelText("To"), "2026-12-24T18:00");
  await userEvent.click(within(form).getByRole("button", { name: "Apply filters" }));

  await waitFor(() => expect(last().get("project")).toBe("shop"));
  const q = last();
  expect(Object.fromEntries(q)).toEqual({
    project: "shop", env: "prod", flag: "new-checkout", actor: "dana@example.com", action: "flag.value.updated",
    from: new Date("2026-12-01T09:30").toISOString(), to: new Date("2026-12-24T18:00").toISOString(),
  });
  expect(await screen.findByText("No events match these filters.")).toBeTruthy();

  await userEvent.click(screen.getByRole("button", { name: "Clear" }));
  await waitFor(() => expect([...last().keys()]).toEqual([]));
});

it("starts from the filters in the address", async () => {
  const from = "2026-12-01T09:30:00.000Z";
  const s = auditPage({ "GET /api/v1/audit": () => page([]) }, `/audit?project=shop&action=flag.created&from=${from}`);

  await screen.findByText("No events match these filters.");
  expect(Object.fromEntries(s.callsTo("GET /api/v1/audit")[0]!.query)).toEqual({ project: "shop", action: "flag.created", from });
  const form = screen.getByRole("search", { name: "Filter audit events" });
  await waitFor(() => expect((within(form).getByLabelText("Project") as HTMLSelectElement).value).toBe("shop"));
  expect((within(form).getByLabelText("Action") as HTMLInputElement).value).toBe("flag.created");
  expect((within(form).getByLabelText("From") as HTMLInputElement).value).not.toBe("");
});

it("loads more a page at a time", async () => {
  const s = auditPage({
    "GET /api/v1/audit": [() => page([anEvent()], "c1"), () => page([anEvent({ action: "project.created" })])],
  });

  await events();
  await userEvent.click(screen.getByRole("button", { name: "Load more" }));
  await waitFor(async () => expect(await events()).toHaveLength(2));
  expect(s.callsTo("GET /api/v1/audit")[1]!.query.get("cursor")).toBe("c1");
  expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
});

it("is linked in the header for everyone", async () => {
  auditPage({ "GET /api/v1/audit": () => page([]) });
  expect((await screen.findByRole("link", { name: "Audit log" })).getAttribute("href")).toBe("/audit");
});

it("offers admins with a license a download of what the filters show", async () => {
  const licensed = {
    ...signedIn(),
    "GET /api/v1/license": () =>
      json(200, "LicenseState", { ...noLicense(), features: [{ feature: "audit_export", access: "read_only" }] }),
  };
  auditPage({ ...licensed, "GET /api/v1/audit": () => page([]) }, "/audit?project=shop&action=flag.created");
  expect((await screen.findByRole("link", { name: "Download CSV" })).getAttribute("href")).toBe("/api/v1/audit/export?format=csv&project=shop&action=flag.created");
  expect(screen.getByRole("link", { name: "Download JSON" }).getAttribute("href")).toMatch(/format=json&project=shop/);
  cleanup();

  auditPage({ ...signedIn(), "GET /api/v1/audit": () => page([]) });
  expect((await screen.findByRole("link", { name: "Export and retention" })).getAttribute("href")).toBe("/audit/export");
  expect(screen.queryByRole("link", { name: "Download CSV" })).toBeNull();
  cleanup();

  auditPage({ "GET /api/v1/audit": () => page([]) }); // a member
  await screen.findByText("Nothing has been recorded yet.");
  expect(screen.queryByRole("link", { name: "Export and retention" })).toBeNull();
});
