import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { problemMessage, type Flag } from "../api/client";
import { DEFAULT_STALE_DAYS, isStale, StaleBadge } from "../components/usage";
import { parseValue, showValue, toText, ValueEditor, type FlagType } from "../components/values";
import { ErrorText, usePaged, useSubmit } from "../load";
import { useSession } from "../session";
import { ordered, useProject } from "./Project";

/** The project's flags with a value column per environment, searchable. */
export function FlagsPage() {
  const { api } = useSession();
  const { project } = useProject();
  const envs = ordered(project);
  const [search, setSearch] = useState("");
  const [archived, setArchived] = useState(false);
  const [usage, setUsage] = useState<"all" | "stale" | "used">("all");
  const [staleText, setStaleText] = useState(String(DEFAULT_STALE_DAYS));
  const staleInput = Number(staleText);
  const staleValid = Number.isInteger(staleInput) && staleInput >= 1;
  // While the threshold is being typed, keep using the last valid one.
  const [staleDays, setStaleDays] = useState(DEFAULT_STALE_DAYS);
  const stale = usage === "all" ? undefined : usage === "stale";
  const list = usePaged(
    (cursor) =>
      api.GET("/api/v1/projects/{project}/flags", {
        params: {
          path: { project: project.key },
          query: { cursor, archived, search: search || undefined, ...(stale !== undefined && { stale, stale_days: staleDays }) },
        },
      }),
    [api, project.key, archived, search, stale, stale !== undefined && staleDays],
  );

  return (
    <>
      <div className="toolbar">
        <input type="search" aria-label="Search flags" placeholder="Search by key or name" value={search} onChange={(e) => setSearch(e.target.value)} />
        <label className="inline">
          <input type="checkbox" checked={archived} onChange={(e) => setArchived(e.target.checked)} />
          Show archived flags
        </label>
        {!archived && (
          <>
            <label className="inline">
              Usage
              <select value={usage} onChange={(e) => setUsage(e.target.value as typeof usage)}>
                <option value="all">All flags</option>
                <option value="stale">Stale only</option>
                <option value="used">In use only</option>
              </select>
            </label>
            <label className="inline">
              Stale after
              <input
                type="number"
                min={1}
                step={1}
                value={staleText}
                aria-invalid={!staleValid}
                onChange={(e) => {
                  setStaleText(e.target.value);
                  const n = Number(e.target.value);
                  if (Number.isInteger(n) && n >= 1) setStaleDays(n);
                }}
              />
              days without evaluations
            </label>
          </>
        )}
      </div>
      <ErrorText error={list.error} />
      {!list.items ? (
        !list.error && <p aria-busy="true">Loading…</p>
      ) : list.items.length === 0 ? (
        <p>{search || stale !== undefined ? "No flags match." : archived ? "No archived flags." : "No flags yet."}</p>
      ) : (
        <table aria-label="Flags">
          <thead>
            <tr>
              <th>Flag</th>
              {envs.map((e) => (
                <th key={e.id}>{e.name}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {list.items.map((f) => (
              <tr key={f.id}>
                <td>
                  <Link to={`/projects/${project.key}/flags/${f.key}`}>{f.key}</Link>
                  {isStale(f, staleDays) && <StaleBadge days={staleDays} />}
                  {f.name !== f.key && <span className="muted">{f.name}</span>}
                </td>
                {envs.map((e) => (
                  <td key={e.id} className="value">{showValue(f.type, f.values[e.key])}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {list.loadMore && (
        <button type="button" onClick={list.loadMore} disabled={list.loadingMore}>
          Load more
        </button>
      )}
      {!archived && envs.length === 0 && (
        <p>
          Flags need an environment to hold their values. <Link to={`/projects/${project.key}/environments`}>Create an environment</Link> first.
        </p>
      )}
      {!archived && envs.length > 0 && <CreateFlag onCreated={(f) => list.add(f, (a, b) => a.key.localeCompare(b.key))} />}
    </>
  );
}

function CreateFlag({ onCreated }: { onCreated: (f: Flag) => void }) {
  const { api } = useSession();
  const { project } = useProject();
  const [type, setType] = useState<FlagType>("boolean");
  const [text, setText] = useState(toText("boolean", false));
  const { error, setError, busy, submit } = useSubmit();

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = e.currentTarget;
    const f = new FormData(form);
    const parsed = parseValue(type, text);
    if (!parsed.ok) return setError(parsed.error);
    const key = String(f.get("key"));
    const name = String(f.get("name") || "");
    void submit(async () => {
      const r = await api.POST("/api/v1/projects/{project}/flags", {
        params: { path: { project: project.key } },
        body: { key, type, value: parsed.value, ...(name && { name }) },
      });
      if (!r.data) return problemMessage(r.error);
      onCreated(r.data);
      form.reset();
      setType("boolean");
      setText(toText("boolean", false));
    });
  };

  return (
    <form className="card" onSubmit={onSubmit}>
      <h2>New flag</h2>
      <p className="muted">The initial value goes to every environment, protected ones included, without approval.</p>
      <label>
        Key
        <input name="key" required pattern="[A-Za-z0-9][A-Za-z0-9_.\-]{0,99}" title="Letters, digits, dots, dashes and underscores" />
      </label>
      <label>
        Name
        <input name="name" />
      </label>
      <label>
        Type
        <select
          value={type}
          onChange={(e) => {
            const t = e.target.value as FlagType;
            setType(t);
            setText(t === "object" ? "" : toText(t, undefined));
          }}
        >
          <option value="boolean">Boolean</option>
          <option value="string">Text</option>
          <option value="number">Number</option>
          <option value="object">JSON object</option>
        </select>
      </label>
      <ValueEditor type={type} label="Initial value" text={text} onText={setText} />
      <ErrorText error={error} />
      <button type="submit" disabled={busy}>Create flag</button>
    </form>
  );
}
