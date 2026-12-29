import { authDestination } from "./authDestination";

// A link to a particular task is more important than the first-run introduction.
// Keep a login / setup redirect for that task free of overlays, even on refresh.
export function isWelcomeEntry(pathname: string, state: unknown): boolean {
  const path = pathname.toLowerCase().replace(/\/+$/, "") || "/";
  return (path === "/" || path === "/login" || path === "/setup")
    && authDestination(state).split(/[?#]/, 1)[0] === "/";
}
