import { useState } from "react";
import { LogOut, Monitor, Moon, RefreshCw, Rss, Sun } from "lucide-react";
import { toast } from "sonner";
import { mutate } from "swr";
import { Button } from "../ui/button.tsx";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu.tsx";
import {
  api,
  boostPolling,
  useChannels,
  useFeeds,
  useStats,
} from "../../lib/client.ts";
import { type ThemePreference, useTheme } from "../../lib/theme.ts";
import type { RefreshResult } from "../../lib/types.ts";

export function AppHeader({ onShowErrors }: { onShowErrors?: () => void }) {
  const { data: feeds } = useFeeds();
  const { data: channels } = useChannels();
  const { data: stats } = useStats();
  const { theme, setTheme } = useTheme();
  const [refreshing, setRefreshing] = useState(false);
  const [signingOut, setSigningOut] = useState(false);
  const pushedToday = stats?.sentToday ?? 0;
  const failing = feeds?.filter((f) => f.status === "error").length ?? 0;
  const ThemeIcon = theme === "dark" ? Moon : theme === "light" ? Sun : Monitor;

  async function refreshAll() {
    setRefreshing(true);
    try {
      const results = await api<RefreshResult[]>("/api/feeds/refresh-all", {
        method: "POST",
      });
      boostPolling();
      toast.success(`已提交 ${results.length} 个订阅源的抓取任务`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "刷新失败");
    } finally {
      setRefreshing(false);
      mutate("/api/feeds");
      mutate("/api/channels");
      mutate("/api/stats");
    }
  }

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

  return (
    <header className="border-b border-border bg-card">
      <div className="mx-auto flex max-w-6xl flex-col gap-4 px-4 py-5 sm:flex-row sm:items-center sm:justify-between md:px-6">
        <div className="flex items-center gap-3">
          <div className="flex size-10 shrink-0 items-center justify-center rounded-lg bg-primary text-primary-foreground">
            <Rss className="size-5" aria-hidden="true" />
          </div>
          <div className="flex flex-col gap-0.5">
            <h1 className="text-lg font-semibold leading-tight">PushRSS</h1>
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs tabular-nums text-muted-foreground">
              <span>
                {feeds?.length ?? "–"} 个订阅源，{channels?.length ?? "–"}{" "}
                个渠道，今日推送 {pushedToday} 次
              </span>
              {failing > 0 && (
                <button
                  type="button"
                  onClick={onShowErrors}
                  className="inline-flex items-center rounded-full bg-destructive/10 px-2 py-0.5 text-xs font-medium text-destructive transition-colors hover:bg-destructive/20 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  {failing} 个异常
                </button>
              )}
            </div>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2 self-start sm:self-auto">
          <Button onClick={refreshAll} disabled={refreshing}>
            <RefreshCw
              className={refreshing ? "animate-spin" : undefined}
              aria-hidden="true"
            />
            {refreshing ? "正在抓取…" : "立即抓取全部"}
          </Button>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="outline"
                size="icon"
                aria-label="切换主题"
                title="切换主题"
              >
                <ThemeIcon aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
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
                  <Monitor className="mr-2 size-4" aria-hidden="true" />
                  跟随系统
                </DropdownMenuRadioItem>
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>
          <Button
            variant="outline"
            size="icon"
            onClick={signOut}
            disabled={signingOut}
            aria-label="退出登录"
            title="退出登录"
          >
            <LogOut aria-hidden="true" />
          </Button>
        </div>
      </div>
    </header>
  );
}
