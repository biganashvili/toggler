import type { User } from "./api/client";
import type { components } from "./api/schema";

export type Permission = components["schemas"]["Permission"];

/**
 * Whether the user's role lets them do something, to hide what would be
 * refused; the server decides. No environment means all of the project's, no
 * project all projects: only a grant for every one covers that.
 */
export function can(user: User, permission: Permission, project?: string, environment?: string): boolean {
  if (!user.custom_role) return true;
  return user.custom_role.grants.some(
    (g) =>
      g.permissions.includes(permission) &&
      (g.project === null || g.project === project) &&
      (g.environment === null || g.environment === environment),
  );
}

/** Whether they can do it in at least one environment of the project. */
export function canSomewhere(user: User, permission: Permission, project: string): boolean {
  return !user.custom_role || user.custom_role.grants.some((g) => g.permissions.includes(permission) && (g.project === null || g.project === project));
}
