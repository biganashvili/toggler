import { defineConfig } from "vitepress";
import { TAGS } from "./tags.mjs";

const repo = "https://github.com/biganashvili/toggler";

export default defineConfig({
  title: "Toggler",
  description: "The simplest self-hosted feature flag service.",
  base: "/toggler/",
  cleanUrls: true,
  // The API pages' heading is a template, which can't be their title.
  transformPageData: (page) => (page.params?.title ? { title: page.params.title } : undefined),
  srcExclude: ["README.md"],
  // The quickstart's own server; everything else must resolve.
  ignoreDeadLinks: [/^http:\/\/localhost/],
  themeConfig: {
    nav: [
      { text: "Quickstart", link: "/quickstart" },
      { text: "Concepts", link: "/concepts" },
      { text: "API reference", link: "/api/" },
    ],
    sidebar: [
      {
        text: "Start here",
        items: [
          { text: "Quickstart", link: "/quickstart" },
          { text: "Concepts", link: "/concepts" },
        ],
      },
      {
        text: "Use flags in your app",
        items: [
          { text: "Go", link: "/providers/go" },
          { text: "Node.js", link: "/providers/node" },
          { text: "Java", link: "/providers/java" },
          { text: "Other languages (OFREP)", link: "/providers/ofrep" },
          { text: "Outages and events", link: "/providers/behavior" },
        ],
      },
      {
        text: "Run Toggler",
        items: [
          { text: "Install and configure", link: "/operate/install" },
          { text: "Load balancers", link: "/operate/load-balancers" },
          { text: "Capacity", link: "/operate/capacity" },
          { text: "Upgrade and back up", link: "/operate/upgrade-backup" },
          { text: "Single sign-on", link: "/operate/single-sign-on" },
          { text: "User provisioning", link: "/operate/user-provisioning" },
          { text: "Audit export and retention", link: "/operate/audit-export" },
          { text: "Custom roles", link: "/operate/custom-roles" },
        ],
      },
      {
        text: "API reference",
        collapsed: true,
        items: [
          { text: "Overview", link: "/api/" },
          ...Object.entries(TAGS).map(([tag, text]) => ({ text, link: `/api/${tag}` })),
        ],
      },
    ],
    outline: [2, 3],
    search: { provider: "local" },
    socialLinks: [{ icon: "github", link: repo }],
    editLink: { pattern: `${repo}/edit/main/docs/site/:path` },
  },
});
