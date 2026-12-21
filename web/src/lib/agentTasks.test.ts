import { describe, expect, it } from "vitest";
import { withBoardTasks } from "./agentTasks";
import type { Agent, Task } from "./api";

const agent: Agent = { id: "a1", squad_id: "s1", name: "Douglas", status: "busy" };

function task(id: string, status: Task["status"], extra: Partial<Task> = {}): Task {
  return { id, board_id: "b1", squad_id: "s1", title: `title ${id}`, status, assignee_agent_id: "a1", ...extra };
}

function picks(tasks: Task[]) {
  const [a] = withBoardTasks([agent], tasks);
  return [a.current_task?.id, a.last_task?.id];
}

describe("withBoardTasks", () => {
  it("leaves the agents alone until the board is read", () => {
    const agents = [agent];
    expect(withBoardTasks(agents, undefined)).toBe(agents);
  });

  it("picks the newest in-progress task as current and the newest done as last", () => {
    expect(
      picks([
        task("old", "in-progress", { updated_at: "2026-12-20T01:00:00Z" }),
        task("new", "in-progress", { updated_at: "2026-12-21T01:00:00Z" }),
        task("d2", "done", { updated_at: "2026-12-21T01:00:00Z" }),
        task("d1", "done", { updated_at: "2026-12-20T01:00:00Z" }),
        task("r1", "in-review", { updated_at: "2026-12-21T02:00:00Z" }),
      ]),
    ).toEqual(["new", "d2"]);
  });

  it("falls back to the newest in-review or blocked task when none is done", () => {
    expect(
      picks([
        task("r1", "in-review", { updated_at: "2026-12-20T01:00:00Z" }),
        task("b1", "blocked", { updated_at: "2026-12-21T01:00:00Z" }),
      ]),
    ).toEqual([undefined, "b1"]);
  });

  it("breaks ties on creation time, then on the task number", () => {
    const updated_at = "2026-12-21T01:00:00Z";
    expect(
      picks([
        task("early", "done", { updated_at, created_at: "2026-12-19T01:00:00Z", task_number: 9 }),
        task("late", "done", { updated_at, created_at: "2026-12-20T01:00:00Z", task_number: 1 }),
      ]),
    ).toEqual([undefined, "late"]);
    expect(picks([task("n2", "done", { task_number: 2 }), task("n1", "done", { task_number: 1 }), task("n0", "done")])).toEqual([
      undefined,
      "n2",
    ]);
  });

  it("skips tasks not started, unassigned, or held by another agent", () => {
    expect(
      picks([
        task("t1", "todo"),
        task("t2", "backlog"),
        task("t3", "in-progress", { assignee_agent_id: undefined }),
        task("t4", "in-progress", { assignee_agent_id: "a2" }),
      ]),
    ).toEqual([undefined, undefined]);
  });

  it("carries the reference only for numbered tasks", () => {
    const [a] = withBoardTasks([agent], [task("t1", "in-progress", { task_number: 7 }), task("t2", "done")]);
    expect(a.current_task).toEqual({ id: "t1", ref: "T-7", title: "title t1", status: "in-progress" });
    expect(a.last_task?.ref).toBe("");
  });
});
