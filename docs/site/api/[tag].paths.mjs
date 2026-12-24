import { readFileSync } from "node:fs";
import { TAGS } from "../.vitepress/tags.mjs";

const spec = JSON.parse(readFileSync(new URL("../.vitepress/openapi.json", import.meta.url), "utf8"));

export default {
  paths() {
    // An operation under a tag without a page would silently go undocumented.
    const used = new Set(Object.values(spec.paths).flatMap((p) => Object.values(p)).flatMap((op) => op.tags ?? []));
    const missing = [...used].filter((t) => !(t in TAGS));
    if (missing.length) throw new Error(`no API reference page for tags: ${missing} (.vitepress/tags.mjs)`);
    return Object.entries(TAGS).map(([tag, title]) => ({ params: { tag, title } }));
  },
};
