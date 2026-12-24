import { type FormEvent } from "react";
import { Link, useNavigate } from "react-router";
import { problemMessage } from "../api/client";
import { SLUG_PATTERN } from "../components/text";
import { ErrorText, usePaged, useSubmit } from "../load";
import { useSession } from "../session";

/** Every project, a page at a time, and a form to create one. */
export function ProjectsPage() {
  const { api } = useSession();
  const list = usePaged((cursor) => api.GET("/api/v1/projects", { params: { query: { cursor } } }), [api]);

  return (
    <section className="page">
      <h1>Projects</h1>
      <ErrorText error={list.error} />
      {!list.items ? (
        !list.error && <p aria-busy="true">Loading…</p>
      ) : list.items.length === 0 ? (
        <p>No projects yet. Create the first one below.</p>
      ) : (
        <ul aria-label="Projects" className="plain">
          {list.items.map((p) => (
            <li key={p.id}>
              <Link to={`/projects/${p.key}`}>{p.name}</Link>
            </li>
          ))}
        </ul>
      )}
      {list.loadMore && (
        <button type="button" onClick={list.loadMore} disabled={list.loadingMore}>
          Load more
        </button>
      )}
      <CreateProject />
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
    <form className="card" onSubmit={onSubmit}>
      <h2>New project</h2>
      <label>
        Key
        <input name="key" required pattern={SLUG_PATTERN} title="Lowercase letters, digits and dashes" />
      </label>
      <label>
        Name
        <input name="name" />
      </label>
      <ErrorText error={error} />
      <button type="submit" disabled={busy}>Create project</button>
    </form>
  );
}
