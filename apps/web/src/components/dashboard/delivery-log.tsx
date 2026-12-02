import { useMemo, useState } from "react";
import { ArrowRight, Check, Loader2, RotateCw, X } from "lucide-react";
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
import { Badge } from "../ui/badge.tsx";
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
  relativeTime,
  useChannels,
  useLogs,
} from "../../lib/client.ts";
import { safeLink } from "../../api.ts";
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

  return (
    <section aria-labelledby="logs-heading" className="flex flex-col gap-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <h2 id="logs-heading" className="text-sm text-muted-foreground">
          最近 100 条推送记录，每 15 秒自动刷新。
        </h2>
        <div className="flex flex-wrap items-center gap-2">
          <Select
            value={statusFilter}
            onValueChange={(value) =>
              setStatusFilter(value as LogStatusFilter)}
          >
            <SelectTrigger
              aria-label="按推送结果筛选"
              className="h-8 w-28 bg-card text-xs"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value="all">全部状态</SelectItem>
                <SelectItem value="failed">仅看失败</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>

          <Select value={activeChannel} onValueChange={setChannelFilter}>
            <SelectTrigger
              aria-label="按推送渠道筛选"
              className="h-8 w-40 bg-card text-xs [&>span]:truncate"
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

          {!!logs?.length && (
            <Button
              variant="outline"
              size="sm"
              disabled={clearing}
              onClick={() => setConfirmClear(true)}
            >
              {clearing && (
                <Loader2
                  data-icon="inline-start"
                  aria-hidden="true"
                  className="animate-spin"
                />
              )}
              清空记录
            </Button>
          )}
        </div>
      </div>

      <div className="overflow-hidden rounded-lg border bg-card">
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
              className="divide-y divide-border"
            >
              {Array.from({ length: 5 }).map((_, index) => (
                <div key={index} className="flex items-start gap-3 px-4 py-3.5">
                  <Skeleton className="mt-0.5 size-5 rounded-full" />
                  <div className="flex flex-1 flex-col gap-1.5">
                    <Skeleton className="h-4 w-56 max-w-full" />
                    <Skeleton className="h-3 w-40 max-w-full" />
                  </div>
                  <Skeleton className="h-3 w-12" />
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
            />
          )
          : (
            <ol className="divide-y divide-border">
              {visible.map((log) => {
                const Icon = CHANNEL_META[log.channelType].icon;
                const link = safeLink(log.itemLink);
                const retrying = Boolean(retryingIds[log.id]);
                return (
                  <li key={log.id} className="flex items-start gap-3 px-4 py-3">
                    <Badge
                      variant={log.ok ? "secondary" : "destructive"}
                      className="mt-0.5 size-5 p-0"
                    >
                      {log.ok
                        ? <Check aria-hidden="true" />
                        : <X aria-hidden="true" />}
                      <span className="sr-only">
                        {log.ok ? "成功" : "失败"}
                      </span>
                    </Badge>
                    <div className="flex min-w-0 flex-1 flex-col gap-1">
                      {link
                        ? (
                          <a
                            href={link}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="truncate text-sm hover:underline"
                            title={log.itemTitle}
                          >
                            {log.itemTitle}
                          </a>
                        )
                        : (
                          <p className="truncate text-sm" title={log.itemTitle}>
                            {log.itemTitle}
                          </p>
                        )}
                      <p className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        <span
                          className="max-w-40 truncate"
                          title={log.feedTitle}
                        >
                          {log.feedTitle}
                        </span>
                        <ArrowRight className="size-3" aria-hidden="true" />
                        <Icon className="size-3" aria-hidden="true" />
                        <span
                          className="max-w-40 truncate"
                          title={log.channelName}
                        >
                          {log.channelName}
                        </span>
                      </p>
                      {log.error && (
                        <p className="break-words font-mono text-xs text-destructive">
                          {log.error}
                        </p>
                      )}
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      {!log.ok && log.retryable && (
                        <Button
                          variant="outline"
                          size="xs"
                          disabled={retrying}
                          onClick={() => retry(log.id)}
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
                      <time
                        dateTime={log.at}
                        title={new Date(log.at).toLocaleString("zh-CN")}
                        className="text-xs tabular-nums text-muted-foreground"
                      >
                        {relativeTime(log.at)}
                      </time>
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
