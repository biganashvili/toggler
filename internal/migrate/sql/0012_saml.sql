-- The SAML identity provider users may log in through: at most one (#35).
CREATE TABLE saml_providers (
    id                uuid PRIMARY KEY,
    tenant_id         uuid NOT NULL UNIQUE REFERENCES tenants (id),
    name              text NOT NULL,        -- shown on the login button
    metadata          text NOT NULL,        -- the provider's own XML: its address and signing certificates
    subject_attribute text NOT NULL,        -- names the account; '' for the NameID
    trust_emails      boolean NOT NULL,     -- the admin vouches that the provider verifies emails
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

-- Assertions that have logged someone in, until they expire: each counts once.
CREATE TABLE saml_used_assertions (
    tenant_id    uuid NOT NULL REFERENCES tenants (id),
    assertion_id text NOT NULL,
    expires_at   timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, assertion_id)
);
