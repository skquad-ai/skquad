// ADR-0029: the squad's internet hosts (read, write, explain).
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";

const env = vi.hoisted(() => ({ apiGet: vi.fn(), apiPut: vi.fn() }));

vi.mock("./api", async (importOriginal) => {
  const mod = await importOriginal<typeof import("./api")>();
  return {
    ...mod,
    apiGet: (...args: unknown[]) => env.apiGet(...args),
    apiPut: (...args: unknown[]) => env.apiPut(...args),
  };
});

import {
  egressWarningText,
  hostsFromText,
  hostsToText,
  parseSquadEgressView,
  presetOn,
  readSquadEgress,
  savedNote,
  squadEgressErrorText,
  togglePreset,
  writeSquadEgress,
} from "./squadEgress";

const npm = { id: "npm", label: "npm", hosts: ["registry.npmjs.org", "registry.yarnpkg.com"] };

beforeEach(() => {
  env.apiGet = vi.fn();
  env.apiPut = vi.fn();
});

describe("parseSquadEgressView", () => {
  it("keeps well-formed fields and drops the rest", () => {
    const v = parseSquadEgressView({
      hosts: ["a.example.com", 7],
      allow: [{ cidr: "10.0.0.0/8", ports: [443, "x"], description: "db" }, { nope: true }],
      warnings: ["w"],
      presets: [npm, { id: "empty", label: "Empty", hosts: [] }, { id: 1 }],
      active: true,
      etag: "e1",
    });
    expect(v).toEqual({
      hosts: ["a.example.com"],
      allow: [{ cidr: "10.0.0.0/8", ports: [443], description: "db" }],
      warnings: ["w"],
      presets: [npm],
      active: true,
      etag: "e1",
    });
  });

  it("drops an empty grant description", () => {
    const v = parseSquadEgressView({ allow: [{ cidr: "10.0.0.0/8", description: "" }, { cidr: "10.1.0.0/16", description: 5 }] });
    expect(v.allow).toEqual([{ cidr: "10.0.0.0/8" }, { cidr: "10.1.0.0/16" }]);
  });

  it("treats a missing or odd body as empty and inactive", () => {
    expect(parseSquadEgressView(null)).toEqual({
      hosts: [],
      allow: [],
      warnings: [],
      presets: [],
      active: false,
      etag: "",
    });
    expect(parseSquadEgressView({ active: "yes" }).active).toBe(false);
  });
});

describe("read and write", () => {
  it("reads the squad's egress path", async () => {
    env.apiGet.mockResolvedValue({ hosts: ["a.example.com"], etag: "e1" });
    const v = await readSquadEgress("s/1", "tok");
    expect(env.apiGet).toHaveBeenCalledWith("/squads/s%2F1/egress", "tok");
    expect(v.hosts).toEqual(["a.example.com"]);
  });

  it("sends the whole settings with the version it read", async () => {
    env.apiPut.mockResolvedValue({ hosts: ["b.example.com"], etag: "e2" });
    const allow = [{ cidr: "10.0.0.0/8" }];
    const v = await writeSquadEgress("s1", "tok", "e1", ["b.example.com"], allow);
    expect(env.apiPut).toHaveBeenCalledWith(
      "/squads/s1/egress",
      "tok",
      { hosts: ["b.example.com"], allow },
      { headers: { "If-Match": '"e1"' } },
    );
    expect(v.etag).toBe("e2");
  });
});

describe("host text", () => {
  it("splits on lines, commas and spaces; lower-cases, drops a trailing dot and duplicates", () => {
    expect(hostsFromText("Registry.NPMjs.org.\n\n a.example.com, b.example.com  a.example.com\n")).toEqual([
      "registry.npmjs.org",
      "a.example.com",
      "b.example.com",
    ]);
    expect(hostsFromText("  \n ")).toEqual([]);
  });

  it("writes one host per line", () => {
    expect(hostsToText(["a", "b"])).toBe("a\nb");
  });
});

describe("presets", () => {
  it("is on only when every host is listed", () => {
    expect(presetOn(npm, ["registry.npmjs.org"])).toBe(false);
    expect(presetOn(npm, ["registry.yarnpkg.com", "x", "registry.npmjs.org"])).toBe(true);
  });

  it("adds the missing hosts and removes all of them", () => {
    expect(togglePreset(npm, ["x", "registry.npmjs.org"], true)).toEqual([
      "x",
      "registry.npmjs.org",
      "registry.yarnpkg.com",
    ]);
    expect(togglePreset(npm, ["registry.yarnpkg.com", "x", "registry.npmjs.org"], false)).toEqual(["x"]);
  });
});

describe("egressWarningText", () => {
  it("explains a content host", () => {
    const t = egressWarningText(
      'host "github.com" serves or accepts arbitrary content (code hosting): a token can reach it directly',
    );
    expect(t).toContain("github.com can serve or receive anything (code hosting)");
    expect(t).toContain("outside the platform's git and API grants");
  });

  it("explains a public range", () => {
    expect(egressWarningText("allow[0]: 8.8.8.0/24 is a public range; add hosts instead")).toContain(
      "The direct grant 8.8.8.0/24 is a public range.",
    );
  });

  it("passes anything else through", () => {
    expect(egressWarningText("something new")).toBe("something new");
  });
});

describe("squadEgressErrorText", () => {
  it("words each status", () => {
    expect(squadEgressErrorText(new ApiError(400, 'host "10.0.0.1" is an IP address'))).toBe(
      'Not saved: host "10.0.0.1" is an IP address.',
    );
    expect(squadEgressErrorText(new ApiError(403, "forbidden"))).toContain("Only the squad owner");
    expect(squadEgressErrorText(new ApiError(412, "stale"))).toContain("your edits were kept");
    expect(squadEgressErrorText(new Error(""))).toBe("Not saved: request failed.");
  });
});

describe("savedNote", () => {
  it("says nothing changes yet while the platform has it off", () => {
    expect(savedNote([], ["a"], false)).toContain("take effect when internet access is turned on");
  });

  it("warns of one restart between empty and not empty", () => {
    expect(savedNote([], ["a"], true)).toContain("restart once");
    expect(savedNote(["a"], [], true)).toContain("restart once");
  });

  it("otherwise says the change lands within a minute", () => {
    expect(savedNote(["a"], ["a", "b"], true)).toContain("within a minute");
  });
});
