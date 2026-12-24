import { useLoad } from "../load";
import { useSession } from "../session";

/** Every project (up to 500), for a filter's dropdown. */
export function useAllProjects() {
  const { api } = useSession();
  return useLoad(() => api.GET("/api/v1/projects", { params: { query: { limit: 500 } } }), [api]);
}

/** An <option> per project, its key as the value. */
export function ProjectOptions({ projects }: { projects?: { id: string; key: string; name: string }[] }) {
  return (
    <>
      {projects?.map((p) => (
        <option key={p.id} value={p.key}>
          {p.name}
        </option>
      ))}
    </>
  );
}
