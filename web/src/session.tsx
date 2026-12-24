import { createContext, useCallback, useContext, useEffect, useRef, useState } from "react";
import { problemMessage, type Api, type User } from "./api/client";

export const UNREACHABLE = "Can't reach the server. Check that it is running, then reload the page.";

/** The signed-in user and the API client, for every page of the shell. */
export const Session = createContext<{ api: Api; user: User } | undefined>(undefined);

export function useSession() {
  const s = useContext(Session);
  if (!s) throw new Error("useSession outside the signed-in shell");
  return s;
}

/** What an API call returns: data, or an error body and the response. */
type Result<T> = { data?: T; error?: unknown; response: Response };

/**
 * Loads data for a page. error is a message to show; reload loads again.
 * load is re-run whenever deps change.
 */
export function useLoad<T>(load: () => Promise<Result<T>>, deps: unknown[]) {
  const [state, setState] = useState<{ data?: T; error?: string; loading: boolean }>({ loading: true });
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const run = useCallback(load, deps);
  // Only the latest load may land: typing a search starts a load per key,
  // and an earlier answer arriving late must not replace a later one.
  const latest = useRef(0);
  const reload = useCallback(async () => {
    const n = ++latest.current;
    setState((s) => ({ ...s, loading: true }));
    let next: typeof state;
    try {
      const r = await run();
      next = r.data !== undefined ? { data: r.data, loading: false } : { error: problemMessage(r.error), loading: false };
    } catch {
      next = { error: UNREACHABLE, loading: false };
    }
    if (n === latest.current) setState(next);
  }, [run]);
  useEffect(() => {
    void reload();
  }, [reload]);
  const setData = useCallback((update: (d: T) => T) => setState((s) => (s.data === undefined ? s : { ...s, data: update(s.data) })), []);
  return { ...state, reload, setData };
}

type Page<T> = { items: T[]; next_cursor: string | null };

/**
 * Loads a paged list: the first page whenever deps change, then more on
 * request. add puts a new item in place, ordered by order.
 */
export function usePaged<T>(load: (cursor?: string) => Promise<Result<Page<T>>>, deps: unknown[]) {
  const first = useLoad(() => load(), deps);
  const [more, setMore] = useState<{ items: T[]; next: string | null; of?: Page<T> }>({ items: [], next: null });
  const loading = useSubmit();
  // More pages belong to the first page they followed; a new first page
  // (new deps) starts over.
  const extra = more.of === first.data ? more : { items: [], next: null };
  const items = first.data ? [...first.data.items, ...extra.items] : undefined;
  const next = extra.items.length ? extra.next : (first.data?.next_cursor ?? null);
  const loadMore = next
    ? () =>
        loading.submit(async () => {
          const r = await load(next);
          if (!r.data) return problemMessage(r.error);
          setMore({ items: [...extra.items, ...r.data.items], next: r.data.next_cursor, of: first.data });
        })
    : undefined;
  const add = (item: T, order: (a: T, b: T) => number) =>
    first.setData((d) => ({ ...d, items: [...d.items, item].sort(order) }));
  return { items, error: first.error ?? loading.error, loadMore, loadingMore: loading.busy, add, reload: first.reload };
}

/**
 * Runs a form submission. run returns a message to show, or nothing when
 * all went well; a thrown network error becomes a message too.
 */
export function useSubmit() {
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const submit = async (run: () => Promise<string | undefined | void>) => {
    setBusy(true);
    setError(undefined);
    try {
      setError((await run()) || undefined);
    } catch {
      setError(UNREACHABLE);
    } finally {
      setBusy(false);
    }
  };
  return { error, setError, busy, submit };
}

/** Shows a load or submit error, if any. */
export function ErrorText({ error }: { error?: string }) {
  return error ? <p role="alert" className="error">{error}</p> : null;
}
