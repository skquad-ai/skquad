// The sign-in check and the app shell are mounted once, in the root layout,
// so they persist across navigation. A page that wraps itself in either
// again would mount a second sidebar and repeat the session check.
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const appDir = fileURLToPath(new URL(".", import.meta.url));

function pages(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) return pages(path);
    return entry.name === "page.tsx" ? [path] : [];
  });
}

describe("root layout", () => {
  it("mounts the sign-in check and the shell once", () => {
    const layout = readFileSync(join(appDir, "layout.tsx"), "utf8");
    expect(layout).toContain("<AuthGate>");
    expect(layout).toContain("<AppShell>");
  });

  it("no page mounts them again", () => {
    const offenders = pages(appDir).filter((path) => /<(AuthGate|AppShell)\b/.test(readFileSync(path, "utf8")));
    expect(offenders).toEqual([]);
  });
});
