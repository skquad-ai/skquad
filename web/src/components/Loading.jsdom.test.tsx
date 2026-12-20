import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { Loading } from "./Loading";

describe("Loading", () => {
  it("keeps one status with a visible message and optional hint", () => {
    render(<Loading block hint="Fetching recent events.">Loading audit log…</Loading>);
    const status = screen.getByRole("status");
    expect(status.tagName).toBe("OUTPUT");
    expect(status).toHaveClass("empty-state", "loading-block");
    expect(status).toHaveTextContent("Loading audit log…");
    expect(status).toHaveTextContent("Fetching recent events.");
    expect(status.querySelector('[aria-hidden="true"]')).toBeInTheDocument();
  });

  it("preserves the accessible name of an action and clears on completion", () => {
    const { rerender } = render(<button disabled><Loading>Saving…</Loading></button>);
    expect(screen.getByRole("button", { name: "Saving…" })).toBeDisabled();
    rerender(<button>Save</button>);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("announces an icon-only status without adding visible text", () => {
    const { rerender } = render(<Loading compact label="Loading cost…" />);
    expect(screen.getByRole("status", { name: "Loading cost…" })).toHaveTextContent(/^$/);
    rerender(<Loading />);
    const status = screen.getByRole("status");
    expect(status.tagName).toBe("OUTPUT");
    expect(status).toHaveClass("loading-inline");
    expect(status).toHaveTextContent("Loading…");
  });
});
