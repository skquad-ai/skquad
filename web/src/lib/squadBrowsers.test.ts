import { describe, expect, it } from "vitest";
import { browsersLimitText, browsersText, parseBrowsersText, type SquadBrowsersView } from "./squadBrowsers";

const view: SquadBrowsersView = { squad_id: "s1", max_at_once: null, default: 3, effective: 3, min: 1, max: 10, active: true };

describe("squadBrowsers (S-507)", () => {
  it("parses the field", () => {
    expect(parseBrowsersText("", view)).toBeNull();
    expect(parseBrowsersText("  ", view)).toBeNull();
    expect(parseBrowsersText("1", view)).toBe(1);
    expect(parseBrowsersText(" 10 ", view)).toBe(10);
    expect(parseBrowsersText("0", view)).toBeUndefined();
    expect(parseBrowsersText("11", view)).toBeUndefined();
    expect(parseBrowsersText("2.5", view)).toBeUndefined();
    expect(parseBrowsersText("two", view)).toBeUndefined();
  });

  it("renders values", () => {
    expect(browsersText(view)).toBe("");
    expect(browsersText({ ...view, max_at_once: 4 })).toBe("4");
    expect(browsersLimitText(3)).toBe("3");
    expect(browsersLimitText(0)).toBe("no limit");
  });
});
