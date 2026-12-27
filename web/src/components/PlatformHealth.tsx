// S-431 (ADR-0026): the dashboard's platform health sections: Needs
// attention, Platform services, Storage and Recent errors. Plain words
// only; no Kubernetes terms reach the screen.

import Link from "next/link";
import { EmptyState } from "./EmptyState";
import { IconChevronDown } from "./icons";
import { formatRelativeTime, plural } from "../lib/format";
import {
  conditionText,
  errorSource,
  errorText,
  errorWhere,
  formatAgo,
  formatBytes,
  serviceState,
  serviceText,
  serviceUptime,
  servicesSummary,
  type AttentionTile,
  type DashboardHealthPayload,
  type PlatformCondition,
  type PlatformService,
} from "../lib/dashboardHealth";

export function NeedsAttention({ tiles, checksIncomplete }: {
  readonly tiles: readonly AttentionTile[];
  readonly checksIncomplete: boolean;
}) {
  const active = tiles.filter((tile) => tile.count > 0);
  // Keep the user's choice between polls, but reveal a newly flagged check.
  const affected = active.map((tile) => tile.id).join(",");
  return (
    <section className="card dashboard-checks" aria-labelledby="dashboard-attention">
      <details key={affected} open={active.length > 0}>
        <summary className="dashboard-section-head">
          <h2 id="dashboard-attention">Needs attention</h2>
          <span className={active.length || checksIncomplete ? "checks-warning" : "checks-clear"}>
            {active.length > 0 ? `${active.length} of ${tiles.length} checks flagged` : null}
            {!active.length && !checksIncomplete ? "No open alerts" : null}
            {checksIncomplete ? <span>Some checks unavailable</span> : null}
          </span>
          <IconChevronDown size={16} />
        </summary>
        <div className="attention-grid">
          {[...active, ...tiles.filter((tile) => tile.count === 0)].map((tile) => (
            <Link
              key={tile.id}
              href={tile.href}
              prefetch={false}
              className={tile.count > 0 ? `attention-tile is-${tile.tone}` : "attention-tile"}
              aria-label={`${tile.label}: ${tile.count}`}
            >
              <span className="attention-label">{tile.label}</span>
              <span className="attention-count">{tile.count}</span>
            </Link>
          ))}
        </div>
      </details>
    </section>
  );
}

export function PlatformServices({
  services,
  conditions = [],
  checkedAt,
  now,
}: {
  readonly services: readonly PlatformService[];
  readonly conditions?: readonly PlatformCondition[];
  readonly checkedAt?: string;
  readonly now: number;
}) {
  const issues = services.filter((svc) => svc.status !== "healthy");
  // A platform warning can appear even when every reported service is healthy.
  const affected = [...issues, ...conditions].map((item) => item.id).join(",");
  const hasWarnings = issues.length > 0 || conditions.length > 0;
  const summary = services.length > 0 ? servicesSummary(services) : "No service status";
  const checked = checkedAt ? ` · checked ${formatRelativeTime(checkedAt)}` : "";
  return (
    <section className="card dashboard-checks" aria-labelledby="dashboard-services">
      <details key={affected} open={hasWarnings}>
        <summary className="dashboard-section-head">
          <h2 id="dashboard-services">Platform services</h2>
          <span className={hasWarnings || !services.length ? "checks-warning" : "checks-clear"}>
            {summary}
            {conditions.length > 0 ? <span> · {plural(conditions.length, "warning")}</span> : null}
            <span className="dashboard-section-sub">{checked}</span>
          </span>
          <IconChevronDown size={16} />
        </summary>
        {conditions.map((condition) => (
          <output key={condition.id} className="notice warn">
            {conditionText(condition)}
          </output>
        ))}
        {services.length === 0 ? (
          <EmptyState title="This install does not report the status of its services." />
        ) : (
          <div className="table-frame">
            <table className="data-table services-table">
              <thead>
                <tr>
                  <th scope="col">Service</th>
                  <th scope="col">Status</th>
                  <th scope="col">Version</th>
                  <th scope="col">Uptime</th>
                </tr>
              </thead>
              <tbody>
                {services.map((svc) => (
                  <ServiceRow key={svc.id} svc={svc} now={now} />
                ))}
              </tbody>
            </table>
          </div>
        )}
      </details>
    </section>
  );
}

function ServiceRow({ svc, now }: { readonly svc: PlatformService; readonly now: number }) {
  const text = serviceText(svc.id);
  const state = serviceState(svc);
  const uptime = serviceUptime(svc, now);
  return (
    <tr>
      <th scope="row">
        <span className="service-name">{text.name}</span>
        {text.about ? <span className="service-about">{text.about}</span> : null}
      </th>
      <td>
        <span className={`service-state is-${state.tone}`}>
          <span className="service-dot" aria-hidden="true" />
          {state.label}
        </span>
        {state.detail ? <span className="service-detail">{state.detail}</span> : null}
      </td>
      <td className="mono service-version">
        <span className="service-mobile-label" aria-hidden="true">Version </span>{svc.version ? svc.version : "—"}
      </td>
      <td className={uptime.recentRestart ? "service-uptime is-restarted" : "service-uptime"}>
        {uptime.recentRestart ? null : <span className="service-mobile-label" aria-hidden="true">Uptime </span>}
        {uptime.text}
      </td>
    </tr>
  );
}

export function StorageCard({ storage }: { readonly storage: NonNullable<DashboardHealthPayload["storage"]> }) {
  return (
    <section className="dashboard-section" aria-labelledby="dashboard-storage">
      <div className="dashboard-section-head">
        <h2 id="dashboard-storage">Storage</h2>
      </div>
      <div className="card storage-card">
        <div className="storage-figure">
          <span className="metric-label">Database</span>
          <span className="storage-value mono">{formatBytes(storage.database_bytes)}</span>
          <span className="metric-sub">Whole platform</span>
        </div>
        <div className="storage-figure">
          <span className="metric-label">Agent memory</span>
          <span className="storage-value mono">{formatBytes(storage.memory_bytes)}</span>
          <span className="metric-sub">
            {storage.memories_estimated ? "About " : ""}
            {storage.memories.toLocaleString("en-AU")} {storage.memories === 1 ? "memory" : "memories"}
          </span>
        </div>
      </div>
    </section>
  );
}

function AlertIcon({ className }: { readonly className?: string }) {
  return (
    <svg className={className} width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
      <circle cx="12" cy="12" r="9" />
      <path d="M12 7.5v5.5M12 16.5v.01" />
    </svg>
  );
}

export function RecentErrors({
  errors,
  showAuditLink,
  now,
}: {
  readonly errors: DashboardHealthPayload["recent_errors"];
  readonly showAuditLink: boolean;
  readonly now: number;
}) {
  const count = errors.capped ? `${errors.count}+` : String(errors.count);
  const hasErrors = errors.count > 0;
  return (
    <section className={hasErrors ? "dashboard-section recent-errors has-errors" : "dashboard-section recent-errors"} aria-labelledby="dashboard-errors">
      <div className="dashboard-section-head">
        {hasErrors ? (
          <svg className="recent-errors-icon" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
            <path d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z" />
            <path d="M12 9v4M12 17v.01" />
          </svg>
        ) : null}
        <h2 id="dashboard-errors">Recent errors</h2>
        {hasErrors ? (
          <span className="recent-errors-count">
            {count} in the last {errors.window_hours} hours
          </span>
        ) : (
          <span className="dashboard-section-sub">Last {errors.window_hours} hours</span>
        )}
        {showAuditLink ? (
          <Link href="/audit" prefetch={false} className="dashboard-section-link">
            Open the audit trail →
          </Link>
        ) : null}
      </div>
      {hasErrors ? (
        <div className="table-frame recent-errors-frame">
          <table className="data-table recent-errors-table">
            <thead>
              <tr>
                <th scope="col">When</th>
                <th scope="col">What happened</th>
                <th scope="col">Where</th>
                <th scope="col">Source</th>
              </tr>
            </thead>
            <tbody>
              {errors.items.map((err) => (
                <tr key={err.id}>
                  <td className="recent-errors-when">
                    <AlertIcon className="recent-errors-row-icon" />
                    <time dateTime={err.timestamp}>{formatAgo(now - Date.parse(err.timestamp))} ago</time>
                  </td>
                  <td>{errorText(err.action)}</td>
                  <td className="recent-errors-where">{errorWhere(err)}</td>
                  <td>
                    <span className="recent-errors-source">{errorSource(err.action)}</span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="card recent-errors-none">No errors in the last {errors.window_hours} hours.</div>
      )}
    </section>
  );
}
