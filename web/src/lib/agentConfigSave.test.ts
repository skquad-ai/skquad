import { describe, expect, it } from "vitest";

import { agentConfigSaveBlockers, budgetOutOfRange } from "./agentConfigSave";

const ok = { promptBlocked: false, storageInvalid: false, turnBudget: "", chatBudget: "", primary: "m1" };

describe("budgetOutOfRange", () => {
  it("accepts an empty or blank field (platform default)", () => {
    expect(budgetOutOfRange("", 1, 512)).toBe(false);
    expect(budgetOutOfRange("   ", 1, 512)).toBe(false);
  });

  it("accepts the bounds and values between them", () => {
    expect(budgetOutOfRange("1", 1, 512)).toBe(false);
    expect(budgetOutOfRange("512", 1, 512)).toBe(false);
    expect(budgetOutOfRange("64", 1, 512)).toBe(false);
  });

  it("rejects values outside the bounds", () => {
    expect(budgetOutOfRange("0", 1, 512)).toBe(true);
    expect(budgetOutOfRange("513", 1, 512)).toBe(true);
    expect(budgetOutOfRange("1", 2, 128)).toBe(true);
  });

  it("leaves a non-number to the server", () => {
    expect(budgetOutOfRange("abc", 1, 512)).toBe(false);
  });
});

describe("agentConfigSaveBlockers", () => {
  it("is empty when nothing blocks the save", () => {
    expect(agentConfigSaveBlockers(ok)).toEqual([]);
  });

  it("lists every problem, in form order", () => {
    expect(
      agentConfigSaveBlockers({ promptBlocked: true, storageInvalid: true, turnBudget: "0", chatBudget: "200", primary: "" }),
    ).toEqual([
      "Fix the prompt errors before saving.",
      "Storage size is invalid.",
      "Turn budget must be between 1 and 512.",
      "Chat tool budget must be between 2 and 128.",
      "A primary model is required.",
    ]);
  });

  it("checks the chat budget against 2..128", () => {
    expect(agentConfigSaveBlockers({ ...ok, chatBudget: "1" })).toEqual(["Chat tool budget must be between 2 and 128."]);
    expect(agentConfigSaveBlockers({ ...ok, chatBudget: "128" })).toEqual([]);
  });
});
