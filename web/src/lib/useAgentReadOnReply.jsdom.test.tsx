import { renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { LiveTurns } from "./chatStream";
import { AGENT_SETTLE_READS_MS, useAgentReadOnReply } from "./useAgentReadOnReply";

const turn = (status: "live" | "done"): LiveTurns => ({
  t1: { turn: "t1", seq: 1, text: "x", reasoning: "", tools: [], stored: [], status, updatedAt: 1 },
});

describe("useAgentReadOnReply", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("no stream and no stored reply: no extra reads", () => {
    const refresh = vi.fn();
    const { result } = renderHook(() => useAgentReadOnReply({}, 0, refresh));
    vi.advanceTimersByTime(60_000);
    expect(result.current).toBe(false);
    expect(refresh).not.toHaveBeenCalled();
  });

  it("a reply starting to stream reads the agent once", () => {
    const refresh = vi.fn();
    const { result, rerender } = renderHook(({ turns }) => useAgentReadOnReply(turns, 0, refresh), {
      initialProps: { turns: {} as LiveTurns },
    });
    rerender({ turns: turn("live") });
    expect(result.current).toBe(true);
    expect(refresh).toHaveBeenCalledTimes(1);
    rerender({ turns: turn("done") });
    expect(result.current).toBe(false);
    expect(refresh).toHaveBeenCalledTimes(1);
  });

  it("a stored reply reads now and again after the settle delays", () => {
    const refresh = vi.fn();
    const { rerender } = renderHook(({ tick }) => useAgentReadOnReply({}, tick, refresh), { initialProps: { tick: 0 } });
    rerender({ tick: 1 });
    expect(refresh).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(AGENT_SETTLE_READS_MS[0]);
    expect(refresh).toHaveBeenCalledTimes(2);
    vi.advanceTimersByTime(AGENT_SETTLE_READS_MS[1] - AGENT_SETTLE_READS_MS[0]);
    expect(refresh).toHaveBeenCalledTimes(3);
  });

  it("a newer reply cancels the older settle reads", () => {
    const refresh = vi.fn();
    const { rerender, unmount } = renderHook(({ tick }) => useAgentReadOnReply({}, tick, refresh), {
      initialProps: { tick: 1 },
    });
    vi.advanceTimersByTime(1000);
    rerender({ tick: 2 });
    expect(refresh).toHaveBeenCalledTimes(2);
    vi.advanceTimersByTime(AGENT_SETTLE_READS_MS[1]);
    expect(refresh).toHaveBeenCalledTimes(4);
    unmount();
    vi.advanceTimersByTime(60_000);
    expect(refresh).toHaveBeenCalledTimes(4);
  });
});
