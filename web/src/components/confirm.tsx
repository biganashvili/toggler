import type { ReactNode } from "react";
import { Button, row } from "../ui";

/**
 * The second step of a destructive action: the question, with a "Yes, …"
 * button and Cancel, in a group named label for screen readers.
 */
export function ConfirmInline(props: {
  label: string;
  confirm: string;
  busy: boolean;
  onConfirm: () => Promise<void>;
  onCancel: () => void;
  children: ReactNode;
}) {
  return (
    <span
      role="group"
      aria-label={props.label}
      className="grid justify-items-start gap-3 rounded-lg border border-destructive/25 bg-destructive/5 p-3 whitespace-normal"
    >
      <span className="text-title">{props.children}</span>
      <span className={row}>
        <Button variant="danger" onClick={() => void props.onConfirm()} disabled={props.busy}>
          {props.confirm}
        </Button>
        <Button onClick={props.onCancel}>Cancel</Button>
      </span>
    </span>
  );
}
