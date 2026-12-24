import type { components } from "../api/schema";

export type FlagType = components["schemas"]["FlagType"];

/** A value being edited: the text in its editor ("true"/"false" for booleans). */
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

/** Parses editor text as a value of type t, as the server will check it. */
export function parseValue(t: FlagType, text: string): Parsed {
  switch (t) {
    case "boolean":
      return { ok: true, value: text === "true" };
    case "string":
      return { ok: true, value: text };
    case "number": {
      const n = Number(text.trim());
      if (text.trim() === "" || !Number.isFinite(n)) return { ok: false, error: "Enter a number, such as 50 or 2.5." };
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
