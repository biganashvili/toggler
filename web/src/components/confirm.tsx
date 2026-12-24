import type { ReactNode } from "react";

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
    <span role="group" aria-label={props.label}>
      {props.children}{" "}
      <button type="button" className="danger" onClick={() => void props.onConfirm()} disabled={props.busy}>
        {props.confirm}
      </button>
      <button type="button" onClick={props.onCancel}>
        Cancel
      </button>
    </span>
  );
}
