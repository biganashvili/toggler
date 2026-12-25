import type { ComponentProps, ReactNode } from "react";

// The UI's building blocks: native elements in TailGrids' styles (MIT, see
// LICENSE-tailgrids.md). TailGrids' own components wrap react-aria; plain
// elements do all this UI needs, with no dependency.

export const cx = (...classes: (string | false | undefined)[]) => classes.filter(Boolean).join(" ");

// Layout.
export const page = "grid max-w-6xl grid-cols-[minmax(0,1fr)] gap-6";
/** For pages of forms and prose, which are hard to read when wide. */
export const narrowPage = "grid max-w-3xl grid-cols-[minmax(0,1fr)] gap-6";
/** A list with the form that adds to it: beside it if there is room. */
export const withAside = "grid grid-cols-[minmax(0,1fr)] items-start gap-6 xl:grid-cols-[minmax(0,1fr)_20rem]";
export const main = "grid grid-cols-[minmax(0,1fr)] gap-4";
export const row = "flex flex-wrap items-center gap-3";
export const card = "grid grid-cols-[minmax(0,1fr)] content-start gap-4 rounded-2xl border border-border bg-card p-5 shadow-xs";

// Text.
export const muted = "text-muted-foreground";
export const hint = "text-xs leading-5 text-muted-foreground";
/** What a list says when it has nothing in it. */
export const empty = "rounded-2xl border border-dashed border-input px-5 py-10 text-center text-muted-foreground";

const TONES = {
  neutral: "border-border bg-muted text-foreground",
  success: "border-success/25 bg-success/10 text-success",
  warning: "border-warning/30 bg-warning/10 text-warning",
  danger: "border-destructive/25 bg-destructive/10 text-destructive",
};
export type Tone = keyof typeof TONES;

/** A message in a tinted box. */
export const notice = (tone: Tone) => cx("rounded-lg border px-4 py-3", TONES[tone]);

export function Badge({ tone = "neutral", className, ...props }: ComponentProps<"span"> & { tone?: Tone }) {
  return (
    <span
      className={cx("inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-xs font-medium whitespace-nowrap", TONES[tone], className)}
      {...props}
    />
  );
}

export function PageTitle(props: ComponentProps<"h1">) {
  return <h1 className="text-2xl font-semibold tracking-tight text-title" {...props} />;
}

export function CardTitle({ level: Heading = "h2", ...props }: ComponentProps<"h2"> & { level?: "h2" | "h3" }) {
  return <Heading className="text-base font-semibold text-title" {...props} />;
}

const BUTTONS = {
  primary: "bg-primary text-primary-foreground shadow-xs hover:bg-primary/85",
  default: "border border-border bg-card text-title shadow-xs hover:bg-accent",
  danger: "border border-destructive/30 bg-card text-destructive shadow-xs hover:bg-destructive/10",
};
type ButtonLook = { variant?: keyof typeof BUTTONS; /** As wide as its container. */ wide?: boolean };

/** The look of a button, for links that act like one. */
export const buttonLook = ({ variant = "default", wide }: ButtonLook = {}) =>
  cx(
    "inline-flex h-9 cursor-pointer items-center justify-center gap-2 rounded-lg px-3.5 text-sm font-medium whitespace-nowrap transition-colors disabled:cursor-not-allowed disabled:opacity-50",
    BUTTONS[variant],
    wide ? "w-full" : "w-fit",
  );

export function Button({ variant, wide, type = "button", ...props }: Omit<ComponentProps<"button">, "className"> & ButtonLook) {
  return <button type={type} className={buttonLook({ variant, wide })} {...props} />;
}

/** A form field: its label's text, then the control. */
export function Label({ inline, ...props }: Omit<ComponentProps<"label">, "className"> & { /** Text and control on one line. */ inline?: boolean }) {
  return (
    <label className={cx("text-sm font-medium text-title", inline ? "inline-flex min-h-9 items-center gap-2" : "grid content-start gap-1.5")} {...props} />
  );
}

const control =
  "w-full min-w-0 rounded-lg border border-input bg-card px-3 text-sm font-normal text-title transition-colors placeholder:text-muted-foreground read-only:bg-muted focus-visible:border-ring focus-visible:outline-3 focus-visible:outline-offset-0 focus-visible:outline-ring/25 aria-invalid:border-destructive disabled:cursor-not-allowed disabled:opacity-60";

export function Input({ className, ...props }: ComponentProps<"input">) {
  return <input className={cx(control, "h-9", className)} {...props} />;
}

export function Textarea({ className, ...props }: ComponentProps<"textarea">) {
  return <textarea className={cx(control, "py-2", className)} {...props} />;
}

export function Select({ children, ...props }: Omit<ComponentProps<"select">, "className">) {
  return (
    <span className="relative block min-w-0">
      {/* A select is never read-only, but matches :read-only; keep its background. */}
      <select className={cx(control, "h-9 cursor-pointer appearance-none truncate bg-card! pr-9")} {...props}>
        {children}
      </select>
      <svg
        aria-hidden="true"
        viewBox="0 0 16 16"
        className="pointer-events-none absolute top-2.5 right-3 size-4 fill-none stroke-muted-foreground stroke-[1.5]"
      >
        <path d="m4 6 4 4 4-4" />
      </svg>
    </span>
  );
}

export function Checkbox(props: Omit<ComponentProps<"input">, "type" | "className">) {
  return <input type="checkbox" className="size-4 shrink-0 cursor-pointer accent-primary disabled:cursor-not-allowed" {...props} />;
}

/** A checkbox that looks and is announced as an on/off switch. */
export function Switch(props: Omit<ComponentProps<"input">, "type" | "className" | "role">) {
  return (
    <input
      type="checkbox"
      role="switch"
      className="relative h-6 w-11 shrink-0 cursor-pointer appearance-none rounded-full bg-input transition-colors before:absolute before:top-0.5 before:left-0.5 before:size-5 before:rounded-full before:bg-white before:shadow-sm before:transition-transform checked:bg-primary checked:before:translate-x-5 disabled:cursor-not-allowed disabled:opacity-50 forced-colors:appearance-auto"
      {...props}
    />
  );
}

/** A table in a card, which scrolls sideways when it doesn't fit. */
export function Table({ children, ...props }: Omit<ComponentProps<"table">, "className">) {
  return (
    <div className="relative overflow-x-auto rounded-2xl border border-border bg-card shadow-xs">
      <table
        className="w-full text-left [&_tbody_tr]:border-t [&_tbody_tr]:border-border [&_tbody_tr:hover]:bg-accent [&_td]:px-4 [&_td]:py-3 [&_th]:px-4 [&_th]:py-2.5 [&_th]:text-xs [&_th]:font-medium [&_th]:whitespace-nowrap [&_th]:text-muted-foreground [&_thead]:bg-muted/60"
        {...props}
      >
        {children}
      </table>
    </div>
  );
}

/** The second, quieter line of a table cell. */
export function Sub({ children }: { children: ReactNode }) {
  return <span className="block text-xs leading-5 text-muted-foreground">{children}</span>;
}
