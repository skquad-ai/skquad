// Older clients saved JSON text inside a JSON string. Show the inner text
// so the next save can send the same structured value as a new registration.
export function manifestText(value: unknown): string {
  if (typeof value === "string") return value;
  return value == null ? "" : JSON.stringify(value, null, 2);
}

export function parseManifest(value: string): object | undefined {
  if (!value.trim()) return undefined;
  const parsed: unknown = JSON.parse(value);
  if (parsed === null || typeof parsed !== "object") throw new Error("Manifest must be a JSON object or array");
  return parsed;
}
