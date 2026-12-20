import { describe, expect, it } from "vitest";
import { agentStatus, agentWhileStreaming, runtimePresence, statusAttention, statusLabels, taskStatus } from "./status";
import { formatCost, formatRelativeTime, leaseState } from "./format";
import type { Agent, MeteringSummary, Task } from "./api";

function task(overrides: Partial<Task> = {}): Task {
  return {
    id: "t1",
    board_id: "b1",
    squad_id: "s1",
    title: "test task",
    status: "todo",
    ...overrides,
  };
}

function futureIso(ms = 60_000): string {
  return new Date(Date.now() + ms).toISOString();
}

describe("taskStatus", () => {
  it("maps plain todo tasks", () => {
    expect(taskStatus(task())).toBe("todo");
  });

  it("maps blocked and in-review regardless of lease", () => {
    expect(taskStatus(task({ status: "blocked" }))).toBe("blocked");
    expect(taskStatus(task({ status: "in-review", execution_id: "e1", lease_expires_at: futureIso() }))).toBe("in-review");
  });

  it("maps done", () => {
    expect(taskStatus(task({ status: "done" }))).toBe("done");
  });

  it("detects running from a live lease", () => {
    expect(taskStatus(task({ status: "in-progress", execution_id: "e1", lease_expires_at: futureIso() }))).toBe("running");
  });

  it("detects stalled from an expired lease", () => {
    expect(
      taskStatus(task({ status: "in-progress", execution_id: "e1", lease_expires_at: new Date(Date.now() - 1000).toISOString() })),
    ).toBe("stalled");
  });

  it("treats Go zero-time leases as idle, not stalled", () => {
    expect(taskStatus(task({ status: "in-progress", execution_id: "e1", lease_expires_at: "0001-01-01T00:00:00Z" }))).toBe("todo");
  });
});

describe("agentStatus", () => {
  const agent = (status?: string): Agent =>
    ({ id: "a1", squad_id: "s1", name: "a", status } as Agent);

  it("maps error/failed to error", () => {
    expect(agentStatus(agent("error"))).toBe("error");
    expect(agentStatus(agent("failed"))).toBe("error");
  });

  it("maps busy to running and idle otherwise", () => {
    expect(agentStatus(agent("busy"))).toBe("running");
    expect(agentStatus(agent("idle"))).toBe("idle");
    expect(agentStatus(agent(undefined))).toBe("idle");
  });

  it("maps paused", () => {
    expect(agentStatus(agent("paused"))).toBe("paused");
  });

  // S-300: an agent whose only open work is dependency-blocked must not
  // render as Idle — it uses the same Blocked chip tasks use.
  it("maps blocked", () => {
    expect(agentStatus(agent("blocked"))).toBe("blocked");
  });

  // S-473: a starting pod, or work waiting on a pod not started yet,
  // reads "Waking up…" instead of Idle or Running.
  it("maps a starting pod, or busy while offline, to waking", () => {
    const withRuntime = (status: string, state: "online" | "starting" | "offline" | "error"): Agent =>
      ({ ...agent(status), runtime: { state } }) as Agent;
    expect(agentStatus(withRuntime("idle", "starting"))).toBe("waking");
    expect(agentStatus(withRuntime("busy", "starting"))).toBe("waking");
    expect(agentStatus(withRuntime("busy", "offline"))).toBe("waking");
    expect(agentStatus(withRuntime("busy", "online"))).toBe("running");
    expect(agentStatus(withRuntime("idle", "offline"))).toBe("idle");
    expect(agentStatus(withRuntime("error", "starting"))).toBe("error");
    expect(agentStatus(withRuntime("paused", "starting"))).toBe("paused");
  });

  // An open approval request (a command or tool call waiting for the
  // owner's answer) reads "Waiting for approval"; error and paused win.
  it("maps an open approval request to waiting-approval", () => {
    const waiting = (status: string): Agent => ({ ...agent(status), pending_approvals: 2 }) as Agent;
    expect(agentStatus(waiting("busy"))).toBe("waiting-approval");
    expect(agentStatus(waiting("idle"))).toBe("waiting-approval");
    expect(agentStatus(waiting("blocked"))).toBe("waiting-approval");
    expect(agentStatus(waiting("error"))).toBe("error");
    expect(agentStatus(waiting("paused"))).toBe("paused");
    expect(agentStatus({ ...agent("busy"), pending_approvals: 0 } as Agent)).toBe("running");
    expect(statusLabels["waiting-approval"]).toBe("Waiting for approval");
  });
});

describe("runtimePresence (S-473)", () => {
  it("labels online, offline and a pod that cannot start", () => {
    expect(runtimePresence({ runtime: { state: "online" } })?.label).toBe("Online");
    expect(runtimePresence({ runtime: { state: "offline" } })).toMatchObject({ key: "offline", label: "Offline" });
    const err = runtimePresence({ runtime: { state: "error", reason: "workspace" } });
    expect(err).toMatchObject({ key: "error", label: "Not running" });
    expect(err?.title).toContain("workspace storage");
    expect(runtimePresence({ runtime: { state: "error" } })?.title).toContain("platform admin");
  });

  it("shows nothing while starting or when the platform does not report it", () => {
    expect(runtimePresence({ runtime: { state: "starting" } })).toBeNull();
    expect(runtimePresence({ runtime: null })).toBeNull();
    expect(runtimePresence({})).toBeNull();
    expect(runtimePresence(null)).toBeNull();
  });
});

describe("attention ordering", () => {
  it("orders error before stalled before blocked before running", () => {
    expect(statusAttention.error).toBeLessThan(statusAttention.stalled);
    expect(statusAttention.stalled).toBeLessThan(statusAttention.blocked);
    expect(statusAttention.blocked).toBeLessThan(statusAttention.running);
  });
});

describe("format helpers", () => {
  it("formats cost with currency", () => {
    const summary: MeteringSummary = { cost: 1.23456, currency: "USD", input_tokens: 10, output_tokens: 20 };
    expect(formatCost(summary)).toBe("USD 1.2346");
    expect(formatCost(null)).toBe("-");
  });

  it("relative time handles missing/invalid", () => {
    expect(formatRelativeTime(undefined)).toBe("");
    expect(formatRelativeTime("nonsense")).toBe("");
  });

  it("leaseState idle on missing fields", () => {
    expect(leaseState(task())).toBe("idle");
  });
});

describe("agentWhileStreaming", () => {
  const agent = (status: string, runtime?: Agent["runtime"]): Agent =>
    ({ id: "a1", squad_id: "s1", name: "a", status, runtime } as Agent);

  it("an agent writing a reply is running and online, whatever the last read said", () => {
    for (const a of [agent("busy", { state: "starting" }), agent("busy", { state: "offline" }), agent("idle")]) {
      const shown = agentWhileStreaming(a, true) as Agent;
      expect(agentStatus(shown)).toBe("running");
      expect(runtimePresence(shown)?.key).toBe("online");
    }
  });

  it("no stream, or no agent yet: unchanged", () => {
    const idle = agent("busy", { state: "starting" });
    expect(agentWhileStreaming(idle, false)).toBe(idle);
    expect(agentWhileStreaming(undefined, true)).toBeUndefined();
  });

  it("keeps error and paused", () => {
    const failed = agent("error", { state: "error", reason: "workspace" });
    expect(agentWhileStreaming(failed, true)).toBe(failed);
    const paused = agent("paused");
    expect(agentWhileStreaming(paused, true)).toBe(paused);
  });
});
