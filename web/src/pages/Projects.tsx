import { type FormEvent } from "react";
import { Link, useNavigate } from "react-router";
import { problemMessage } from "../api/client";
import { SLUG_PATTERN } from "../components/text";
import { can } from "../access";
import { ErrorText, LoadMore, usePaged, useSubmit } from "../load";
import { useSession } from "../session";
import { Button, CardTitle, Input, Label, PageTitle, card, empty, main, muted, page, withAside } from "../ui";

/** Every project, a page at a time, and a form to create one. */
export function ProjectsPage() {
  const { api, user } = useSession();
  const list = usePaged((cursor) => api.GET("/api/v1/projects", { params: { query: { cursor } } }), [api]);

  return (
    <section className={page}>
      <PageTitle>Projects</PageTitle>
      <div className={withAside}>
        <div className={main}>
          <ErrorText error={list.error} />
          {!list.items ? (
            !list.error && <p aria-busy="true">Loading…</p>
          ) : list.items.length === 0 ? (
            <p className={empty}>No projects yet. Create the first one below.</p>
          ) : (
            <ul aria-label="Projects" className="grid gap-4 sm:grid-cols-2">
              {list.items.map((p) => (
                <li
                  key={p.id}
                  className="relative grid gap-1 rounded-2xl border border-border bg-card p-5 shadow-xs transition-colors hover:border-primary/50"
                >
                  {/* The link covers the whole card. */}
                  <Link
                    to={`/projects/${p.key}`}
                    className="w-fit rounded text-base font-semibold text-title after:absolute after:inset-0 after:rounded-2xl"
                  >
                    {p.name}
                  </Link>
                  <code className={muted}>{p.key}</code>
                </li>
              ))}
            </ul>
          )}
          <LoadMore list={list} />
        </div>
        {can(user, "manage") && <CreateProject />}
      </div>
    </section>
  );
}

function CreateProject() {
  const { api } = useSession();
  const navigate = useNavigate();
  const { error, busy, submit } = useSubmit();

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const key = String(f.get("key"));
    const name = String(f.get("name") || "");
    void submit(async () => {
      const r = await api.POST("/api/v1/projects", { body: name ? { key, name } : { key } });
      if (!r.data) return problemMessage(r.error);
      navigate(`/projects/${r.data.key}`);
    });
  };

  return (
    <form className={card} onSubmit={onSubmit}>
      <CardTitle>New project</CardTitle>
      <Label>
        Key
        <Input name="key" required pattern={SLUG_PATTERN} title="Lowercase letters, digits and dashes" />
      </Label>
      <Label>
        Name
        <Input name="name" />
      </Label>
      <ErrorText error={error} />
      <Button type="submit" variant="primary" disabled={busy}>
        Create project
      </Button>
    </form>
  );
}
