"use client";

import Image from "next/image";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { useLayoutEffect, useRef, useState, useSyncExternalStore, type ComponentType, type ReactNode } from "react";
import { isPlatformAdmin } from "../lib/aimodels";
import { initialExpanded, persistExpanded } from "../lib/collapsible";
import { useAuth } from "../lib/auth";
import { useAttention } from "../lib/useAttention";
import { useApi } from "../lib/useApi";
import type { Agent, Squad, Task } from "../lib/api";
import { ThemeToggle } from "./ThemeToggle";
import { NotificationBell } from "./NotificationBell";
import { UserMenu } from "./UserMenu";
import {
  IconAgents, IconAudit, IconCloud, IconContext, IconCosts, IconDashboard, IconFolder,
  IconHome, IconInbox, IconKey, IconMenu, IconMore, IconSettings, IconSidebar, IconSliders, IconSquads, IconUser,
} from "./icons";
import { agentIdFromPath, breadcrumbsForPath, taskIdFromPath } from "../lib/breadcrumbs";
import { formatTaskRef } from "../lib/taskRef";
import { buildInfo, versionLabel } from "../lib/buildInfo";
import { SquadTabs } from "./SquadTabs";
import { navItemActive, navItemClassName, squadIdFromPath } from "../lib/menu";
import { orText } from "../lib/format";

type NavItem = { href: string; label: string; Icon: ComponentType<{ size?: number }> };

const dashboard = { href: "/dashboard", label: "Dashboard", Icon: IconDashboard };
const work = [
  { href: "/inbox", label: "Inbox", Icon: IconInbox },
  { href: "/squads", label: "Squads", Icon: IconSquads },
  { href: "/agents", label: "Agents", Icon: IconAgents },
];
const governance = [
  { href: "/resources", label: "Resources", Icon: IconFolder },
  { href: "/ai-models", label: "AI models", Icon: IconCloud },
  { href: "/permissions", label: "Permissions", Icon: IconKey },
  { href: "/costs", label: "Cost management", Icon: IconCosts },
];
const admin = [
  { href: "/users", label: "Users", Icon: IconUser },
  { href: "/templates", label: "Templates", Icon: IconContext },
  { href: "/audit", label: "Audit trail", Icon: IconAudit },
  { href: "/platform-settings", label: "Platform settings", Icon: IconSettings },
];
const preferences = { href: "/preferences", label: "Preferences", Icon: IconSliders };
const phoneItems = [{ ...dashboard, label: "Home", Icon: IconHome }, ...work];

// Keep just one set of links and one theme radio group in the DOM.
const phoneQuery = "(width < 768px)";
const drawerQuery = "(max-width: 900px)";
function subscribeLayout(onChange: () => void) {
  const queries = [phoneQuery, drawerQuery].map((q) => window.matchMedia?.(q));
  queries.forEach((q) => q?.addEventListener("change", onChange));
  return () => queries.forEach((q) => q?.removeEventListener("change", onChange));
}

function navigationLayout() {
  if (window.matchMedia?.(phoneQuery).matches) return "phone";
  return window.matchMedia?.(drawerQuery).matches ? "tablet" : "desktop";
}

function sidebarStorage() {
  try {
    return typeof window === "undefined" ? null : window.localStorage;
  } catch {
    // Browsers can block access to storage. The toggle still works on this page.
    return null;
  }
}

function TopBar({ crumbs, layout, menuOpen, onOpen, expanded, onToggle }: {
  readonly crumbs: ReturnType<typeof breadcrumbsForPath>;
  readonly layout: ReturnType<typeof navigationLayout>;
  readonly menuOpen: boolean;
  readonly onOpen: () => void;
  readonly expanded: boolean;
  readonly onToggle: () => void;
}) {
  const toggleLabel = expanded ? "Collapse sidebar" : "Expand sidebar";
  return (
    <header className="topbar">
      {layout === "desktop" && (
        <button
          type="button"
          className="icon-btn sidebar-toggle"
          aria-label={toggleLabel}
          title={toggleLabel}
          aria-controls="desktop-sidebar"
          aria-expanded={expanded}
          onClick={onToggle}
        >
          <IconSidebar size={19} expanded={expanded} />
        </button>
      )}
      {layout === "tablet" && (
        <button type="button" className="icon-btn menu-toggle" onClick={onOpen}
          aria-expanded={menuOpen} aria-haspopup="dialog" aria-label="Open menu">
          <IconMenu size={20} />
        </button>
      )}
      <nav className="topbar-crumbs" aria-label="Breadcrumb">
        {crumbs.map((crumb, index) => (
          <span key={`${crumb.href ?? crumb.label}-${index}`} className="crumb">
            {index > 0 ? <span className="crumb-sep" aria-hidden="true">/</span> : null}
            {crumb.href ? (
              <Link href={crumb.href} className="crumb-link">
                {crumb.label}
              </Link>
            ) : (
              <span className="crumb-current" aria-current="page">
                {crumb.label}
              </span>
            )}
          </span>
        ))}
      </nav>
      <div className="topbar-actions">
        <NotificationBell />
        {layout !== "phone" && <ThemeToggle />}
      </div>
    </header>
  );
}

function NavLink({ pathname, item, badge = 0, phone = false }: {
  readonly pathname: string;
  readonly item: NavItem;
  readonly badge?: number;
  readonly phone?: boolean;
}) {
  const active = navItemActive(pathname, item.href);
  return (
    <Link
      href={item.href}
      className={navItemClassName(active, phone)}
      aria-current={active ? "page" : undefined}
      aria-label={badge > 0 ? `${item.label}, ${badge} unread` : undefined}
    >
      <span className="nav-item-main">
        <item.Icon size={phone ? 21 : 16} />
        <span className="nav-item-label">{item.label}</span>
      </span>
      {badge > 0 && <span className="nav-badge">{phone && badge > 99 ? "99+" : badge}</span>}
    </Link>
  );
}

function PhoneNav({ pathname, inboxBadge, menuOpen, onOpen }: {
  readonly pathname: string;
  readonly inboxBadge: number;
  readonly menuOpen: boolean;
  readonly onOpen: () => void;
}) {
  const primaryActive = phoneItems.some((item) => navItemActive(pathname, item.href));
  return (
    <nav className="phone-nav" aria-label="Primary navigation">
      {phoneItems.map((item) => (
        <NavLink key={item.href} item={item} pathname={pathname} phone badge={item.href === "/inbox" ? inboxBadge : 0} />
      ))}
      <button type="button" aria-expanded={menuOpen} aria-haspopup="dialog" onClick={onOpen}
        aria-current={primaryActive ? undefined : "location"}>
        <IconMore size={21} />
        More
      </button>
    </nav>
  );
}

function MenuDrawer({ children, onClose }: { readonly children: ReactNode; readonly onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    dialog.showModal();
    // Close before DOM removal so the browser restores focus to the trigger.
    return () => dialog.close();
  }, []);
  return (
    // The click handler closes the drawer on a backdrop click (the backdrop
    // belongs to the <dialog>, so no wrapper can take it) and after a link is
    // followed. Keyboard users have both: Escape fires onCancel, and Enter on
    // a link fires the same click event.
    <dialog // NOSONAR: modal dialog; Escape (onCancel) is the keyboard close, see above
      ref={ref}
      aria-label="Navigation menu"
      className="shell-menu-drawer"
      onCancel={onClose}
      onClick={(event) => {
        if (event.target === event.currentTarget || (event.target as Element).closest("a")) onClose();
      }}
    >
      {children}
    </dialog>
  );
}

function PrimaryRail({
  pathname,
  user,
  logout,
  inboxBadge,
  phone,
  onClose,
}: {
  readonly pathname: string;
  readonly user: ReturnType<typeof useAuth>["user"];
  readonly logout: ReturnType<typeof useAuth>["logout"];
  readonly inboxBadge: number;
  readonly phone: boolean;
  readonly onClose?: () => void;
}) {
  function link(item: NavItem) {
    return <NavLink key={item.href} pathname={pathname} item={item} badge={item.href === "/inbox" ? inboxBadge : 0} />;
  }
  return (
    <nav id={onClose ? undefined : "desktop-sidebar"} className="rail" aria-label={phone ? "More navigation" : "Primary navigation"}>
      <div className="rail-brand-block">
        <Link href="/dashboard" className="rail-brand" aria-label="Skquad dashboard">
          <Image src="/skquad-logo-64.png" width={42} height={42} alt="" className="rail-brand-logo" priority />
          <span className="rail-wordmark">skquad</span>
        </Link>
        {/* S-141: the UI's own release version, baked in at build time.
            S-416: on the wordmark's line, at its right end (Sidebar board). */}
        <span
          className="rail-brand-version"
          title={`Skquad UI ${buildInfo.version} \u00b7 commit ${buildInfo.shortCommit}`}
        >
          {versionLabel}
        </span>
        {onClose && <button type="button" className="icon-btn menu-toggle" aria-label="Close menu" onClick={onClose}>×</button>}
      </div>
      {!phone && (
        <>
          {link(dashboard)}
          <div className="rail-label">Work</div>
          {work.map(link)}
        </>
      )}
      <div className="rail-label">Governance</div>
      {governance.map(link)}
      {isPlatformAdmin(user?.role) && (
        <>
          <div className="rail-label">Admin</div>
          {admin.map(link)}
        </>
      )}
      <div className="rail-footer">
        {link(preferences)}
        {phone && <div className="rail-theme">Theme <ThemeToggle /></div>}
        <UserMenu user={user} onSignOut={logout} />
      </div>
    </nav>
  );
}

// S-167: single-rail shell. The contextual secondary column is gone —
// squad section navigation is a horizontal SquadTabs bar rendered at
// the top of the content area (every squad route except the agent
// detail screen, which owns its own tabs).
function findNameById(
  list: { id: string; name?: string }[] | null | undefined,
  id: string | null | undefined,
): string | undefined {
  if (!id) {
    return undefined;
  }
  return (list ?? []).find((x) => x.id === id)?.name;
}

export function AppShell({ children }: { readonly children: ReactNode }) {
  const pathname = usePathname();
  const { user, logout } = useAuth();
  // S-201: the Inbox badge is the unread inbox count, not the whole
  // attention queue.
  const { inboxUnread } = useAttention();
  const inboxBadge = inboxUnread;
  const [menuOpen, setMenuOpen] = useState(false);
  const [expanded, setExpanded] = useState(() => initialExpanded("sidebar", sidebarStorage(), true));
  const layout = useSyncExternalStore(subscribeLayout, navigationLayout, () => "desktop" as const);
  const location = `${layout}:${pathname}`;
  const [lastLocation, setLastLocation] = useState(location);

  const squadContextId = squadIdFromPath(pathname);
  // Squad names for the breadcrumbs. S-166: platform admins see all squads.
  const isAdmin = isPlatformAdmin(user?.role);
  // The shell stays mounted across navigation (app/layout.tsx), so these
  // reads re-run on each route change (a squad renamed elsewhere shows its
  // new name), and an agent or task crumb never shows the previous one's
  // name while the next one loads.
  const squads = useApi<Squad[]>(isAdmin ? "/squads?all=true" : "/squads", 0, { revalidateKey: pathname });
  // Agent-name hint for breadcrumbs on agent pages.
  const agentId = agentIdFromPath(pathname);
  const squadAgents = useApi<Agent[]>(
    squadContextId && agentId ? `/squads/${squadContextId}/agents` : "",
    0,
    { resetOnPathChange: true, revalidateKey: pathname },
  );
  // S-127 breadcrumb hints: resolve dynamic [id]/[agentId] segments to
  // human names from data AppShell already loads; task pages fall back to
  // a generic "Task" label (task data lives deeper in the page).
  const squad = squads.data?.find((item) => item.id === squadContextId);
  const agentHint = findNameById(squadAgents.data, agentId);
  // S-184: on task detail routes, load the task so the crumb can show the
  // short "T-<n>" ref instead of the old 404-ing "Tasks" segment.
  const crumbTaskId = taskIdFromPath(pathname);
  const crumbTask = useApi<Task>(crumbTaskId ? `/tasks/${crumbTaskId}` : "", 0, { resetOnPathChange: true });
  const taskHint = formatTaskRef(crumbTask.data);
  const breadcrumbs = breadcrumbsForPath(pathname, {
    squadName: squad?.name,
    agentName: agentHint,
    taskName: taskHint || undefined,
  });

  // Dismiss the drawer on browser navigation or a change of layout.
  if (lastLocation !== location) {
    setLastLocation(location);
    if (menuOpen) setMenuOpen(false);
  }

  const openMenu = () => setMenuOpen(true);
  const closeMenu = () => setMenuOpen(false);
  function toggleSidebar() {
    setExpanded(!expanded);
    persistExpanded(sidebarStorage(), "sidebar", !expanded);
  }
  const navigation = { pathname, user, logout, inboxBadge, phone: layout === "phone" };
  return (
    <div className={layout === "desktop" && !expanded ? "shell rail-collapsed" : "shell"}>
      {layout === "desktop" && <PrimaryRail {...navigation} />}
      {layout === "phone" && (
        <PhoneNav pathname={pathname} inboxBadge={inboxBadge} menuOpen={menuOpen} onOpen={openMenu} />
      )}
      {menuOpen && (
        <MenuDrawer onClose={closeMenu}>
          <PrimaryRail {...navigation} onClose={closeMenu} />
        </MenuDrawer>
      )}
      <div className="content-col">
        <TopBar crumbs={breadcrumbs} layout={layout} menuOpen={menuOpen} onOpen={openMenu}
          expanded={expanded} onToggle={toggleSidebar} />
        <main className="content">
          {/* S-167: squad section tabs replace the secondary rail. Hidden
              on the agent detail screen, which owns its own tabs (S-169).
              S-416: inside the content column, under the squad header. */}
          {squadContextId && !agentId ? (
            <SquadTabs
              squadId={squadContextId}
              name={squad?.name}
              subtitle={orText(squad?.mission, undefined)}
              isOwner={Boolean(user && squad?.owner_id === user.id)}
            />
          ) : null}
          {children}
        </main>
      </div>
    </div>
  );
}
