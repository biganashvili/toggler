// The navigation's icons, drawn on a 20 by 20 grid. Decoration only: each
// stands beside its text.

const PATHS = {
  projects: "M3 5.5h5l1.5 2H17v8H3z",
  changes: "M6 4v12m0-12L3.5 6.5M6 4l2.5 2.5M14 16V4m0 12-2.5-2.5M14 16l2.5-2.5",
  audit: "M5 3h10v14H5zM8 7h4M8 10h4M8 13h2",
  users: "M8 9.5a3 3 0 1 0 0-6 3 3 0 0 0 0 6ZM2.5 16.5c0-3 2.5-4.5 5.5-4.5s5.5 1.5 5.5 4.5M13 4a3 3 0 0 1 0 5.500M15 12.500c1.600.6 2.500 2 2.500 4",
  roles: "M10 2.500 16 5v5c0 3.500-2.500 6-6 7.500-3.500-1.500-6-4-6-7.500V5zM7.500 10l1.800 1.800L12.700 8.200",
  sso: "M12.500 10H3m6-3.500L12.500 10 9 13.500M11 3.500h5.500v13H11",
  provisioning: "M16 8a6.500 6.500 0 0 0-12-1.500M4 3v3.500h3.500M4 12a6.500 6.500 0 0 0 12 1.500m0 3.500v-3.500h-3.500",
  tokens: "M7 13.500a3.500 3.500 0 1 0 0-7 3.500 3.500 0 0 0 0 7ZM10.500 10H17v3M14 10v2",
  license: "M10 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8ZM7.500 11.500 6.500 17l3.500-2 3.500 2-1-5.500",
  menu: "M3 5.500h14M3 10h14M3 14.500h14",
};

export function Icon({ name }: { name: keyof typeof PATHS }) {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 20 20"
      className="size-5 shrink-0 fill-none stroke-current stroke-[1.5]"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d={PATHS[name]} />
    </svg>
  );
}

/** The logo: a switch that is on, and the name. */
export function Brand() {
  return (
    <span className="inline-flex items-center gap-2.5 text-lg font-semibold tracking-tight text-title">
      <svg aria-hidden="true" viewBox="0 0 28 18" className="h-4.5 w-7">
        <rect width="28" height="18" rx="9" className="fill-primary" />
        <circle cx="19" cy="9" r="6" className="fill-white" />
      </svg>
      Toggler
    </span>
  );
}
