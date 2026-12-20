// ADR-0029: the squad's internet access on its Settings.
import React from "react";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../lib/api";

const env = vi.hoisted(() => ({ apiGet: vi.fn(), apiPut: vi.fn() }));

vi.mock("../lib/api", async (importOriginal) => {
  const mod = await importOriginal<typeof import("../lib/api")>();
  return {
    ...mod,
    apiGet: (...args: unknown[]) => env.apiGet(...args),
    apiPut: (...args: unknown[]) => env.apiPut(...args),
  };
});

import { SquadHostsSection } from "./SquadHostsSection";

const npm = { id: "npm", label: "npm", hosts: ["registry.npmjs.org"] };

function body(over: Record<string, unknown> = {}) {
  return { hosts: [], allow: [], warnings: [], presets: [npm], active: true, etag: "e1", ...over };
}

function list() {
  return screen.getByLabelText("Allowed hosts");
}

beforeEach(() => {
  env.apiGet = vi.fn().mockResolvedValue(body());
  env.apiPut = vi.fn();
});

describe("SquadHostsSection", () => {
  it("shows the stored list and the preset state", async () => {
    env.apiGet.mockResolvedValue(body({ hosts: ["registry.npmjs.org", "a.example.com"] }));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    expect(await screen.findByLabelText("Allowed hosts")).toHaveValue("registry.npmjs.org\na.example.com");
    expect(screen.getByRole("checkbox", { name: "npm" })).toBeChecked();
    expect(screen.getByText(/2 of 100/)).toBeInTheDocument();
    expect(screen.queryByTestId("squad-hosts-inactive")).toBeNull();
    expect(screen.getByRole("button", { name: "Save" })).toHaveAttribute("aria-disabled", "true");
  });

  it("adds a preset's hosts and saves with the version it read", async () => {
    env.apiPut.mockResolvedValue(body({ hosts: ["registry.npmjs.org"], etag: "e2" }));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    await userEvent.click(await screen.findByRole("checkbox", { name: "npm" }));
    expect(list()).toHaveValue("registry.npmjs.org");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(env.apiPut).toHaveBeenCalledWith(
      "/squads/s1/egress",
      "tok",
      { hosts: ["registry.npmjs.org"], allow: [] },
      { headers: { "If-Match": '"e1"' } },
    );
    expect(await screen.findByText(/restart once/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Discard changes" })).toBeNull();
  });

  it("keeps direct grants unchanged when saving", async () => {
    const allow = [{ cidr: "10.1.0.0/16", ports: [5432], description: "db" }];
    env.apiGet.mockResolvedValue(body({ hosts: ["a.example.com"], allow }));
    env.apiPut.mockResolvedValue(body({ hosts: ["a.example.com", "b.example.com"], allow, etag: "e2" }));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    const grants = await screen.findByTestId("squad-direct-grants");
    expect(grants).toHaveTextContent("10.1.0.0/16");
    expect(grants).toHaveTextContent("5432");
    await userEvent.type(list(), "\nb.example.com");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(env.apiPut.mock.calls[0][2]).toEqual({ hosts: ["a.example.com", "b.example.com"], allow });
    expect(await screen.findByText(/within a minute/)).toBeInTheDocument();
  });

  it("shows a dash for a grant without a description and 'all' without ports", async () => {
    const allow = [
      { cidr: "10.2.0.0/16", description: "cache" },
      { cidr: "10.3.0.0/16", ports: [6379] },
      { cidr: "10.4.0.0/16", description: "" },
    ];
    env.apiGet.mockResolvedValue(body({ allow }));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    await screen.findByTestId("squad-direct-grants");
    const cells = (cidr: string) =>
      Array.from(screen.getByText(cidr).closest("tr")!.querySelectorAll("td")).map((td) => td.textContent);
    expect(cells("10.2.0.0/16")).toEqual(["10.2.0.0/16", "all", "cache"]);
    expect(cells("10.3.0.0/16")).toEqual(["10.3.0.0/16", "6379", "—"]);
    expect(cells("10.4.0.0/16")).toEqual(["10.4.0.0/16", "all", "—"]);
  });

  it("enables Save only for a changed list within the limit", async () => {
    env.apiGet.mockResolvedValue(body({ hosts: ["a.example.com"] }));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    const save = await screen.findByRole("button", { name: "Save" });
    expect(save).toHaveAttribute("aria-disabled", "true");
    await userEvent.type(list(), "\nb.example.com");
    expect(save).not.toHaveAttribute("aria-disabled");
    await userEvent.click(screen.getByRole("button", { name: "Discard changes" }));
    expect(save).toHaveAttribute("aria-disabled", "true");
  });

  it("says the list is not in force while the platform has it off", async () => {
    env.apiGet.mockResolvedValue(body({ active: false }));
    env.apiPut.mockResolvedValue(body({ hosts: ["a.example.com"], active: false, etag: "e2" }));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    expect(await screen.findByTestId("squad-hosts-inactive")).toBeInTheDocument();
    await userEvent.type(list(), "a.example.com");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(/take effect when internet access is turned on/)).toBeInTheDocument();
  });

  it("shows the control plane's warnings in plain words, hidden while editing", async () => {
    env.apiGet.mockResolvedValue(
      body({
        hosts: ["github.com"],
        warnings: ['host "github.com" serves or accepts arbitrary content (code hosting): x'],
      }),
    );
    render(<SquadHostsSection squadId="s1" token="tok" />);
    expect(await screen.findByTestId("squad-hosts-warnings")).toHaveTextContent(
      "github.com can serve or receive anything (code hosting)",
    );
    await userEvent.type(list(), "\na.example.com");
    expect(screen.queryByTestId("squad-hosts-warnings")).toBeNull();
  });

  it("refuses more than 100 hosts before sending", async () => {
    render(<SquadHostsSection squadId="s1" token="tok" />);
    const many = Array.from({ length: 101 }, (_, i) => `h${i}.example.com`).join(" ");
    await userEvent.click(await screen.findByLabelText("Allowed hosts"));
    await userEvent.paste(many);
    expect(screen.getByRole("alert")).toHaveTextContent("At most 100 hosts.");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(env.apiPut).not.toHaveBeenCalled();
  });

  it("shows a refused host and keeps the draft", async () => {
    env.apiPut.mockRejectedValue(new ApiError(400, 'host "10.0.0.1" is an IP address'));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    await userEvent.type(await screen.findByLabelText("Allowed hosts"), "10.0.0.1");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("alert")).toHaveTextContent('Not saved: host "10.0.0.1" is an IP address.');
    expect(list()).toHaveValue("10.0.0.1");
  });

  it("on a conflict loads the latest version and keeps the draft", async () => {
    env.apiPut.mockRejectedValue(new ApiError(412, "stale"));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    await userEvent.type(await screen.findByLabelText("Allowed hosts"), "a.example.com");
    env.apiGet.mockResolvedValue(body({ hosts: ["z.example.com"], etag: "e9" }));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("your edits were kept");
    expect(list()).toHaveValue("a.example.com");
    env.apiPut.mockResolvedValue(body({ hosts: ["a.example.com"], etag: "e10" }));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(env.apiPut).toHaveBeenCalledTimes(2));
    expect(env.apiPut.mock.calls[1][3]).toEqual({ headers: { "If-Match": '"e9"' } });
  });

  it("discards the draft", async () => {
    env.apiGet.mockResolvedValue(body({ hosts: ["a.example.com"] }));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    await userEvent.type(await screen.findByLabelText("Allowed hosts"), "\nb.example.com");
    await userEvent.click(screen.getByRole("button", { name: "Discard changes" }));
    expect(list()).toHaveValue("a.example.com");
  });

  it("is read-only for a platform admin who does not own the squad", async () => {
    env.apiGet.mockResolvedValue(body({ hosts: ["a.example.com"] }));
    render(<SquadHostsSection squadId="s1" token="tok" readOnly />);
    expect(await screen.findByLabelText("Allowed hosts")).toHaveAttribute("readonly");
    expect(screen.getByRole("checkbox", { name: "npm" })).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
    expect(screen.getByText("Only the squad owner can change this list.")).toBeInTheDocument();
  });

  it("is hidden when the control plane has no egress settings", async () => {
    env.apiGet.mockRejectedValue(new ApiError(404, "not found"));
    const { container } = render(<SquadHostsSection squadId="s1" token="tok" />);
    await waitFor(() => expect(env.apiGet).toHaveBeenCalled());
    await waitFor(() => expect(container).toBeEmptyDOMElement());
  });

  it("offers a retry when loading fails", async () => {
    env.apiGet.mockRejectedValueOnce(new ApiError(500, "boom"));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load this squad's internet access: boom");
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByLabelText("Allowed hosts")).toBeInTheDocument();
  });

  it("explains a 403 without a retry", async () => {
    env.apiGet.mockRejectedValue(new ApiError(403, "forbidden"));
    render(<SquadHostsSection squadId="s1" token="tok" />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Only the squad owner can see");
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });
});
