import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { problemMessage, type Flag } from "../api/client";
import { DEFAULT_STALE_DAYS, isStale, StaleBadge } from "../components/usage";
import { parseValue, toText, ValueCell, ValueEditor, type FlagType } from "../components/values";
import { can } from "../access";
import { ErrorText, LoadMore, usePaged, useSubmit } from "../load";
import { useSession } from "../session";
import { ordered, useProject } from "./Project";
import { Button, CardTitle, Checkbox, Input, Label, Select, Sub, Table, card, empty, main, muted, row, withAside } from "../ui";

/** The project's flags with a value column per environment, searchable. */
export function FlagsPage() {
  const { api, user } = useSession();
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

  const mayCreate = !archived && envs.length > 0 && can(user, "manage", project.key);

  return (
    <div className={mayCreate ? withAside : main}>
      <div className={main}>
        <div className={row}>
          <span className="min-w-60 flex-1">
            <Input
              type="search"
              aria-label="Search flags"
              placeholder="Search by key or name"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </span>
          <Label inline>
            <Checkbox checked={archived} onChange={(e) => setArchived(e.target.checked)} />
            Show archived flags
          </Label>
          {!archived && (
            <>
              <Label inline>
                Usage
                <Select value={usage} onChange={(e) => setUsage(e.target.value as typeof usage)}>
                  <option value="all">All flags</option>
                  <option value="stale">Stale only</option>
                  <option value="used">In use only</option>
                </Select>
              </Label>
              <Label inline>
                Stale after
                <Input
                  className="max-w-20"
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
              </Label>
            </>
          )}
        </div>
        <ErrorText error={list.error} />
        {!list.items ? (
          !list.error && <p aria-busy="true">Loading…</p>
        ) : list.items.length === 0 ? (
          <p className={empty}>{search || stale !== undefined ? "No flags match." : archived ? "No archived flags." : "No flags yet."}</p>
        ) : (
          <Table aria-label="Flags">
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
                  <td className="whitespace-nowrap">
                    <Link to={`/projects/${project.key}/flags/${f.key}`}>{f.key}</Link>
                    {isStale(f, staleDays) && (
                      <span className="ml-2">
                        <StaleBadge days={staleDays} />
                      </span>
                    )}
                    {f.name !== f.key && <Sub>{f.name}</Sub>}
                  </td>
                  {envs.map((e) => (
                    <td key={e.id}>
                      <ValueCell type={f.type} value={f.values[e.key]} />
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </Table>
        )}
        <LoadMore list={list} />
        {!archived && envs.length === 0 && (
          <p>
            Flags need an environment to hold their values. <Link to={`/projects/${project.key}/environments`}>Create an environment</Link> first.
          </p>
        )}
      </div>
      {mayCreate && <CreateFlag onCreated={(f) => list.add(f, (a, b) => a.key.localeCompare(b.key))} />}
    </div>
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
    <form className={card} onSubmit={onSubmit}>
      <CardTitle>New flag</CardTitle>
      <p className={muted}>The initial value goes to every environment, protected ones included, without approval.</p>
      <Label>
        Key
        <Input name="key" required pattern="[A-Za-z0-9][A-Za-z0-9_.\-]{0,99}" title="Letters, digits, dots, dashes and underscores" />
      </Label>
      <Label>
        Name
        <Input name="name" />
      </Label>
      <Label>
        Type
        <Select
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
        </Select>
      </Label>
      <div className="grid gap-1.5">
        {/* A switch shows only On or Off; its name is for screen readers. */}
        {type === "boolean" && (
          <span aria-hidden="true" className="font-medium text-title">
            Initial value
          </span>
        )}
        <ValueEditor type={type} label="Initial value" text={text} onText={setText} />
      </div>
      <ErrorText error={error} />
      <Button type="submit" variant="primary" disabled={busy}>
        Create flag
      </Button>
    </form>
  );
}
