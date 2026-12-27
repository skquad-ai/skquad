// S-235: New Task dialog tests — the dialog gets the `wider` sizing
// (~50% bigger, matching New Squad/New Agent) and an "Attach image"
// control that reuses the S-194 upload flow: upload into the squad,
// then post the attachment onto the new task's thread. The control is
// locked until an assignee is picked (thread messages need a recipient).
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { TaskCreateModal } from "./page";
import * as api from "../../../../lib/api";
import { pickOption } from "../../../../test/select";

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

vi.mock("../../../../lib/useApi", () => ({
  useApi: () => ({ data: null, loading: false, error: "", refresh: () => undefined }),
}));

vi.mock("../../../../lib/auth", () => ({
  useAuth: () => ({ token: "tok", mode: "token", user: null, authed: true }),
}));

vi.mock("../../../../lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../../../lib/api")>();
  return {
    ...actual,
    apiPost: vi.fn(async () => ({ id: "t9" })),
    apiUploadImage: vi.fn(async () => ({
      id: "up1",
      filename: "shot.png",
      content_type: "image/png",
      size_bytes: 4,
      url: "/api/v1/uploads/up1",
    })),
  };
});

function renderModal(onCreated = vi.fn()) {
  return render(
    <TaskCreateModal
      columnLabel="Backlog"
      agents={[{ id: "a1", squad_id: "s1", name: "Bob" } as api.Agent]}
      squadId="s1"
      token="tok"
      targetStatus="backlog"
      onClose={() => undefined}
      onCreated={onCreated}
    />,
  );
}

beforeEach(() => {
  vi.mocked(api.apiPost).mockClear();
  vi.mocked(api.apiUploadImage).mockClear();
});

describe("dialog sizing (requirement 6)", () => {
  it("uses the wider modal variant (~50% bigger)", () => {
    renderModal();
    const card = document.querySelector(".modal-card");
    expect(card?.className).toContain("modal-wider");
  });
});

describe("attach image (requirement 6)", () => {
  it("is disabled until an assignee is selected", () => {
    renderModal();
    const attach = screen.getByRole("button", { name: /Attach image/ });
    expect(attach).toBeDisabled();
    pickOption(screen.getByLabelText(/Assignee/), "a1");
    expect(screen.getByRole("button", { name: /Attach image/ })).toBeEnabled();
  });

  function submitWithImage(onCreated = vi.fn()) {
    renderModal(onCreated);
    pickOption(screen.getByLabelText(/Assignee/), "a1");
    fireEvent.change(document.querySelector('input[type="file"]')!, {
      target: { files: [new File(["data"], "shot.png", { type: "image/png" })] },
    });
    expect(screen.getByText("shot.png")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText(/Title/), { target: { value: "Broken header" } });
    fireEvent.click(screen.getByRole("button", { name: "Create task" }));
  }

  it("uploads the picked file and posts it to the new task's thread on submit", async () => {
    submitWithImage();
    await waitFor(() => expect(vi.mocked(api.apiUploadImage)).toHaveBeenCalled());
    const posts = vi.mocked(api.apiPost).mock.calls.map((c) => c[0]);
    expect(posts).toContain("/squads/s1/board/tasks");
    expect(posts).toContain("/tasks/t9/messages");
    const messageCall = vi.mocked(api.apiPost).mock.calls.find((c) => c[0] === "/tasks/t9/messages");
    expect((messageCall?.[2] as { attachments: string[] }).attachments).toEqual(["up1"]);
  });

  it("retries only the attachment after the task has been created", async () => {
    vi.mocked(api.apiUploadImage).mockRejectedValueOnce(new Error("Upload temporarily unavailable"));
    const onCreated = vi.fn();
    submitWithImage(onCreated);
    expect(await screen.findByText("Upload temporarily unavailable")).toBeInTheDocument();
    expect(screen.getByText(/Task created/)).toBeInTheDocument();
    expect(screen.getByLabelText(/Title/)).toBeDisabled();
    expect(screen.getByLabelText(/Description/)).toBeDisabled();
    expect(screen.getByRole("combobox")).toBeDisabled();
    expect(onCreated).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Retry attachment" }));
    await waitFor(() => expect(onCreated).toHaveBeenCalledOnce());
    expect(api.apiUploadImage).toHaveBeenCalledTimes(2);
    expect(vi.mocked(api.apiPost).mock.calls.map(([path]) => path)).toEqual([
      "/squads/s1/board/tasks",
      "/tasks/t9/messages",
    ]);
  });

  it("reuses a successful upload when only the thread message failed", async () => {
    vi.mocked(api.apiPost).mockResolvedValueOnce({ id: "t1" }).mockRejectedValueOnce(new Error("Post failed"));
    const onCreated = vi.fn();
    submitWithImage(onCreated);
    expect(await screen.findByText("Post failed")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry attachment" }));
    await waitFor(() => expect(onCreated).toHaveBeenCalledOnce());
    expect(api.apiUploadImage).toHaveBeenCalledOnce();
    expect(vi.mocked(api.apiPost).mock.calls.map(([path]) => path)).toEqual([
      "/squads/s1/board/tasks",
      "/tasks/t1/messages",
      "/tasks/t1/messages",
    ]);
    expect(api.apiPost).toHaveBeenLastCalledWith(
      "/tasks/t1/messages",
      "tok",
      expect.objectContaining({ attachments: ["up1"] }),
    );
  });

  it("uploads a replacement image to the same task after a message error", async () => {
    vi.mocked(api.apiPost).mockResolvedValueOnce({ id: "t1" }).mockRejectedValueOnce(new Error("Post failed"));
    const onCreated = vi.fn();
    submitWithImage(onCreated);
    await screen.findByText("Post failed");
    const replacement = new File(["fixed"], "fixed.png", { type: "image/png" });
    fireEvent.change(document.querySelector('input[type="file"]')!, { target: { files: [replacement] } });
    fireEvent.click(screen.getByRole("button", { name: "Retry attachment" }));
    await waitFor(() => expect(onCreated).toHaveBeenCalledOnce());
    expect(api.apiUploadImage).toHaveBeenLastCalledWith("/uploads", "tok", replacement, "?squad_id=s1");
    expect(api.apiPost).toHaveBeenLastCalledWith("/tasks/t1/messages", "tok", expect.anything());
  });

  it("refreshes the board when closing after a failed attachment", async () => {
    vi.mocked(api.apiUploadImage).mockRejectedValueOnce(new Error("Upload failed"));
    const onCreated = vi.fn();
    submitWithImage(onCreated);
    await screen.findByText("Upload failed");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onCreated).toHaveBeenCalledOnce();
    expect(api.apiPost).toHaveBeenCalledOnce();
  });

  it("keeps the form editable if task creation itself failed", async () => {
    vi.mocked(api.apiPost).mockRejectedValueOnce(new Error("Create failed"));
    const onCreated = vi.fn();
    submitWithImage(onCreated);
    await screen.findByText("Create failed");
    expect(screen.getByLabelText(/Title/)).toBeEnabled();
    expect(api.apiUploadImage).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Create task" }));
    await waitFor(() => expect(onCreated).toHaveBeenCalledOnce());
    expect(api.apiUploadImage).toHaveBeenCalledOnce();
  });

  it("skips the attachment flow when no file was picked", async () => {
    renderModal();
    fireEvent.change(screen.getByLabelText(/Title/), { target: { value: "Plain task" } });
    fireEvent.click(screen.getByRole("button", { name: "Create task" }));
    await waitFor(() =>
      expect(vi.mocked(api.apiPost).mock.calls.some((c) => c[0] === "/squads/s1/board/tasks")).toBe(true),
    );
    expect(vi.mocked(api.apiUploadImage)).not.toHaveBeenCalled();
  });

  it("rejects non-image files client-side", () => {
    renderModal();
    pickOption(screen.getByLabelText(/Assignee/), "a1");
    fireEvent.change(document.querySelector('input[type="file"]')!, {
      target: { files: [new File(["data"], "notes.txt", { type: "text/plain" })] },
    });
    expect(screen.getByText(/Only PNG, JPEG, GIF and WebP/)).toBeInTheDocument();
    expect(screen.queryByText("notes.txt")).not.toBeInTheDocument();
  });
});
