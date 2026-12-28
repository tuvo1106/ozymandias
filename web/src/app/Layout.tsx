import { useQuery } from "@tanstack/react-query";
import { NavLink, Outlet } from "react-router";
import { fetchSession } from "../lib/authApi";
import { KEYS_ITEM, NAV_ITEMS } from "../lib/nav";
import { MonitorsBadge, StallBanner } from "./MonitorStatus";

const HOME = { label: "Home", path: "/", icon: "M3 10l7-6 7 6v8H3z" };

const focus = "focus-visible:outline-2 focus-visible:outline-nav-ink";

const linkClass = ({ isActive }: { isActive: boolean }) =>
  [
    "flex min-h-9 items-center gap-2.5 rounded-md px-3",
    focus,
    isActive ? "bg-nav-on font-medium text-nav-ink" : "text-nav-dim hover:bg-nav-on/50 hover:text-nav-ink",
  ].join(" ");

/** The app shell: a sidebar with every section, and the routed page to its right. */
export function Layout() {
  const session = useQuery({ queryKey: ["session"], queryFn: fetchSession, staleTime: Infinity, retry: false });
  const items = [HOME, ...NAV_ITEMS, ...(session.data?.enabled ? [KEYS_ITEM] : [])];
  return (
    <div className="flex min-h-screen bg-page text-sm text-ink">
      <aside className="w-49 shrink-0 bg-nav p-2.5 max-md:w-14 max-md:p-1.5">
        <div className="sticky top-2.5">
          <NavLink to="/" end className={`mb-3 flex items-center gap-2.5 rounded-md px-3 py-1.5 text-base font-semibold text-nav-ink ${focus}`}>
            <svg viewBox="0 0 32 32" aria-hidden className="h-5 w-5 shrink-0">
              <rect width="32" height="32" rx="7" className="fill-nav-on" />
              <path d="M8 22l5-7 4 4 7-10" fill="none" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round" className="stroke-nav-ink" />
            </svg>
            <span className="max-md:sr-only">ozymandias</span>
          </NavLink>
          <nav aria-label="Main" className="flex flex-col gap-0.5">
            {items.map((item) => (
              <NavLink key={item.path} to={item.path} end={item === HOME} className={linkClass}>
                <svg viewBox="0 0 20 20" aria-hidden className="h-4.5 w-4.5 shrink-0">
                  <path d={item.icon} fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
                </svg>
                <span className="flex-1 max-md:sr-only">{item.label}</span>
                {item.path === "/monitors" ? <MonitorsBadge /> : null}
              </NavLink>
            ))}
          </nav>
        </div>
      </aside>
      <div className="flex min-w-0 flex-1 flex-col">
        <StallBanner />
        <main className="min-w-0 flex-1 px-4 py-3">
          <Outlet />
        </main>
      </div>
    </div>
  );
}
