// Turns api/openapi.yaml into the JSON the API reference pages render, so
// the reference always matches the contract the server is tested against.
import { readFileSync, writeFileSync } from "node:fs";
import { parse } from "yaml";

const spec = parse(readFileSync(new URL("../../api/openapi.yaml", import.meta.url), "utf8"));
// The spec's server is "/", the install itself; examples need a full address.
spec.servers = [{ url: "https://toggler.example.com" }];
writeFileSync(new URL(".vitepress/openapi.json", import.meta.url), JSON.stringify(spec));
