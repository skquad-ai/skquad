// S-507: how many of a squad's agents may have a browser running at once
// (GET/PUT /squads/{id}/browsers). Unset (null) means the platform default.

import { apiGet, apiPut } from "./api";

export type SquadBrowsersView = {
  readonly squad_id: string;
  // The squad's own value; null = the platform default applies.
  readonly max_at_once: number | null;
  // The platform default and the value in force (0 = no limit).
  readonly default: number;
  readonly effective: number;
  readonly min: number;
  readonly max: number;
  // Whether the platform runs a browser per agent, so the value matters.
  readonly active: boolean;
};

function browsersPath(squadId: string): string {
  return `/squads/${squadId}/browsers`;
}

export function readSquadBrowsers(squadId: string, token: string): Promise<SquadBrowsersView> {
  return apiGet<SquadBrowsersView>(browsersPath(squadId), token);
}

export function writeSquadBrowsers(squadId: string, token: string, maxAtOnce: number | null): Promise<SquadBrowsersView> {
  return apiPut<SquadBrowsersView>(browsersPath(squadId), token, { max_at_once: maxAtOnce });
}

/** The input text for a view: the squad's own value, or empty for the
 *  platform default. */
export function browsersText(view: SquadBrowsersView): string {
  return view.max_at_once === null ? "" : String(view.max_at_once);
}

/** Parses the input: empty is the platform default (null), a whole number
 *  in range is the value, anything else is invalid (undefined). */
export function parseBrowsersText(text: string, view: SquadBrowsersView): number | null | undefined {
  const trimmed = text.trim();
  if (trimmed === "") return null;
  if (!/^\d+$/.test(trimmed)) return undefined;
  const n = Number(trimmed);
  return n >= view.min && n <= view.max ? n : undefined;
}

/** "3", or "no limit" for 0. */
export function browsersLimitText(n: number): string {
  return n > 0 ? String(n) : "no limit";
}
