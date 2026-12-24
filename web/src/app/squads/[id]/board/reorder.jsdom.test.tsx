// S-304: board column ordering — the vertical order within a column IS
// the pickup priority (control-plane ClaimNextTask takes the lowest
// position first). These tests cover the pure ordering helpers and the
// drag-and-drop reorder wiring on the Board page.
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { orderedIdsFor, orderedTasksFor } from "./page";
import type { Task } from "../../../../lib/api";

vi.mock("next/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: React.ReactNode }) => (
    <a href={typeof href === "string" ? href : "#"} {...rest}>
      {children}
    </a>
  ),
}));

vi.mock("next/navigation", () => ({
  useParams: () => ({ id: "s1" }),
  useRouter: () => ({ push: vi.fn() }),
}));

const env = vi.hoisted(() => ({
  tasks: [] as unknown[],
  posts: [] as { path: string; body: unknown }[],
  postThrow: null as unknown,
  firstPost: null as Promise<void> | null,
}));

vi.mock("../../../../lib/useApi", () => ({
  useApi: (path: string) => {
    if (path === "/squads") return { data: [{ id: "s1", name: "Alpha", owner_id: "u1" }], loading: false, error: "", refresh: vi.fn() };
    if (path.includes("/board")) return { data: { tasks: env.tasks }, loading: false, error: "", refresh: vi.fn() };
    return { data: [], loading: false, error: "", refresh: vi.fn() };
  },
}));

vi.mock("../../../../lib/auth", () => ({
  useAuth: () => ({ token: "tok", mode: "token", user: { id: "u1" }, authed: true }),
}));

vi.mock("../../../../lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../../../lib/api")>();
  return {
    ...actual,
    apiPost: vi.fn(async (path: string, _token: string, body: unknown) => {
      env.posts.push({ path, body });
      if (env.posts.length === 1 && env.firstPost) await env.firstPost;
      if (env.postThrow) throw env.postThrow;
      return {};
    }),
  };
});

import SquadBoardPage from "./page";

function task(id: string, status: string, position: number): Task {
  return {
    id,
    board_id: "b1",
    squad_id: "s1",
    title: `task ${id}`,
    status,
    position,
    updated_at: new Date().toISOString(),
  } as Task;
}

beforeEach(() => {
  env.tasks = [task("t1", "todo", 1), task("t2", "todo", 2), task("t3", "todo", 3)];
  env.posts = [];
  env.postThrow = null;
  env.firstPost = null;
});

describe("ordering helpers (S-304)", () => {
  it("orderedIdsFor returns server order untouched", () => {
    const tasks = [task("a", "todo", 1), task("b", "todo", 2)];
    expect(orderedIdsFor("todo" as never, tasks)).toEqual(["a", "b"]);
  });

  it("orderedTasksFor falls back to server order with no optimistic order", () => {
    const tasks = [task("a", "todo", 1), task("b", "todo", 2)];
    expect(orderedTasksFor("todo" as never, tasks, {}).map((t) => t.id)).toEqual(["a", "b"]);
  });

  it("orderedTasksFor applies the optimistic order", () => {
    const tasks = [task("a", "todo", 1), task("b", "todo", 2), task("c", "todo", 3)];
    const out = orderedTasksFor("todo" as never, tasks, { todo: ["c", "a", "b"] });
    expect(out.map((t) => t.id)).toEqual(["c", "a", "b"]);
  });

  it("orderedTasksFor appends unknown ids at the end", () => {
    const tasks = [task("a", "todo", 1), task("b", "todo", 2), task("new", "todo", 3)];
    const out = orderedTasksFor("todo" as never, tasks, { todo: ["b", "a"] });
    expect(out.map((t) => t.id)).toEqual(["b", "a", "new"]);
  });
});

describe("drag-and-drop reorder (S-304)", () => {
  function makeDataTransfer() {
    const store: Record<string, string> = {};
    return {
      setData: (k: string, v: string) => {
        store[k] = v;
      },
      getData: (k: string) => store[k] ?? "",
      effectAllowed: "",
    };
  }

  function dropOnCard(from: string, to: string) {
    const dataTransfer = makeDataTransfer();
    const dragged = screen.getByText(`task ${from}`).closest(".task-card")!;
    const target = screen.getByText(`task ${to}`).closest(".task-card")!;
    fireEvent.dragStart(dragged, { dataTransfer });
    fireEvent.dragOver(target, { dataTransfer });
    fireEvent.drop(target, { dataTransfer });
  }

  it("promotes a card to the top and uses the displayed order for the next drop", async () => {
    render(<SquadBoardPage />);
    dropOnCard("t2", "t1");
    expect(env.posts).toEqual([
      { path: "/squads/s1/board/columns/todo/order", body: { task_ids: ["t2", "t1", "t3"] } },
    ]);
    expect(screen.getAllByText(/^task t/).map((link) => link.textContent)).toEqual(["task t2", "task t1", "task t3"]);
    dropOnCard("t3", "t1");
    await waitFor(() => expect(env.posts[1]?.body).toEqual({ task_ids: ["t2", "t3", "t1"] }));
  });

  it.each(["success", "failure"])("shows rapid drops while waiting for the first write (%s)", async (outcome) => {
    const first = Promise.withResolvers<void>();
    env.firstPost = first.promise;
    render(<SquadBoardPage />);
    dropOnCard("t2", "t1");
    dropOnCard("t3", "t1");
    expect(screen.getAllByText(/^task t/).map((link) => link.textContent)).toEqual(["task t2", "task t3", "task t1"]);
    expect(env.posts).toHaveLength(1);

    await act(async () => {
      if (outcome === "failure") first.reject(new Error("superseded order failed"));
      else first.resolve();
    });
    expect(env.posts.map((post) => post.body)).toEqual([
      { task_ids: ["t2", "t1", "t3"] },
      { task_ids: ["t2", "t3", "t1"] },
    ]);
    expect(screen.queryByText(/superseded order failed/)).toBeNull();
  });

  it("lets another column save while a reorder is pending", async () => {
    const first = Promise.withResolvers<void>();
    env.firstPost = first.promise;
    env.tasks.push(task("b1", "backlog", 1), task("b2", "backlog", 2));
    render(<SquadBoardPage />);
    dropOnCard("t2", "t1");
    dropOnCard("b2", "b1");
    expect(env.posts[1]).toEqual({
      path: "/squads/s1/board/columns/backlog/order",
      body: { task_ids: ["b2", "b1"] },
    });
    await act(async () => first.resolve());
  });

  it("dropping a card on itself does not bubble into a column append", () => {
    render(<SquadBoardPage />);
    dropOnCard("t1", "t1");
    expect(env.posts).toEqual([]);
  });

  it("dropping a card onto a lower card in the same column persists the new order", async () => {
    render(<SquadBoardPage />);
    const cards = screen.getAllByText(/^task t/);
    const dragged = cards[0]; // t1
    const target = cards[2]; // t3

    const dt = makeDataTransfer();
    fireEvent.dragStart(dragged.closest(".task-card")!, { dataTransfer: dt });
    fireEvent.dragOver(target.closest(".task-card")!, { dataTransfer: dt });
    dt.setData("text/skquad-task-target", "t3");
    fireEvent.drop(target.closest(".task-card")!, { dataTransfer: dt });

    await waitFor(() =>
      expect(env.posts.some((p) => p.path === "/squads/s1/board/columns/todo/order")).toBe(true),
    );
    const call = env.posts.find((p) => p.path === "/squads/s1/board/columns/todo/order")!;
    // t1 moves to t3's slot: order becomes t2, t3, t1.
    expect((call.body as { task_ids: string[] }).task_ids).toEqual(["t2", "t3", "t1"]);
  });

  it("dropping a card onto empty column space appends to the end", async () => {
    env.tasks = [task("t1", "todo", 1), task("t2", "todo", 2)];
    render(<SquadBoardPage />);
    const cards = screen.getAllByText(/^task t/);
    const dt = makeDataTransfer();
    fireEvent.dragStart(cards[0].closest(".task-card")!, { dataTransfer: dt });
    // Drop on the todo column body (below the cards) — no target id set.
    const todoCol = screen.getByText("task t1").closest(".board-column")!;
    const colBody = todoCol.querySelector(".board-col-body")!;
    fireEvent.drop(colBody, { dataTransfer: dt });

    await waitFor(() =>
      expect(env.posts.some((p) => p.path === "/squads/s1/board/columns/todo/order")).toBe(true),
    );
    const call = env.posts.find((p) => p.path === "/squads/s1/board/columns/todo/order")!;
    expect((call.body as { task_ids: string[] }).task_ids).toEqual(["t2", "t1"]);
  });

  it("cross-column drop still uses the move endpoint (not reorder)", async () => {
    env.tasks = [task("t1", "todo", 1), task("t2", "in-progress", 1)];
    render(<SquadBoardPage />);
    const todoCard = screen.getByText("task t1").closest(".task-card")!;
    const dt = makeDataTransfer();
    fireEvent.dragStart(todoCard, { dataTransfer: dt });
    const inProgBody = screen.getByText("task t2").closest(".board-column")!.querySelector(".board-col-body")!;
    fireEvent.drop(inProgBody, { dataTransfer: dt });

    await waitFor(() =>
      expect(env.posts.some((p) => p.path === "/tasks/t1/move")).toBe(true),
    );
    expect(env.posts.some((p) => p.path.includes("/order"))).toBe(false);
  });

  it("reorder failure surfaces an error notice", async () => {
    env.postThrow = new Error("reorder rejected");
    const { rerender } = render(<SquadBoardPage />);
    dropOnCard("t1", "t3");
    await waitFor(() => expect(screen.getByText(/reorder rejected/)).toBeInTheDocument());
    expect(screen.getAllByText(/^task t/)[0]).toHaveTextContent("task t2");
    // The next board fetch replaces the optimistic order.
    env.tasks = [...env.tasks];
    rerender(<SquadBoardPage />);
    expect(screen.getAllByText(/^task t/)[0]).toHaveTextContent("task t1");
  });
});
