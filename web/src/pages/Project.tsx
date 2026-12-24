import { NavLink, Outlet, useOutletContext, useParams } from "react-router";
import type { ProjectDetail } from "../api/client";
import { ErrorText, useLoad } from "../load";
import { useSession } from "../session";


/** A project's header and tabs; the tab's page renders below. */
export function ProjectLayout() {
  const { api, user } = useSession();
  const { project = "" } = useParams();
  const detail = useLoad(() => api.GET("/api/v1/projects/{project}", { params: { path: { project } } }), [api, project]);

  if (detail.error) return <ErrorText error={detail.error} />;
  if (!detail.data) return <p aria-busy="true">Loading…</p>;
  return (
    <section className="page">
      <h1>{detail.data.name}</h1>
      <nav className="tabs" aria-label="Project">
        <NavLink to={`/projects/${project}`} end>Flags</NavLink>
        <NavLink to={`/projects/${project}/environments`}>Environments</NavLink>
        {user.role === "admin" && <NavLink to={`/projects/${project}/sdk-keys`}>SDK keys</NavLink>}
      </nav>
      <Outlet context={{ project: detail.data, reloadProject: detail.reload, setProject: detail.setData } satisfies ProjectContext} />
    </section>
  );
}

type ProjectContext = {
  project: ProjectDetail;
  reloadProject: () => Promise<void>;
  setProject: (update: (p: ProjectDetail) => ProjectDetail) => void;
};

/** The project a tab belongs to, with its environments. */
export function useProject() {
  return useOutletContext<ProjectContext>();
}

/** The project's environments in their order. */
export function ordered(p: ProjectDetail) {
  return [...p.environments].sort((a, b) => a.sort_order - b.sort_order);
}
