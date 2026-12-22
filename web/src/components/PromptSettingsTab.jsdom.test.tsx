// S-439: the organization prompt editor keeps what was saved on screen
// while its settings re-read is still in flight.
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

const env = vi.hoisted(() => ({
  settings: null as Record<string, unknown> | null,
  apiPut: vi.fn(),
  apiGet: vi.fn(),
}));

vi.mock("../lib/auth", () => ({
  useAuth: () => ({ user: { id: "u1" }, token: "tok", mode: "token", logout: vi.fn() }),
}));

vi.mock("../lib/api", () => ({
  apiPut: (...args: unknown[]) => env.apiPut(...args),
  apiGet: (...args: unknown[]) => env.apiGet(...args),
}));

vi.mock("./PromptTierEditor", () => ({
  PromptTierEditor: ({ content, onChange, onSave, saveLabel }: {
    content: string;
    onChange: (v: string) => void;
    onSave: () => void | Promise<void>;
    saveLabel: string;
  }) => (
    <div>
      <textarea aria-label="tier-editor" value={content} onChange={(e) => onChange(e.target.value)} />
      <button type="button" onClick={() => void onSave()}>
        {saveLabel}
      </button>
    </div>
  ),
}));

import { OrganizationPromptTab } from "./PromptSettingsTab";

beforeEach(() => {
  env.settings = {
    org_name: "Acme",
    org_prompt: "old prompt",
    tokens: 2,
    soft_warn: 0,
    hard_cap: 0,
    updated_at: "2026-12-15T00:00:00Z",
    updated_by: "ross",
  };
  env.apiPut = vi.fn().mockResolvedValue(null);
  env.apiGet = vi.fn(async (path: string) => path === "/settings/prompt" ? env.settings : { revisions: [] });
});

describe("OrganizationPromptTab save", () => {
  it("prefills from the loaded settings", async () => {
    render(<OrganizationPromptTab />);
    await waitFor(() => expect(screen.getByLabelText("tier-editor")).toHaveValue("old prompt"));
    expect(screen.getByPlaceholderText("Acme Corp")).toHaveValue("Acme");
  });

  it("keeps the saved text while the re-read has not landed", async () => {
    const user = userEvent.setup();
    const view = render(<OrganizationPromptTab />);
    await waitFor(() => expect(screen.getByLabelText("tier-editor")).toHaveValue("old prompt"));
    await user.clear(screen.getByLabelText("tier-editor"));
    await user.type(screen.getByLabelText("tier-editor"), "new prompt");
    await user.clear(screen.getByPlaceholderText("Acme Corp"));
    await user.type(screen.getByPlaceholderText("Acme Corp"), " Acme Ltd ");
    await user.click(screen.getByRole("button", { name: "Save org prompt" }));
    await waitFor(() => expect(env.apiGet.mock.calls.filter(([path]) => path === "/settings/prompt")).toHaveLength(2));
    expect(env.apiPut).toHaveBeenCalledWith("/settings/prompt", "tok", { org_name: "Acme Ltd", org_prompt: "new prompt" });
    // The hook still answers with the old settings.
    view.rerender(<OrganizationPromptTab />);
    expect(screen.getByLabelText("tier-editor")).toHaveValue("new prompt");
    expect(screen.getByPlaceholderText("Acme Corp")).toHaveValue("Acme Ltd");
  });

  it("shows the first saved revision immediately and lets the user view it", async () => {
    const user = userEvent.setup();
    env.settings = { ...env.settings, org_prompt: "" };
    env.apiPut.mockImplementationOnce(async () => {
      const revision = { id: "r1", saved_at: new Date().toISOString(), tokens: 3, content: "First instruction" };
      env.apiGet.mockImplementation(async (path: string) =>
        path === "/settings/prompt" ? env.settings : { revisions: [revision] },
      );
    });
    render(<OrganizationPromptTab />);
    await screen.findByText("No saved revisions yet");
    await user.type(screen.getByLabelText("tier-editor"), "First instruction");
    await user.click(screen.getByRole("button", { name: "Save org prompt" }));
    await user.click(await screen.findByRole("button", { name: "View" }));
    expect(screen.getByText("First instruction", { selector: "pre" })).toBeInTheDocument();
    expect(screen.queryByText("No saved revisions yet")).not.toBeInTheDocument();
  });
});
