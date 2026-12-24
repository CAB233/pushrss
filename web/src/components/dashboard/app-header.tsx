import { useRef, useState } from "react";
import {
  Bell,
  History,
  LogOut,
  Monitor,
  Moon,
  Rss,
  Settings,
  Sun,
} from "lucide-react";
import { toast } from "sonner";
import { mutate } from "swr";
import { Button } from "../ui/button.tsx";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu.tsx";
import { api } from "../../lib/client.ts";
import { type ThemePreference, useTheme } from "../../lib/theme.ts";
import { cn } from "../../lib/utils.ts";

export type DashboardTab = "feeds" | "channels" | "logs";

export const DASHBOARD_TABS: readonly {
  id: DashboardTab;
  label: string;
  mobileLabel: string;
  icon: typeof Rss;
}[] = [
  { id: "feeds", label: "订阅源", mobileLabel: "订阅源", icon: Rss },
  { id: "channels", label: "推送渠道", mobileLabel: "渠道", icon: Bell },
  { id: "logs", label: "推送记录", mobileLabel: "记录", icon: History },
];

interface AppHeaderProps {
  tab: DashboardTab;
  onTabChange: (tab: DashboardTab) => void;
  feedCount?: number;
  channelCount?: number;
  errorFeedCount: number;
  failedLogCount: number;
  onShowErrors: () => void;
}

function handleTabListKeyDown(
  event: React.KeyboardEvent<HTMLDivElement>,
  tab: DashboardTab,
  onTabChange: (next: DashboardTab) => void,
  tabRefs: React.RefObject<Record<DashboardTab, HTMLButtonElement | null>>,
) {
  let nextIndex: number | null = null;
  const current = DASHBOARD_TABS.findIndex((item) => item.id === tab);
  if (event.key === "ArrowRight") {
    nextIndex = (current + 1) % DASHBOARD_TABS.length;
  } else if (event.key === "ArrowLeft") {
    nextIndex = (current - 1 + DASHBOARD_TABS.length) % DASHBOARD_TABS.length;
  } else if (event.key === "Home") {
    nextIndex = 0;
  } else if (event.key === "End") {
    nextIndex = DASHBOARD_TABS.length - 1;
  }
  if (nextIndex === null) return;
  event.preventDefault();
  const next = DASHBOARD_TABS[nextIndex];
  onTabChange(next.id);
  tabRefs.current[next.id]?.focus();
}

export function AppHeader({
  tab,
  onTabChange,
  feedCount,
  channelCount,
  errorFeedCount,
  failedLogCount,
  onShowErrors,
}: AppHeaderProps) {
  const { theme, resolvedTheme, systemTheme, setTheme } = useTheme();
  const [signingOut, setSigningOut] = useState(false);
  const tabRefs = useRef<Record<DashboardTab, HTMLButtonElement | null>>({
    feeds: null,
    channels: null,
    logs: null,
  });
  const effectiveSystemTheme = theme === "system" ? resolvedTheme : systemTheme;
  const systemThemeLabel = effectiveSystemTheme === "dark" ? "深色" : "浅色";

  async function signOut() {
    setSigningOut(true);
    try {
      await api("/api/session", { method: "DELETE" });
      await mutate(() => true, undefined, { revalidate: false });
      globalThis.dispatchEvent(new Event("session-signed-out"));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "退出登录失败");
      setSigningOut(false);
    }
  }

  const currentTab =
    DASHBOARD_TABS.find((item) => item.id === tab) ?? DASHBOARD_TABS[0];

  return (
    <header className="sticky top-0 z-30 h-14 border-b border-border/80 bg-card/85 backdrop-blur-md supports-[backdrop-filter]:bg-card/80">
      <div className="mx-auto flex h-full max-w-5xl items-center justify-between gap-3 px-4 md:px-6">
        <h1 className="truncate text-base font-semibold tracking-tight text-foreground md:sr-only">
          {currentTab.label}
        </h1>

        <nav aria-label="主导航" className="hidden items-center md:flex">
          <div
            role="tablist"
            aria-label="功能分区"
            onKeyDown={(e) => handleTabListKeyDown(e, tab, onTabChange, tabRefs)}
            className="inline-flex items-center gap-1"
          >
            {DASHBOARD_TABS.map((item) => {
              const Icon = item.icon;
              const active = tab === item.id;
              const count = item.id === "feeds"
                ? feedCount
                : item.id === "channels"
                ? channelCount
                : undefined;
              const hasErrorDot = item.id === "feeds" && errorFeedCount > 0;
              const hasFailed = item.id === "logs" && failedLogCount > 0;

              return (
                <button
                  key={item.id}
                  ref={(el) => {
                    tabRefs.current[item.id] = el;
                  }}
                  id={`tab-desktop-${item.id}`}
                  type="button"
                  role="tab"
                  tabIndex={active ? 0 : -1}
                  aria-selected={active}
                  aria-controls={`tabpanel-${item.id}`}
                  onClick={() => onTabChange(item.id)}
                  className={cn(
                    "inline-flex h-9 items-center gap-2 rounded-lg px-3.5 text-sm transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                    active
                      ? "bg-primary/10 font-medium text-primary dark:bg-primary/15"
                      : "text-muted-foreground hover:bg-muted/70 hover:text-foreground",
                  )}
                >
                  <Icon className="size-4 shrink-0" aria-hidden="true" />
                  <span>{item.label}</span>
                  {count !== undefined && (
                    <span
                      className={cn(
                        "text-xs tabular-nums",
                        active ? "text-primary/85" : "text-muted-foreground",
                      )}
                    >
                      {count}
                    </span>
                  )}
                  {hasErrorDot && (
                    <>
                      <span
                        aria-hidden="true"
                        title={`${errorFeedCount} 个异常订阅源`}
                        className="size-2 shrink-0 rounded-full bg-destructive"
                      />
                      <span className="sr-only">
                        ，{errorFeedCount} 个异常订阅源
                      </span>
                    </>
                  )}
                  {hasFailed && (
                    <span
                      title={`${failedLogCount} 条失败记录`}
                      className="inline-flex items-center gap-1 text-xs font-medium tabular-nums text-destructive"
                    >
                      <span
                        aria-hidden="true"
                        className="size-2 shrink-0 rounded-full bg-destructive"
                      />
                      <span aria-hidden="true">{failedLogCount}</span>
                      <span className="sr-only">
                        ，{failedLogCount} 条失败记录
                      </span>
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        </nav>

        <div className="flex items-center justify-end gap-1.5">
          {errorFeedCount > 0 && (
            <Button
              variant="ghost"
              size="sm"
              onClick={onShowErrors}
              aria-label={`查看 ${errorFeedCount} 个异常订阅源`}
              className="h-8 gap-1.5 rounded-full bg-destructive/10 px-2.5 text-xs font-medium tabular-nums text-destructive hover:bg-destructive/15 hover:text-destructive md:hidden"
            >
              <span
                className="size-1.5 shrink-0 rounded-full bg-destructive"
                aria-hidden="true"
              />
              {errorFeedCount} 异常
            </Button>
          )}
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label="设置"
                title="外观与账户"
                className="rounded-lg text-muted-foreground hover:text-foreground"
              >
                <Settings className="size-4" aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-52">
              <DropdownMenuLabel className="text-xs font-medium text-muted-foreground">
                外观主题
              </DropdownMenuLabel>
              <DropdownMenuRadioGroup
                value={theme}
                onValueChange={(value) => setTheme(value as ThemePreference)}
              >
                <DropdownMenuRadioItem value="light">
                  <Sun className="mr-2 size-4" aria-hidden="true" />
                  浅色
                </DropdownMenuRadioItem>
                <DropdownMenuRadioItem value="dark">
                  <Moon className="mr-2 size-4" aria-hidden="true" />
                  深色
                </DropdownMenuRadioItem>
                <DropdownMenuRadioItem value="system">
                  <Monitor className="mr-2 size-4 shrink-0" aria-hidden="true" />
                  <span className="truncate">
                    跟随系统（当前{systemThemeLabel}）
                  </span>
                </DropdownMenuRadioItem>
              </DropdownMenuRadioGroup>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                onSelect={() => void signOut()}
                disabled={signingOut}
                className="text-destructive focus:bg-destructive/10 focus:text-destructive"
              >
                <LogOut aria-hidden="true" />
                {signingOut ? "正在退出…" : "退出登录"}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>
    </header>
  );
}

interface MobileBottomNavProps {
  tab: DashboardTab;
  onTabChange: (tab: DashboardTab) => void;
  errorFeedCount: number;
  failedLogCount: number;
}

export function MobileBottomNav({
  tab,
  onTabChange,
  errorFeedCount,
  failedLogCount,
}: MobileBottomNavProps) {
  const tabRefs = useRef<Record<DashboardTab, HTMLButtonElement | null>>({
    feeds: null,
    channels: null,
    logs: null,
  });

  return (
    <nav
      aria-label="底部导航"
      className="fixed inset-x-0 bottom-0 z-30 border-t border-border/80 bg-card/95 pb-[env(safe-area-inset-bottom)] backdrop-blur-md md:hidden"
    >
      <div
        role="tablist"
        aria-label="功能分区"
        onKeyDown={(e) => handleTabListKeyDown(e, tab, onTabChange, tabRefs)}
        className="mx-auto grid h-14 max-w-md grid-cols-3"
      >
        {DASHBOARD_TABS.map((item) => {
          const Icon = item.icon;
          const active = tab === item.id;
          const showDot =
            (item.id === "feeds" && errorFeedCount > 0) ||
            (item.id === "logs" && failedLogCount > 0);

          return (
            <button
              key={item.id}
              ref={(el) => {
                tabRefs.current[item.id] = el;
              }}
              id={`tab-mobile-${item.id}`}
              type="button"
              role="tab"
              tabIndex={active ? 0 : -1}
              aria-selected={active}
              aria-controls={`tabpanel-${item.id}`}
              aria-label={item.label}
              onClick={() => onTabChange(item.id)}
              className={cn(
                "flex flex-col items-center justify-center gap-0.5 text-[0.6875rem] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
                active ? "text-primary" : "text-muted-foreground",
              )}
            >
              <span
                className={cn(
                  "relative flex h-7 w-12 items-center justify-center rounded-full transition-colors",
                  active && "bg-primary/12 dark:bg-primary/18",
                )}
              >
                <Icon className="size-[18px]" aria-hidden="true" />
                {showDot && (
                  <span
                    aria-hidden="true"
                    className="absolute top-1 right-2.5 size-2 rounded-full bg-destructive ring-2 ring-card"
                  />
                )}
              </span>
              <span className="leading-none">{item.mobileLabel}</span>
            </button>
          );
        })}
      </div>
    </nav>
  );
}
