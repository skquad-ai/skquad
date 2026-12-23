// S-507: how many of a squad's agents may run a browser at once.
import React from "react";
import { render, screen } from "@testing-library/react";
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

import { SquadBrowsersSection } from "./SquadBrowsersSection";

function view(over: Record<string, unknown> = {}) {
  return { squad_id: "s1", max_at_once: null, default: 3, effective: 3, min: 1, max: 10, active: true, ...over };
}

function field() {
  return screen.getByLabelText("Browsers at once");
}

beforeEach(() => {
  env.apiGet = vi.fn().mockResolvedValue(view());
  env.apiPut = vi.fn();
});

describe("SquadBrowsersSection", () => {
  it("shows the platform default when the squad has no value", async () => {
    render(<SquadBrowsersSection squadId="s1" token="tok" />);
    expect(await screen.findByLabelText("Browsers at once")).toHaveValue("");
    expect(field()).toHaveAttribute("placeholder", "Default (3)");
    expect(screen.getByText(/In force now: 3/)).toBeInTheDocument();
    expect(screen.queryByTestId("squad-browsers-inactive")).toBeNull();
    expect(screen.getByRole("button", { name: "Save" })).toHaveAttribute("aria-disabled", "true");
  });

  it("saves the squad's own value", async () => {
    env.apiPut.mockResolvedValue(view({ max_at_once: 5, effective: 5 }));
    render(<SquadBrowsersSection squadId="s1" token="tok" />);
    await userEvent.type(await screen.findByLabelText("Browsers at once"), "5");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(env.apiPut).toHaveBeenCalledWith("/squads/s1/browsers", "tok", { max_at_once: 5 });
    expect(await screen.findByText(/Up to 5 of the squad's agents/)).toBeInTheDocument();
    expect(field()).toHaveValue("5");
    expect(screen.getByText(/In force now: 5/)).toBeInTheDocument();
  });

  it("an empty field goes back to the platform default", async () => {
    env.apiGet.mockResolvedValue(view({ max_at_once: 5, effective: 5 }));
    env.apiPut.mockResolvedValue(view());
    render(<SquadBrowsersSection squadId="s1" token="tok" />);
    await userEvent.clear(await screen.findByLabelText("Browsers at once"));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(env.apiPut).toHaveBeenCalledWith("/squads/s1/browsers", "tok", { max_at_once: null });
    expect(await screen.findByText(/uses the platform default \(3\)/)).toBeInTheDocument();
  });

  it("refuses a number out of range", async () => {
    render(<SquadBrowsersSection squadId="s1" token="tok" />);
    await userEvent.type(await screen.findByLabelText("Browsers at once"), "11");
    expect(screen.getByRole("alert")).toHaveTextContent("Enter a number from 1 to 10");
    expect(screen.getByRole("button", { name: "Save" })).toHaveAttribute("aria-disabled", "true");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(env.apiPut).not.toHaveBeenCalled();
  });

  it("says when the platform does not run a browser per agent", async () => {
    env.apiGet.mockResolvedValue(view({ active: false }));
    render(<SquadBrowsersSection squadId="s1" token="tok" />);
    expect(await screen.findByTestId("squad-browsers-inactive")).toHaveTextContent("has no effect");
  });

  it("is hidden on a control plane without the setting", async () => {
    env.apiGet.mockRejectedValue(new ApiError(404, "not found"));
    const { container } = render(<SquadBrowsersSection squadId="s1" token="tok" />);
    await vi.waitFor(() => expect(env.apiGet).toHaveBeenCalled());
    await Promise.resolve();
    expect(container).toBeEmptyDOMElement();
  });

  it("shows a save error", async () => {
    env.apiPut.mockRejectedValue(new ApiError(403, "forbidden"));
    render(<SquadBrowsersSection squadId="s1" token="tok" />);
    await userEvent.type(await screen.findByLabelText("Browsers at once"), "4");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("forbidden");
  });
});
