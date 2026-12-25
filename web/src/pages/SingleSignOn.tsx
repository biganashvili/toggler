import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { problemMessage, type LicenseState, type OIDCSettings, type SAMLSettings } from "../api/client";
import { ConfirmInline } from "../components/confirm";
import { CopyButton } from "../components/snippets";
import { ErrorText, useLoad, useSubmit } from "../load";
import { useSession } from "../session";
import { Button, CardTitle, Checkbox, Input, Label, PageTitle, Textarea, card, hint, muted, narrowPage, notice } from "../ui";

/** Admin only: the identity provider users may log in through (a paid feature). */
export function SingleSignOnPage({ license }: { license?: LicenseState }) {
  const { user } = useSession();
  const access = license?.features.find((f) => f.feature === "sso")?.access;
  return (
    <div className={narrowPage}>
      <PageTitle>Single sign-on</PageTitle>
      {user.role !== "admin" ? (
        <p>Only admins can set up single sign-on.</p>
      ) : access === "locked" ? (
        <p>
          Single sign-on is a paid feature. <Link to="/license">Install a license</Link> that covers it to let users log in through your
          identity provider.
        </p>
      ) : (
        access && <Settings readOnly={access === "read_only"} />
      )}
    </div>
  );
}

function Settings({ readOnly }: { readOnly: boolean }) {
  const { api } = useSession();
  const oidc = useLoad(() => api.GET("/api/v1/sso/oidc"), [api]);
  const saml = useLoad(() => api.GET("/api/v1/sso/saml"), [api]);
  return (
    <>
      <p className={muted}>
        Users log in through your identity provider, over OpenID Connect or SAML. The first time, they are matched to their Toggler user by
        email, which the provider must have verified. Anyone new becomes a member. Passwords keep working.
      </p>
      {readOnly && <p role="status" className={notice("warning")}>The license has expired: users who have logged in this way before still can, but nothing here can be changed.</p>}
      <ErrorText error={oidc.error} />
      {oidc.data && (
        <>
          <OIDCForm key={oidc.data.provider?.updated_at ?? "none"} settings={oidc.data} readOnly={readOnly} onChanged={oidc.reload} />
          {oidc.data.provider && !readOnly && (
            <RemoveProvider protocol="OpenID Connect" name={oidc.data.provider.name} remove={() => api.DELETE("/api/v1/sso/oidc")} onRemoved={oidc.reload} />
          )}
        </>
      )}
      <ErrorText error={saml.error} />
      {saml.data && (
        <>
          <SAMLForm key={`saml-${saml.data.provider?.updated_at ?? "none"}`} settings={saml.data} readOnly={readOnly} onChanged={saml.reload} />
          {saml.data.provider && !readOnly && (
            <RemoveProvider protocol="SAML" name={saml.data.provider.name} remove={() => api.DELETE("/api/v1/sso/saml")} onRemoved={saml.reload} />
          )}
        </>
      )}
    </>
  );
}

function OIDCForm({ settings: { provider, redirect_url }, readOnly, onChanged }: { settings: OIDCSettings; readOnly: boolean; onChanged: () => Promise<void> }) {
  const { api } = useSession();
  const { error, busy, submit } = useSubmit();
  const [issuer, setIssuer] = useState(provider?.issuer ?? "");
  // The stored secret is kept only for the issuer it was given for.
  const keepsSecret = provider !== null && issuer.trim() === provider.issuer;

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const secret = String(f.get("client_secret"));
    void submit(async () => {
      const r = await api.PUT("/api/v1/sso/oidc", {
        body: {
          name: String(f.get("name")).trim(),
          issuer: issuer.trim(),
          client_id: String(f.get("client_id")).trim(),
          ...(secret ? { client_secret: secret } : {}),
        },
      });
      if (!r.data) return problemMessage(r.error);
      await onChanged();
    });
  };

  return (
    <form className={card} onSubmit={onSubmit} aria-label="OpenID Connect provider">
      <CardTitle>OpenID Connect provider</CardTitle>
      <Label>
        Redirect URL
        <Input readOnly value={redirect_url} onFocus={(e) => e.currentTarget.select()} />
      </Label>
      <p className={hint}>Register this address with your provider. <CopyButton text={redirect_url} label="Copy redirect URL" /></p>
      <Label>
        Name
        <Input name="name" required maxLength={50} defaultValue={provider?.name} placeholder="Okta" disabled={readOnly} />
      </Label>
      <Label>
        Issuer URL
        <Input name="issuer" type="url" required value={issuer} onChange={(e) => setIssuer(e.target.value)} placeholder="https://login.example.com" disabled={readOnly} />
      </Label>
      <Label>
        Client ID
        <Input name="client_id" required defaultValue={provider?.client_id} autoComplete="off" disabled={readOnly} />
      </Label>
      <Label>
        Client secret
        <Input name="client_secret" type="password" autoComplete="new-password" required={!keepsSecret} disabled={readOnly} />
      </Label>
      {keepsSecret && <p className={hint}>Leave the secret empty to keep the current one.</p>}
      <ErrorText error={error} />
      {!readOnly && <Button type="submit" variant="primary" disabled={busy}>{provider ? "Save" : "Turn on OpenID Connect"}</Button>}
    </form>
  );
}

function SAMLForm({ settings: { provider, acs_url, sp_entity_id }, readOnly, onChanged }: { settings: SAMLSettings; readOnly: boolean; onChanged: () => Promise<void> }) {
  const { api } = useSession();
  const { error, busy, submit } = useSubmit();

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const metadata = String(f.get("metadata")).trim();
    void submit(async () => {
      const r = await api.PUT("/api/v1/sso/saml", {
        body: {
          name: String(f.get("name")).trim(),
          subject_attribute: String(f.get("subject_attribute")).trim(),
          trust_emails: f.get("trust_emails") !== null,
          ...(metadata ? { metadata } : {}),
        },
      });
      if (!r.data) return problemMessage(r.error);
      await onChanged();
    });
  };

  return (
    <form className={card} onSubmit={onSubmit} aria-label="SAML provider">
      <CardTitle>SAML provider</CardTitle>
      <Label>
        ACS URL
        <Input readOnly value={acs_url} onFocus={(e) => e.currentTarget.select()} />
      </Label>
      <Label>
        Entity ID
        <Input readOnly value={sp_entity_id} onFocus={(e) => e.currentTarget.select()} />
      </Label>
      <p className={hint}>
        Register both with your provider. <CopyButton text={acs_url} label="Copy ACS URL" /> <CopyButton text={sp_entity_id} label="Copy entity ID" />
      </p>
      <Label>
        Name
        <Input name="name" required maxLength={50} defaultValue={provider?.name} placeholder="Okta" disabled={readOnly} />
      </Label>
      <Label>
        Provider metadata (XML)
        <Textarea className="font-mono" name="metadata" rows={6} required={!provider} spellCheck={false} placeholder="<EntityDescriptor …" disabled={readOnly} />
      </Label>
      {provider && (
        <p className={hint}>
          Now set to {provider.entity_id}, whose signing certificate is valid until {new Date(provider.certificate_valid_until).toLocaleDateString()}. Leave
          the metadata empty to keep it.
        </p>
      )}
      <Label>
        Account ID attribute (optional)
        <Input name="subject_attribute" defaultValue={provider?.subject_attribute} autoComplete="off" disabled={readOnly} />
      </Label>
      <p className={hint}>Leave it empty if your provider sends a persistent NameID. It must hold an ID that never changes, not the email address.</p>
      <Label inline>
        <Checkbox name="trust_emails" defaultChecked={provider?.trust_emails ?? false} disabled={readOnly} />
        This provider only sends email addresses it has verified
      </Label>
      <p className={hint}>
        Without this, nobody new can log in unless the provider sends an <code>email_verified</code> attribute. Don't tick it if people can change their own
        address there: they could take over anyone's user.
      </p>
      <ErrorText error={error} />
      {!readOnly && <Button type="submit" variant="primary" disabled={busy}>{provider ? "Save" : "Turn on SAML"}</Button>}
    </form>
  );
}

function RemoveProvider({ protocol, name, remove, onRemoved }: { protocol: string; name: string; remove: () => Promise<{ response: Response; error?: unknown }>; onRemoved: () => Promise<void> }) {
  const { error, busy, submit } = useSubmit();
  const [confirming, setConfirming] = useState(false);
  const onConfirm = () =>
    submit(async () => {
      const r = await remove();
      if (!r.response.ok) return problemMessage(r.error);
      await onRemoved();
    });
  return (
    <>
      {confirming ? (
        <ConfirmInline label={`Confirm turning off ${protocol}`} confirm="Yes, turn off" busy={busy} onConfirm={onConfirm} onCancel={() => setConfirming(false)}>
          Nobody will be able to log in with {name}. Users without a password will need a password link.
        </ConfirmInline>
      ) : (
        <Button variant="danger" onClick={() => setConfirming(true)}>Turn off {protocol}</Button>
      )}
      <ErrorText error={error} />
    </>
  );
}
