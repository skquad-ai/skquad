import type { ReactNode } from "react";

// The animated skquad mark alone, for controls that carry their own status.
export function LoadingMark() {
  return <span className="loading-mark" aria-hidden="true" />;
}

// A loading status with the skquad mark: `block` fills a section (route
// loading, session check), the default sits inline (e.g. in a button), and
// `compact` shows only the mark with `label` as its accessible name.
// Both modes render <output>, whose implicit role is "status"; the classes
// set its display. Styles: .loading-* in app/globals.css.
export function Loading({
  block = false,
  compact = false,
  label = "Loading…",
  hint,
  children,
}: {
  readonly block?: boolean;
  readonly compact?: boolean;
  readonly label?: string;
  readonly hint?: string;
  readonly children?: ReactNode;
}) {
  if (block) {
    return (
      <output className="empty-state loading-block">
        <LoadingMark />
        <span className="empty-title">{children ?? label}</span>
        {hint ? <span>{hint}</span> : null}
      </output>
    );
  }
  return (
    <output className="loading-inline" aria-label={compact ? label : undefined}>
      <LoadingMark />
      {compact ? null : children ?? label}
    </output>
  );
}
