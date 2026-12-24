import { createContext, useContext } from "react";
import type { Api, User } from "./api/client";

/** The signed-in user and the API client, for every page of the shell. */
export const Session = createContext<{ api: Api; user: User } | undefined>(undefined);

export function useSession() {
  const s = useContext(Session);
  if (!s) throw new Error("useSession outside the signed-in shell");
  return s;
}
