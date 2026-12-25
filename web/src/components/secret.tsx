import { CopyButton } from "./snippets";
import { Button, Input, cx, notice, row } from "../ui";

/**
 * A secret the server returns once (a new key, token or password link):
 * shown with copy buttons until the user says they've stored it.
 */
export function ShownOnce({
  title,
  label,
  value,
  note,
  copies,
  onDone,
}: {
  /** Names the panel, e.g. "New SDK key". */
  title: string;
  /** Names the field holding the value, e.g. "SDK key". */
  label: string;
  value: string;
  /** What follows "Copy this … now." */
  note: React.ReactNode;
  /** Copy buttons; the first copies the value itself. */
  copies: { label: string; text: string }[];
  onDone: () => void;
}) {
  return (
    <div className={cx("grid gap-3", notice("warning"))} role="region" aria-label={title}>
      <p className="text-title">{note}</p>
      <Input className="font-mono" readOnly value={value} aria-label={label} onFocus={(e) => e.currentTarget.select()} />
      <div className={row}>
        {copies.map((c) => (
          <CopyButton key={c.label} text={c.text} label={c.label} />
        ))}
        <span className="flex-1" />
        <Button onClick={onDone}>
          I've stored it
        </Button>
      </div>
    </div>
  );
}
