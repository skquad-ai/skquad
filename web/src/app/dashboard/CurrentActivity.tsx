"use client";

import Link from "next/link";
import { useState } from "react";
import { agentTaskLine } from "../../components/AgentTiles";
import { Select } from "../../components/Select";
import { StatusChip } from "../../components/StatusChip";
import type { DashboardAgent, DashboardSquad } from "../../lib/dashboard";
import { agentInitials } from "../../lib/directory";
import { plural } from "../../lib/format";
import { agentHref } from "../../lib/menu";
import { agentStatus } from "../../lib/status";

function ActivityRow({ agent }: { readonly agent: DashboardAgent }) {
  // A completed task belongs in the agent history, not the live view.
  const task = agentTaskLine({ current_task: agent.current_task });
  return (
    <li>
      <Link href={agentHref(agent.squad_id, agent.id)} prefetch={false} className="dashboard-agent">
        <span className="agent-tile-avatar" aria-hidden="true">{agentInitials(agent.name)}</span>
        <span className="agent-tile-id">
          <strong title={agent.name}>{agent.name}</strong>
          {task ? <span className="dashboard-section-sub" title={task}>{task}</span> : null}
        </span>
        <StatusChip status={agentStatus(agent)} />
      </Link>
    </li>
  );
}

// One squad at a time, using the dashboard's existing, caller-scoped poll.
export function CurrentActivity({ squads }: { readonly squads: readonly DashboardSquad[] }) {
  const [selected, setSelected] = useState("");
  const squad = squads.find((item) => item.id === selected) ?? squads[0];
  if (!squad) return null;
  const agents = squad.agents ?? [];
  const count = plural(agents.length, "agent");
  return (
    <section className="card dashboard-section dashboard-activity" aria-labelledby="dashboard-activity">
      <div className="dashboard-section-head">
        <h2 id="dashboard-activity">Current activity</h2>
        {squads.length > 1 ? (
          <Select
            aria-label="Activity squad"
            value={squad.id}
            options={squads.map(({ id, name }) => ({ value: id, label: name }))}
            onChange={setSelected}
          />
        ) : null}
        <Link className="dashboard-section-link" href={`/squads/${squad.id}`} prefetch={false} aria-label={`Open ${squad.name}, ${count}`}>
          {squads.length === 1 ? `${squad.name} · ` : ""}{count} →
        </Link>
      </div>
      {agents.length ? (
        <ul key={squad.id} className="dashboard-agents" aria-label={`Agents in ${squad.name}`}>
          {agents.map((agent) => <ActivityRow key={agent.id} agent={agent} />)}
        </ul>
      ) : (
        <span className="dashboard-section-sub">No agents in this squad yet.</span>
      )}
    </section>
  );
}
