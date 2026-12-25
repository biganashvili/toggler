import type { FlagType } from "../api/client";
import { Badge, Input, Label, Switch, Textarea } from "../ui";

export type { FlagType };

/** Editor text parsed as a value: the value, or why it isn't one. */
type Parsed = { ok: true; value: unknown } | { ok: false; error: string };

/** The editor text for a value of type t. */
export function toText(t: FlagType, value: unknown): string {
  switch (t) {
    case "boolean":
      return value === true ? "true" : "false";
    case "string":
      return typeof value === "string" ? value : "";
    case "number":
      return typeof value === "number" ? String(value) : "";
    case "object":
      return value === undefined ? "{}" : JSON.stringify(value, null, 2);
  }
}

const JSON_NUMBER = /^-?(0|[1-9]\d*)(\.\d+)?([eE][+-]?\d+)?$/;

/** Parses editor text as a value of type t, as the server will check it. */
export function parseValue(t: FlagType, text: string): Parsed {
  switch (t) {
    case "boolean":
      return { ok: true, value: text === "true" };
    case "string":
      return { ok: true, value: text };
    case "number": {
      // JSON's number syntax, as the server reads it: no hex, no 1_000.
      const t = text.trim();
      const n = Number(t);
      if (!JSON_NUMBER.test(t) || !Number.isFinite(n)) return { ok: false, error: "Enter a number, such as 50, -2.5 or 1e3." };
      return { ok: true, value: n };
    }
    case "object": {
      let v: unknown;
      try {
        v = JSON.parse(text);
      } catch (e) {
        return { ok: false, error: `This is not valid JSON: ${(e as Error).message}` };
      }
      if (v === null || typeof v !== "object" || Array.isArray(v)) return { ok: false, error: 'Enter a JSON object, such as {"seats": 5}.' };
      return { ok: true, value: v };
    }
  }
}

/** A value as one short line, for tables and messages. */
export function showValue(t: FlagType | undefined, value: unknown): string {
  if (value === undefined) return "—";
  if (t === "boolean" || typeof value === "boolean") return value ? "On" : "Off";
  if (typeof value === "string") return value;
  return JSON.stringify(value);
}

/** A value in a table cell: on or off as a badge, anything else as code. */
export function ValueCell({ type, value }: { type: FlagType; value: unknown }) {
  const text = showValue(type, value);
  if (type === "boolean" && value !== undefined) return <Badge tone={value ? "success" : "neutral"}>{text}</Badge>;
  return (
    <code className="block max-w-40 truncate text-title" title={text}>
      {text}
    </code>
  );
}

/**
 * Edits a value of type t: a switch, a text field, a number field, or a JSON
 * text area. It reports text; parseValue checks it. An invalid value says why.
 */
export function ValueEditor({
  type,
  label,
  text,
  onText,
  disabled,
}: {
  type: FlagType;
  label: string;
  text: string;
  onText: (text: string) => void;
  disabled?: boolean;
}) {
  if (type === "boolean") {
    return (
      <label className="inline-flex w-fit items-center gap-3 font-medium text-title">
        <Switch aria-label={label} checked={text === "true"} onChange={(e) => onText(e.target.checked ? "true" : "false")} disabled={disabled} />
        <span>{text === "true" ? "On" : "Off"}</span>
      </label>
    );
  }
  const parsed = parseValue(type, text);
  const hint = !parsed.ok && text !== "" ? parsed.error : undefined;
  return (
    <Label>
      {label}
      {type === "object" ? (
        <Textarea
          className="font-mono"
          rows={5}
          spellCheck={false}
          value={text}
          onChange={(e) => onText(e.target.value)}
          disabled={disabled}
          aria-invalid={!!hint}
        />
      ) : (
        <Input
          inputMode={type === "number" ? "decimal" : undefined}
          value={text}
          onChange={(e) => onText(e.target.value)}
          disabled={disabled}
          aria-invalid={!!hint}
        />
      )}
      {hint && <span className="text-xs font-normal text-destructive">{hint}</span>}
    </Label>
  );
}
