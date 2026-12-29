// This contact is visible to site users. Only display a value explicitly
// supplied by the instance, never a developer's personal fallback.
export function resolveMaintainerWeChat(fromBootstrap?: string): string | null {
  if (typeof fromBootstrap !== "string") return null;
  const id = fromBootstrap.trim();
  if (!/^[a-zA-Z0-9_-]{1,64}$/.test(id) || /^(none|off|disabled|false|null|0)$/i.test(id)) return null;
  return id;
}
