"use client";

import { useEffect } from "react";
import type { LiveTurns } from "./chatStream";

// The agent is marked idle a moment after its reply is stored, so one read
// right at the reply can still say busy: read again after these delays.
export const AGENT_SETTLE_READS_MS = [3000, 10000] as const;

// The header's status comes from the squad's agent list, read every 30 s.
// Read it again when a reply starts streaming and when it is stored (plus
// the settle reads), so the badge does not lag the agent by up to 30 s.
// Returns whether a reply is streaming in now.
export function useAgentReadOnReply(turns: LiveTurns, replyTick: number, refreshAgents: () => void): boolean {
  const replyStreaming = Object.values(turns).some((t) => t.status === "live");
  useEffect(() => {
    if (replyStreaming) refreshAgents();
  }, [replyStreaming, refreshAgents]);
  useEffect(() => {
    if (replyTick === 0) return undefined;
    refreshAgents();
    const timers = AGENT_SETTLE_READS_MS.map((ms) => window.setTimeout(refreshAgents, ms));
    return () => timers.forEach((t) => window.clearTimeout(t));
  }, [replyTick, refreshAgents]);
  return replyStreaming;
}
