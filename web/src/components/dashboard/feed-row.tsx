import { useState } from "react";
import {
  FileText,
  MoreHorizontal,
  Pencil,
  RefreshCw,
  Trash2,
} from "lucide-react";
import { toast } from "sonner";
import { mutate } from "swr";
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
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu.tsx";
import { Switch } from "../ui/switch.tsx";
import {
  api,
  boostPolling,
  CHANNEL_META,
  formatDateTime,
  relativeTime,
} from "../../lib/client.ts";
import type { Channel, Feed, RefreshResult } from "../../lib/types.ts";
import { cn } from "../../lib/utils.ts";
import { StatusDot } from "./status-dot.tsx";

const MAX_VISIBLE_CHANNELS = 4;

export function FeedRow({
  feed,
  channelsById,
  onSelect,
  onEdit,
}: {
  feed: Feed;
  channelsById: ReadonlyMap<string, Channel>;
  onSelect: () => void;
  onEdit: () => void;
}) {
  const [refreshing, setRefreshing] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const bound = feed.channelIds
    .map((id) => channelsById.get(id))
    .filter((channel): channel is Channel => Boolean(channel));
  const visibleChannels = bound.slice(0, MAX_VISIBLE_CHANNELS);
  const extraChannelCount = bound.length - visibleChannels.length;

  async function toggleEnabled(enabled: boolean) {
    await mutate<Feed[]>(
      "/api/feeds",
      (list) => list?.map((f) => (f.id === feed.id ? { ...f, enabled } : f)),
      { revalidate: false },
    );
    try {
      await api(`/api/feeds/${feed.id}`, {
        method: "PATCH",
        body: { enabled },
      });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "操作失败");
    }
    mutate("/api/feeds");
  }

  async function refresh() {
    if (!feed.enabled) return;
    setRefreshing(true);
    try {
      const r = await api<RefreshResult>(`/api/feeds/${feed.id}/refresh`, {
        method: "POST",
      });
      if (r.ok) {
        toast.success(`「${feed.title}」已提交抓取任务`);
        boostPolling();
      } else {
        toast.error("抓取失败", { description: r.error });
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "刷新失败");
    } finally {
      setRefreshing(false);
      mutate("/api/feeds");
      mutate("/api/channels");
    }
  }

  async function remove() {
    setDeleting(true);
    try {
      await api(`/api/feeds/${feed.id}`, { method: "DELETE" });
      toast.success("已删除订阅源");
      setConfirmDelete(false);
      mutate("/api/feeds");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "删除失败");
    } finally {
      setDeleting(false);
    }
  }

  return (
    <li
      className={cn(
        "transition-colors hover:bg-muted/35",
        !feed.enabled && "bg-muted/25",
      )}
    >
      <div className="flex min-h-[60px] items-center gap-3 px-4 py-3">
        <button
          type="button"
          onClick={onSelect}
          className="group -my-1 flex min-w-0 flex-1 items-start gap-3 rounded-md py-1 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <StatusDot
            status={feed.status}
            disabled={!feed.enabled}
            className="mt-[5px]"
          />
          <span className="flex min-w-0 flex-1 flex-col gap-1">
            <span className="flex min-w-0 items-center gap-2">
              <span
                className={cn(
                  "truncate text-[0.90625rem] font-medium leading-snug text-foreground transition-colors group-hover:text-primary",
                  !feed.enabled && "text-muted-foreground",
                )}
              >
                {feed.title}
              </span>
              {feed.category && (
                <span className="shrink-0 rounded-md bg-muted px-1.5 py-0.5 text-[0.6875rem] font-normal text-muted-foreground">
                  {feed.category}
                </span>
              )}
            </span>

            {feed.status === "error" && feed.lastError && (
              <span className="truncate text-xs text-destructive">
                {feed.lastError}
              </span>
            )}

            <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
              {bound.length === 0
                ? (
                  <span className="text-muted-foreground">
                    未绑定渠道
                  </span>
                )
                : (
                  <span className="inline-flex items-center gap-1">
                    <span className="sr-only">已绑定渠道：</span>
                    {visibleChannels.map((c) => {
                      const Icon = CHANNEL_META[c.type].icon;
                      return (
                        <span
                          key={c.id}
                          title={c.name}
                          className={cn(
                            "flex size-5 items-center justify-center rounded-md border border-border/75 bg-background text-muted-foreground",
                            !c.enabled && "opacity-40",
                          )}
                        >
                          <Icon className="size-3" aria-hidden="true" />
                          <span className="sr-only">{c.name}</span>
                        </span>
                      );
                    })}
                    {extraChannelCount > 0 && (
                      <span className="text-[0.6875rem] tabular-nums text-muted-foreground">
                        +{extraChannelCount}
                      </span>
                    )}
                  </span>
                )}
              {feed.lastFetchedAt
                ? (
                  <time
                    dateTime={feed.lastFetchedAt}
                    title={formatDateTime(feed.lastFetchedAt)}
                    className="shrink-0 tabular-nums text-muted-foreground"
                  >
                    {relativeTime(feed.lastFetchedAt)}
                  </time>
                )
                : (
                  <span className="shrink-0 tabular-nums text-muted-foreground">
                    从未
                  </span>
                )}
            </span>
          </span>
        </button>

        <div className="flex shrink-0 items-center gap-1.5 sm:gap-2">
          <Switch
            checked={feed.enabled}
            onCheckedChange={toggleEnabled}
            aria-label={`启用 ${feed.title}`}
          />
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon"
                className="size-10 text-muted-foreground hover:text-foreground sm:size-8"
                aria-label={`更多操作 ${feed.title}`}
              >
                <MoreHorizontal className="size-4" aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-40">
              <DropdownMenuItem onSelect={onSelect}>
                <FileText aria-hidden="true" />
                查看详情
              </DropdownMenuItem>
              <DropdownMenuItem
                onSelect={refresh}
                disabled={refreshing || !feed.enabled}
              >
                <RefreshCw
                  className={cn(refreshing && "animate-spin")}
                  aria-hidden="true"
                />
                {refreshing ? "正在抓取…" : "立即抓取"}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={onEdit}>
                <Pencil aria-hidden="true" />
                编辑
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                onSelect={() => setConfirmDelete(true)}
                className="text-destructive focus:bg-destructive/10 focus:text-destructive"
              >
                <Trash2 aria-hidden="true" />
                删除
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>

      <AlertDialog open={confirmDelete} onOpenChange={setConfirmDelete}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>删除订阅源</AlertDialogTitle>
            <AlertDialogDescription>
              确定删除「{feed.title}」吗？相关文章和推送绑定会一并移除。
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                remove();
              }}
            >
              删除
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </li>
  );
}
