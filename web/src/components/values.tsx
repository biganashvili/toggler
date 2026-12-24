import type { FlagType } from "../api/client";

export type { FlagType };

/** Editor text parsed as a value: the value, or why it isn't one. */
export type Parsed = { ok: true; value: unknown } | { ok: false; error: string };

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
      if (v === null || typeof v !== "object" || Array.isArray(v))
        return { ok: false, error: 'Enter a JSON object, such as {"seats": 5}.' };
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
      <label className="switch">
        <input
          type="checkbox"
          role="switch"
          aria-label={label}
          checked={text === "true"}
          onChange={(e) => onText(e.target.checked ? "true" : "false")}
          disabled={disabled}
        />
        <span>{text === "true" ? "On" : "Off"}</span>
      </label>
    );
  }
  const parsed = parseValue(type, text);
  const hint = !parsed.ok && text !== "" ? parsed.error : undefined;
  return (
    <label>
      {label}
      {type === "object" ? (
        <textarea rows={5} spellCheck={false} value={text} onChange={(e) => onText(e.target.value)} disabled={disabled} aria-invalid={!!hint} />
      ) : (
        <input
          inputMode={type === "number" ? "decimal" : undefined}
          value={text}
          onChange={(e) => onText(e.target.value)}
          disabled={disabled}
          aria-invalid={!!hint}
        />
      )}
      {hint && <span className="hint error">{hint}</span>}
    </label>
  );
}
