// The task line on an agent tile, worked out from the squad's board. The
// squad's agent list carries no tasks (only GET /dashboard does), so the
// squad Overview fills them in from the board it already loads. Same picks
// as the dashboard (control plane, pickAgentTasks): the current task is the
// newest in-progress one; the last task is the newest done one, or without
// any, the newest in-review or blocked one.

import type { Agent, AgentTaskBrief, Task } from "./api";
import { formatTaskRef } from "./taskRef";

type Picks = { current?: Task; done?: Task; waiting?: Task };

const PICK_BY_STATUS: Partial<Record<Task["status"], keyof Picks>> = {
  "in-progress": "current",
  done: "done",
  "in-review": "waiting",
  blocked: "waiting",
};

function time(value: string | undefined): number {
  const ms = Date.parse(value ?? "");
  return Number.isNaN(ms) ? 0 : ms;
}

// newerThan orders by last update, then creation, then number.
function newerThan(a: Task, b: Task | undefined): boolean {
  if (!b) return true;
  const diff =
    time(a.updated_at) - time(b.updated_at) ||
    time(a.created_at) - time(b.created_at) ||
    (a.task_number ?? 0) - (b.task_number ?? 0);
  return diff > 0;
}

function brief(task: Task | undefined): AgentTaskBrief | null {
  if (!task) return null;
  return { id: task.id, ref: formatTaskRef(task), title: task.title, status: task.status };
}

// withBoardTasks returns the agents with current_task and last_task taken
// from the board. Until the board is read the agents stay as they are.
export function withBoardTasks(agents: readonly Agent[], tasks: readonly Task[] | undefined): readonly Agent[] {
  if (!tasks) return agents;
  const picks = new Map<string, Picks>();
  for (const task of tasks) {
    const slot = PICK_BY_STATUS[task.status];
    if (!slot || !task.assignee_agent_id) continue;
    const pick = picks.get(task.assignee_agent_id) ?? {};
    if (newerThan(task, pick[slot])) pick[slot] = task;
    picks.set(task.assignee_agent_id, pick);
  }
  return agents.map((agent) => {
    const pick = picks.get(agent.id);
    return { ...agent, current_task: brief(pick?.current), last_task: brief(pick?.done ?? pick?.waiting) };
  });
}
