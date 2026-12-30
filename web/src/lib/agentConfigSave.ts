// Save checks for the agent page's Settings form: why Save is blocked,
// one message per problem, shown in the save bar.

// budgetOutOfRange: an empty field follows the platform default. A
// value that is not a number is left to the server, as before.
export function budgetOutOfRange(value: string, min: number, max: number): boolean {
  return value.trim() !== "" && (Number(value) < min || Number(value) > max);
}

export function agentConfigSaveBlockers(input: {
  readonly promptBlocked: boolean;
  readonly storageInvalid: boolean;
  readonly turnBudget: string;
  readonly chatBudget: string;
  readonly primary: string;
}): string[] {
  return [
    input.promptBlocked ? "Fix the prompt errors before saving." : "",
    input.storageInvalid ? "Storage size is invalid." : "",
    budgetOutOfRange(input.turnBudget, 1, 512) ? "Turn budget must be between 1 and 512." : "",
    budgetOutOfRange(input.chatBudget, 2, 128) ? "Chat tool budget must be between 2 and 128." : "",
    input.primary === "" ? "A primary model is required." : "",
  ].filter(Boolean);
}
