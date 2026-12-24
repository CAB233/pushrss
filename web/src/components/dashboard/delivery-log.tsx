import { useMemo, useState } from "react";
import { ArrowRight, Check, Loader2, RotateCw, Trash2, X } from "lucide-react";
import { toast } from "sonner";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "../ui/alert-dialog.tsx";
import { Button } from "../ui/button.tsx";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select.tsx";
import { Skeleton } from "../ui/skeleton.tsx";
import {
  api,
  boostPolling,
  CHANNEL_META,
  formatDateTime,
  relativeTime,
  useChannels,
  useLogs,
} from "../../lib/client.ts";
import { safeLink } from "../../api.ts";
import { cn } from "../../lib/utils.ts";
import { EmptyState } from "./empty-state.tsx";

type LogStatusFilter = "all" | "failed";

export function DeliveryLogPanel() {
  const { data: logs, isLoading, error, mutate } = useLogs();
  const { data: channels = [] } = useChannels();
  const [statusFilter, setStatusFilter] = useState<LogStatusFilter>("all");
  const [channelFilter, setChannelFilter] = useState<string>("all");
  const [confirmClear, setConfirmClear] = useState(false);
  const [clearing, setClearing] = useState(false);
  const [retryingIds, setRetryingIds] = useState<Record<string, boolean>>({});

  const activeChannel =
    channelFilter === "all" || channels.some((c) => c.id === channelFilter)
      ? channelFilter
      : "all";

  const failedCount = useMemo(
    () => (logs ?? []).filter((log) => !log.ok).length,
    [logs],
  );

  const visible = useMemo(() => {
    return (logs ?? []).filter(
      (log) =>
        (statusFilter === "all" || !log.ok) &&
        (activeChannel === "all" || log.channelId === activeChannel),
    );
  }, [logs, statusFilter, activeChannel]);

  async function clear() {
    setClearing(true);
    try {
      await api("/api/logs", { method: "DELETE" });
      setConfirmClear(false);
      await mutate();
      toast.success("推送记录已清空");
    } catch (cause) {
      toast.error(cause instanceof Error ? cause.message : "清空失败");
    } finally {
      setClearing(false);
    }
  }

  async function retry(id: string) {
    setRetryingIds((prev) => ({ ...prev, [id]: true }));
    try {
      await api(`/api/logs/${id}/retry`, { method: "POST" });
      toast.success("已提交重试任务");
      boostPolling();
      await mutate();
    } catch (cause) {
      toast.error(cause instanceof Error ? cause.message : "重试失败");
    } finally {
      setRetryingIds((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
    }
  }

  const isFiltered = statusFilter !== "all" || activeChannel !== "all";

  return (
    <section aria-labelledby="logs-heading" className="flex flex-col gap-4">
      <h2 id="logs-heading" className="sr-only">
        推送记录
      </h2>

      <search
        aria-label="筛选推送记录"
        className="flex flex-wrap items-center gap-2"
      >
        <div
          role="group"
          aria-label="按推送结果筛选"
          className="inline-flex shrink-0 items-center rounded-lg border border-border/80 bg-muted/60 p-0.5"
        >
          <button
            type="button"
            aria-pressed={statusFilter === "all"}
            onClick={() => setStatusFilter("all")}
            className={cn(
              "inline-flex h-7 cursor-pointer items-center rounded-md px-2.5 text-xs transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring",
              statusFilter === "all"
                ? "bg-primary font-medium text-primary-foreground shadow-xs"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            全部
          </button>
          <button
            type="button"
            aria-pressed={statusFilter === "failed"}
            onClick={() => setStatusFilter("failed")}
            className={cn(
              "inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-md px-2.5 text-xs transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring",
              statusFilter === "failed"
                ? "bg-destructive font-medium text-white shadow-xs"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            <span>仅看失败</span>
            {failedCount > 0 && (
              <span
                className={cn(
                  "rounded-full px-1.5 py-0.5 text-[0.6875rem] leading-none font-medium tabular-nums",
                  statusFilter === "failed"
                    ? "bg-white/20 text-white"
                    : "bg-destructive/12 text-destructive",
                )}
              >
                {failedCount}
              </span>
            )}
          </button>
        </div>

        <Select value={activeChannel} onValueChange={setChannelFilter}>
          <SelectTrigger
            aria-label="按推送渠道筛选"
            className={cn(
              "h-8 min-w-[6.75rem] flex-1 text-xs sm:w-44 sm:flex-none [&>span]:truncate",
              activeChannel !== "all"
                ? "border-primary/40 bg-primary/10 font-medium text-primary dark:bg-primary/15"
                : "bg-card",
            )}
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              <SelectItem value="all">全部渠道</SelectItem>
              {channels.map((c) => (
                <SelectItem key={c.id} value={c.id}>
                  {c.name}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>

        <div className="ml-auto flex shrink-0 items-center gap-2">
          <span className="hidden text-xs text-muted-foreground md:inline">
            最近 100 条 · 15 秒自动刷新
          </span>
          {!!logs?.length && (
            <Button
              variant="ghost"
              size="sm"
              disabled={clearing}
              onClick={() => setConfirmClear(true)}
              className="h-8 px-2 text-xs text-muted-foreground hover:text-destructive sm:px-2.5"
            >
              {clearing
                ? (
                  <Loader2
                    className="size-3.5 animate-spin"
                    aria-hidden="true"
                  />
                )
                : <Trash2 className="size-3.5" aria-hidden="true" />}
              清空
            </Button>
          )}
        </div>
      </search>

      <div className="overflow-hidden rounded-xl border border-border/80 bg-card shadow-xs">
        {error
          ? (
            <p
              role="alert"
              className="px-4 py-10 text-center text-sm text-destructive"
            >
              {error.message}
            </p>
          )
          : isLoading
          ? (
            <div
              role="status"
              aria-label="加载推送记录"
              className="divide-y divide-border/70"
            >
              {Array.from({ length: 5 }).map((_, index) => (
                <div key={index} className="flex items-start gap-3 px-4 py-3.5">
                  <Skeleton className="mt-0.5 size-6 shrink-0 rounded-full" />
                  <div className="flex min-w-0 flex-1 flex-col gap-2">
                    <div className="flex items-center justify-between gap-3">
                      <Skeleton className="h-4 w-56 max-w-full" />
                      <Skeleton className="h-3 w-12 shrink-0" />
                    </div>
                    <Skeleton className="h-3 w-40 max-w-full" />
                  </div>
                </div>
              ))}
            </div>
          )
          : !logs?.length
          ? (
            <EmptyState
              title="暂无推送记录"
              description="订阅源推送新内容或发送测试消息后，记录会显示在这里。"
            />
          )
          : visible.length === 0
          ? (
            <EmptyState
              title="没有匹配的推送记录"
              description="调整状态或渠道筛选条件试试。"
              action={isFiltered
                ? (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      setStatusFilter("all");
                      setChannelFilter("all");
                    }}
                  >
                    重置筛选
                  </Button>
                )
                : undefined}
            />
          )
          : (
            <ol className="divide-y divide-border/70">
              {visible.map((log) => {
                const Icon = CHANNEL_META[log.channelType].icon;
                const link = safeLink(log.itemLink);
                const retrying = Boolean(retryingIds[log.id]);
                return (
                  <li
                    key={log.id}
                    className="flex items-start gap-3 px-4 py-3.5 transition-colors hover:bg-accent/30"
                  >
                    <span
                      className={cn(
                        "mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full",
                        log.ok
                          ? "bg-emerald-500/12 text-emerald-600 dark:bg-emerald-500/15 dark:text-emerald-400"
                          : "bg-destructive/12 text-destructive dark:bg-destructive/15",
                      )}
                    >
                      {log.ok
                        ? (
                          <Check
                            className="size-3.5"
                            strokeWidth={2.25}
                            aria-hidden="true"
                          />
                        )
                        : (
                          <X
                            className="size-3.5"
                            strokeWidth={2.25}
                            aria-hidden="true"
                          />
                        )}
                      <span className="sr-only">
                        {log.ok ? "成功" : "失败"}
                      </span>
                    </span>

                    <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                      <div className="flex items-start justify-between gap-3">
                        {link
                          ? (
                            <a
                              href={link}
                              target="_blank"
                              rel="noopener noreferrer"
                              className="line-clamp-2 min-w-0 text-sm font-medium leading-snug text-foreground hover:text-primary hover:underline sm:line-clamp-1"
                              title={log.itemTitle}
                            >
                              {log.itemTitle}
                            </a>
                          )
                          : (
                            <p
                              className="line-clamp-2 min-w-0 text-sm font-medium leading-snug text-foreground sm:line-clamp-1"
                              title={log.itemTitle}
                            >
                              {log.itemTitle}
                            </p>
                          )}
                        <time
                          dateTime={log.at}
                          title={formatDateTime(log.at)}
                          className="shrink-0 pt-0.5 text-xs tabular-nums text-muted-foreground"
                        >
                          {relativeTime(log.at)}
                        </time>
                      </div>

                      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5">
                        <p className="flex min-w-0 flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                          <span
                            className="max-w-44 truncate sm:max-w-56"
                            title={log.feedTitle}
                          >
                            {log.feedTitle}
                          </span>
                          <ArrowRight
                            className="size-3 shrink-0 opacity-60"
                            aria-hidden="true"
                          />
                          <span className="inline-flex min-w-0 items-center gap-1 text-foreground/80">
                            <Icon
                              className="size-3 shrink-0 text-muted-foreground"
                              aria-hidden="true"
                            />
                            <span
                              className="max-w-40 truncate sm:max-w-48"
                              title={log.channelName}
                            >
                              {log.channelName}
                            </span>
                          </span>
                        </p>

                        {!log.ok && log.retryable && (
                          <Button
                            variant="outline"
                            size="xs"
                            disabled={retrying}
                            onClick={() => retry(log.id)}
                            aria-label={`重试推送 ${log.itemTitle}`}
                            className="shrink-0"
                          >
                            {retrying
                              ? (
                                <Loader2
                                  className="animate-spin"
                                  aria-hidden="true"
                                />
                              )
                              : <RotateCw aria-hidden="true" />}
                            重试
                          </Button>
                        )}
                      </div>

                      {log.error && (
                        <p className="mt-0.5 rounded-md bg-destructive/[0.06] px-2.5 py-1.5 font-mono text-xs leading-relaxed break-words [overflow-wrap:anywhere] text-destructive dark:bg-destructive/12">
                          {log.error}
                        </p>
                      )}
                    </div>
                  </li>
                );
              })}
            </ol>
          )}
      </div>

      <AlertDialog open={confirmClear} onOpenChange={setConfirmClear}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>清空推送记录</AlertDialogTitle>
            <AlertDialogDescription>
              确定清空全部推送记录吗？此操作只隐藏历史展示，不影响文章去重和统计。
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={clearing}>取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={clearing}
              onClick={(e) => {
                e.preventDefault();
                clear();
              }}
            >
              清空
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  );
}
