// LeaderBadge marks an agent that leads its squad: the squad owner gave it
// at least one leader capability (Squad settings, Leader capabilities).
// Shown on the agent tile and in the agent page header.
export function LeaderBadge() {
  return (
    <span className="leader-badge" title="Squad leader: can plan and hand out the squad's work">
      Leader
    </span>
  );
}
