// Turns api/openapi.yaml into the JSON the API reference pages render, so
// the reference always matches the contract the server is tested against.
import { readFileSync, writeFileSync } from "node:fs";
import { parse } from "yaml";

const yaml = readFileSync(new URL("../../api/openapi.yaml", import.meta.url), "utf8");
// References to the repository's design documents mean nothing to readers.
const spec = parse(yaml, (_, v) =>
  typeof v === "string" ? v.replace(/\s*\((PLAN|SPEC|ADR)[^)]*\)/g, "").replace(/\bSPEC §\d+ lists\b/g, "Toggler exports") : v,
);

// The spec's server is "/", the install itself; examples need a full address.
spec.servers = [{ url: "https://toggler.example.com" }];

// Show the API token first where the session cookie also works.
for (const path of Object.values(spec.paths)) {
  for (const op of Object.values(path)) op.security?.sort((a, b) => ("apiToken" in b) - ("apiToken" in a));
}

writeFileSync(new URL(".vitepress/openapi.json", import.meta.url), JSON.stringify(spec));
