// Only routes owned by the signed-in console can be a return destination.
// Keep the whole search and hash, including the drill tab or a settings section.
export function authDestination(state: unknown): string {
  const from = (state as { from?: unknown } | null)?.from;
  if (typeof from !== "string" || /[\r\n\t]/.test(from)) return "/";
  const path = from.split(/[?#]/, 1)[0];
  return /^\/(?:(?:vault|public-legacy|notifications|agents|people|recipients|witnesses|settings|workbench|governance|deploy)\/?)?$/i.test(path)
    ? from
    : "/";
}
