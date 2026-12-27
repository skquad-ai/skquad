"use client";

// Dashboard (S-116) — landing page. One aggregated GET /dashboard call
// powers squads + agents, costs, provider liveness and the resource
// overview. Platform admins see everything (scope "all"); everyone else
// sees owned + granted squads.
//
// S-190 adds GET /dashboard/usage: daily stacked-bar histograms per squad
// and per agent with a tokens/cost toggle, and cost + token counts per
// provider and per model in the AI Providers section.
//
// S-399 (UI v3): four metric cards (Users for admins, Squads, Agents with
// running and error counts, Cost over a date range that defaults to this
// month and covers the whole platform for admins). Every agent in scope is
// in the usage series. Resources have their own page.
//
// Health checks and current activity reflect the latest poll, independent
// of the date range. An older API without /dashboard/health still shows
// activity, usage and providers.

import { useState } from "react";
import { BarChart } from "../../components/BarChart";
import { EmptyState } from "../../components/EmptyState";
import { Loading } from "../../components/Loading";
import { MetricTile } from "../../components/MetricTile";
import { ProviderTilesGrid } from "../../components/ProviderTiles";
import { NeedsAttention, PlatformServices, RecentErrors, StorageCard } from "../../components/PlatformHealth";
import { ModeToggle, SourceToggle } from "../../components/ChartToggles";
import { DateRangePicker, rangeIsValid, type DateRange } from "../../components/DateRangePicker";
import { useApi } from "../../lib/useApi";
import { formatCompact, formatMoneyCents, plural } from "../../lib/format";
import {
  buildStackedChart,
  providerUsageMap,
  type ChartMode,
  type ChartSource,
  type DashboardUsagePayload,
} from "../../lib/usage";
import type { AdminBudgetsPayload } from "../../lib/costs";
import {
  attentionTiles,
  blockedTaskCount,
  monthPace,
  nearLimit,
  type DashboardHealthPayload,
} from "../../lib/dashboardHealth";
import {
  costRangeFor,
  dashboardTotals,
  formatCostRangeShort,
  type DashboardPayload,
  type DashboardTotals,
} from "../../lib/dashboard";
import { CurrentActivity } from "./CurrentActivity";

const POLL_MS = 30_000;

// S-189/S3776: helpers extracted from DashboardPage — identical
// behaviour, smaller cognitive surface in the page component.
function makeValueFormatter(mode: ChartMode, currency: string): (n: number) => string {
  return mode === "cost"
    ? (n: number) => formatMoneyCents(n, currency)
    : (n: number) => formatCompact(n);
}

interface UsageCharts {
  readonly squads: ReturnType<typeof buildStackedChart>;
  readonly agents: ReturnType<typeof buildStackedChart>;
}

function buildUsageCharts(usage: DashboardUsagePayload | null, mode: ChartMode): UsageCharts {
  const days = usage?.days ?? [];
  return {
    squads: buildStackedChart(days, usage?.by_squad ?? [], mode),
    agents: buildStackedChart(days, usage?.by_agent ?? [], mode),
  };
}

// usageLabels names the chart's series ("3 squads") and the shown range.
// S-426: the date range drives the whole page: the Cost card, the chart
// and the provider cards. The server's echo wins; while
// a custom range is incomplete the last request's range still shows.
function usageLabels(
  usage: DashboardUsagePayload | null | undefined,
  range: DateRange,
  source: ChartSource,
): { seriesNoun: string; rangeLabel: string } {
  const seriesCount = (source === "agents" ? usage?.by_agent : usage?.by_squad)?.length ?? 0;
  const seriesNoun = plural(seriesCount, source === "agents" ? "agent" : "squad");
  const shownRange = usage?.range ?? (rangeIsValid(range) ? { from: range.from, to: range.to } : null);
  if (!shownRange) {
    return { seriesNoun, rangeLabel: "last 30 days" };
  }
  return { seriesNoun, rangeLabel: formatCostRangeShort(shownRange.from, shownRange.to) };
}

// budgetsNearLimit counts the budgets at or over 80% used: an admin's
// every user's, a member their own (0 or 1).
function budgetsNearLimit(
  isAdmin: boolean,
  adminUsers: AdminBudgetsPayload["users"] | undefined,
  ownBudget: DashboardHealthPayload["budget"],
): number {
  if (isAdmin) return (adminUsers ?? []).filter((b) => nearLimit(b)).length;
  return nearLimit(ownBudget) ? 1 : 0;
}

export default function DashboardPage() {
  const { data, loading, error } = useApi<DashboardPayload>("/dashboard", POLL_MS);
  const [range, setRange] = useState<DateRange>(() => ({ preset: "this-month", ...costRangeFor("this-month", new Date()) }));
  const rangeQuery = rangeIsValid(range) ? `&from=${range.from}&to=${range.to}` : "";
  const { data: usage, error: usageError } = useApi<DashboardUsagePayload>(`/dashboard/usage?days=30${rangeQuery}`, POLL_MS);
  // S-431: platform health. An older API answers 404: the new sections
  // stay hidden and no error shows.
  const { data: health, error: healthError, errorStatus: healthStatus } = useApi<DashboardHealthPayload>("/dashboard/health", POLL_MS);
  const [mode, setMode] = useState<ChartMode>("tokens");
  const [source, setSource] = useState<ChartSource>("squads");
  const totals = dashboardTotals(data);
  const isAdmin = data?.scope === "all";
  const currency = usage?.currency ?? "USD";
  const formatValue = makeValueFormatter(mode, currency);
  const charts = buildUsageCharts(usage, mode);
  const usageChart = source === "agents" ? charts.agents : charts.squads;
  const providerUsage = providerUsageMap(usage?.providers);
  // S-416: the platform monthly limit under the Cost card (admins only;
  // the endpoint is platform_admin-only on the server too).
  const { data: budgets, error: budgetError } = useApi<AdminBudgetsPayload>(isAdmin ? "/admin/budgets" : "", POLL_MS);
  const missingBudget = isAdmin && !budgets;
  const { seriesNoun, rangeLabel } = usageLabels(usage, range, source);
  // Rendered on every poll, so relative times stay current.
  // eslint-disable-next-line react-hooks/purity -- intentional: the poll re-render is what ages the times.
  const now = Date.now();
  const tiles = attentionTiles({
    isAdmin,
    blockedTasks: blockedTaskCount(data?.squads),
    agentsInError: totals.agentsError,
    health: health ?? null,
    budgetsNearLimit: budgetsNearLimit(isAdmin, budgets?.users, health?.budget),
  }).filter((tile) => !missingBudget || tile.id !== "budget");

  return (
    <div className="dashboard">
      <div className="page-head">
        <h1 className="page-title">Dashboard</h1>
        {data ? (
          <span className="page-head-sub">
            {isAdmin ? "Platform-wide · you are a platform admin" : "Your squads and the ones shared with you"}
          </span>
        ) : null}
        <div className="page-head-actions">
          <DateRangePicker range={range} onChange={setRange} label="Date range" />
        </div>
      </div>
      {error ? <div className="notice error">{error}</div> : null}
      {usageError ? <div className="notice error">Usage series unavailable: {usageError}</div> : null}
      {healthError && healthStatus !== 404 ? <div className="notice error">Platform health unavailable. {healthError}</div> : null}
      {budgetError ? <div className="notice error">Budget check unavailable. {budgetError}</div> : null}
      {loading && !data ? (
        <Loading block hint="Checking services, squads, costs and providers.">Loading your dashboard…</Loading>
      ) : data ? (
        <>
          <MetricGrid
            totals={totals}
            isAdmin={isAdmin}
            usage={usage}
            currency={currency}
            range={range}
            platformBudget={budgets?.platform}
            health={health}
          />

          {health ? (
            <>
              <NeedsAttention tiles={tiles} checksIncomplete={missingBudget} />
              <PlatformServices
                services={health.services}
                conditions={health.conditions}
                checkedAt={health.checked_at}
                now={now}
              />
            </>
          ) : null}

          <div className="dashboard-pair">
            <CurrentActivity squads={data.squads ?? []} />
            <section className="card dashboard-section dashboard-usage" aria-labelledby="dashboard-usage">
              <div className="dashboard-section-head">
                <h2 id="dashboard-usage">Daily usage</h2>
                <span className="dashboard-section-sub">{rangeLabel} · {seriesNoun}</span>
              </div>
              <div className="chart-toggles">
                <SourceToggle source={source} onChange={setSource} />
                <ModeToggle mode={mode} onChange={setMode} />
              </div>
              {usage ? <BarChart model={usageChart} formatValue={formatValue} height={190} maxDayLabels={4} /> : null}
              {!usage && !usageError ? <Loading>Loading usage…</Loading> : null}
            </section>
          </div>

          <div className="dashboard-pair">
            <ProvidersSection providers={data.providers} providerUsage={providerUsage} currency={currency} />
            {health?.storage ? <StorageCard storage={health.storage} /> : null}
          </div>

          {health ? <RecentErrors errors={health.recent_errors} showAuditLink={isAdmin} now={now} /> : null}
        </>
      ) : null}
    </div>
  );
}

// S-416: AI providers as one-line cards (status dot, name, latency · cost).
function ProvidersSection({
  providers,
  providerUsage,
  currency,
}: {
  readonly providers?: DashboardPayload["providers"];
  readonly providerUsage: ReturnType<typeof providerUsageMap>;
  readonly currency: string;
}) {
  return (
    <section className="dashboard-section" aria-labelledby="dashboard-providers">
      <div className="dashboard-section-head">
        <h2 id="dashboard-providers">AI providers</h2>
      </div>
      {(providers?.length ?? 0) === 0 ? (
        <EmptyState title="No providers registered" hint="Platform admins can register providers in AI models." />
      ) : (
        <ProviderTilesGrid providers={providers!} usageMap={providerUsage} currency={currency} />
      )}
    </section>
  );
}

// S-189/S3776: the tiles grid extracted from DashboardPage (cognitive
// complexity split). S-431: Users shows who was active in the last 15
// minutes (admins only, from /dashboard/health).
function MetricGrid({
  totals,
  isAdmin,
  usage,
  currency,
  range,
  platformBudget,
  health,
}: {
  readonly totals: DashboardTotals;
  readonly isAdmin: boolean;
  readonly usage: DashboardUsagePayload | null;
  readonly currency: string;
  readonly range: DateRange;
  readonly platformBudget?: AdminBudgetsPayload["platform"];
  readonly health: DashboardHealthPayload | null;
}) {
  const users = health?.users;
  return (
    <div className="metric-grid">
      {isAdmin && users ? (
        <MetricTile
          label="Users"
          value={users.total}
          sub={
            <span className="metric-counts">
              <span className={users.active > 0 ? "is-active" : undefined}>
                <span className="metric-dot is-active" aria-hidden="true" />
                {users.active} active in the last {users.window_minutes} min
              </span>
            </span>
          }
        />
      ) : null}
      {isAdmin && !users && usage?.platform ? <MetricTile label="Users" value={usage.platform.users} sub="on the platform" /> : null}
      <MetricTile label="Squads" value={totals.squads} sub={isAdmin ? "all squads" : "owned and shared with you"} />
      <MetricTile
        label="Agents"
        value={totals.agents}
        attention={totals.agentsError > 0}
        sub={
          <span className="metric-counts">
            <span className="is-running">
              <span className="metric-dot is-running" aria-hidden="true" />
              {totals.agentsRunning} running
            </span>
            <span className={totals.agentsError > 0 ? "is-error" : undefined}>
              <span className="metric-dot is-error" aria-hidden="true" />
              {totals.agentsError} in error
            </span>
          </span>
        }
      />
      <CostTile
        usage={usage}
        currency={currency}
        isAdmin={isAdmin}
        range={range}
        platformBudget={platformBudget}
        ownBudget={health?.budget ?? undefined}
      />
    </div>
  );
}

// CostTile: cost over the header's date range, which shows in the card's
// corner. Admins see the whole platform; the server applies the same scope
// as the rest of the dashboard. For "This month" the bar shows the monthly
// limit (the platform's for admins, the member's own budget otherwise) and
// S-431 adds where the month is heading at the current pace.
function CostTile({
  usage,
  currency,
  isAdmin,
  range,
  platformBudget,
  ownBudget,
}: {
  readonly usage: DashboardUsagePayload | null;
  readonly currency: string;
  readonly isAdmin: boolean;
  readonly range: DateRange;
  readonly platformBudget?: AdminBudgetsPayload["platform"];
  readonly ownBudget?: DashboardHealthPayload["budget"];
}) {
  // A control plane older than S-399 sends no range; for "This month" its
  // month-to-date figure is the same number.
  const shown =
    usage?.range ??
    (usage && range.preset === "this-month" ? { from: range.from, to: range.to, cost: usage.squad_mtd_cost ?? 0 } : undefined);
  const from = shown?.from ?? range.from;
  const to = shown?.to ?? range.to;
  // The limit is monthly, so the bar shows only for "This month".
  const thisMonth = range.preset === "this-month";
  const limitBar = thisMonth ? costLimit(isAdmin, platformBudget, ownBudget) : null;
  const scope = isAdmin ? "whole platform" : "your squads";
  return (
    <MetricTile
      label="Cost"
      value={shown ? formatMoneyCents(shown.cost, currency) : "—"}
      sub={limitBar ? undefined : scope}
      action={from && to ? <span className="metric-aside">{formatCostRangeShort(from, to)}</span> : undefined}
    >
      {limitBar ? <LimitBar {...limitBar} /> : null}
    </MetricTile>
  );
}

type LimitBarProps = { readonly spent: number; readonly limit: number; readonly noun: string };

// costLimit picks the Cost card's monthly limit: the platform limit for
// admins, the member's own budget otherwise. Null when none is set.
function costLimit(
  isAdmin: boolean,
  platformBudget?: AdminBudgetsPayload["platform"],
  ownBudget?: DashboardHealthPayload["budget"],
): LimitBarProps | null {
  if (isAdmin) {
    const limit = platformBudget?.platform_monthly_limit_usd;
    return limit && platformBudget ? { spent: platformBudget.platform_mtd_cost, limit, noun: "platform limit" } : null;
  }
  const limit = ownBudget?.monthly_budget_usd;
  return limit && ownBudget ? { spent: ownBudget.mtd_cost, limit, noun: "monthly budget" } : null;
}

// LimitBar: month-to-date spend against a monthly limit, "41% of the
// $1,000 platform limit · on pace for $918" (Dashboard board). The pace
// turns amber when it would pass the limit.
function LimitBar({ spent, limit, noun }: LimitBarProps) {
  const pct = Math.round((spent / limit) * 100);
  const amount = formatMoneyCents(limit).replace(/\.00$/, "");
  const over = spent > limit;
  const pace = monthPace(spent, new Date());
  const paceOver = pace > limit;
  const paceText = `on pace for ${formatMoneyCents(pace).replace(/\.00$/, "")}`;
  const whose = noun === "platform limit" ? "the" : "your";
  return (
    <div className={over ? "metric-limit is-over" : "metric-limit"}>
      <div className="metric-limit-track" aria-hidden="true">
        <div className="metric-limit-fill" style={{ width: `${Math.min(100, pct)}%` }} />
      </div>
      <span className="metric-sub">
        {over ? `Over ${whose} ${amount} ${noun} (${pct}%)` : `${pct}% of ${whose} ${amount} ${noun}`}
        {" · "}
        <span className={paceOver ? "metric-pace is-over" : "metric-pace"}>{paceText}</span>
      </span>
    </div>
  );
}
