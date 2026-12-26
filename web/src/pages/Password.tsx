import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { problemMessage } from "../api/client";
import { PASSWORDS_DIFFER, chosenPassword } from "../Auth";
import { ErrorText, useSubmit } from "../load";
import { useSession } from "../session";
import { Button, Input, Label, PageTitle, card, cx, muted, narrowPage, notice } from "../ui";

/** Changes the signed-in user's own password. */
export function PasswordPage() {
  const { api, user } = useSession();
  const { error, setError, busy, submit } = useSubmit();
  const [changed, setChanged] = useState(false);

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = e.currentTarget;
    const f = new FormData(form);
    const password = chosenPassword(f);
    setChanged(false);
    if (password === undefined) {
      setError(PASSWORDS_DIFFER);
      return;
    }
    void submit(async () => {
      const r = await api.POST("/api/v1/me/password", {
        body: { current_password: String(f.get("current")), new_password: password },
      });
      if (!r.response.ok) return problemMessage(r.error);
      form.reset();
      setChanged(true);
    });
  };

  return (
    <div className={narrowPage}>
      <PageTitle>Change password</PageTitle>
      <p className={muted}>
        You will be logged out everywhere else. Your <Link to="/tokens">API tokens</Link> keep working: revoke any that may have leaked.
      </p>
      <form className={cx(card, "max-w-md")} onSubmit={onSubmit}>
        {/* Tells password managers whose password this is. */}
        <input type="hidden" name="username" autoComplete="username" value={user.email} />
        <Label>
          Current password
          <Input name="current" type="password" autoComplete="current-password" required />
        </Label>
        <Label>
          New password (at least 12 characters)
          <Input name="password" type="password" autoComplete="new-password" minLength={12} required />
        </Label>
        <Label>
          Confirm new password
          <Input name="confirm" type="password" autoComplete="new-password" minLength={12} required />
        </Label>
        <ErrorText error={error} />
        {changed && (
          <p role="status" className={notice("success")}>
            Your password is changed.
          </p>
        )}
        <div>
          <Button type="submit" variant="primary" disabled={busy}>
            Change password
          </Button>
        </div>
      </form>
    </div>
  );
}
