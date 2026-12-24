import { useMemo, useState } from "react";
import {
  ChevronRight,
  Link2,
  Loader2,
  MoreHorizontal,
  Pencil,
  Plus,
  Send,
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
import { Skeleton } from "../ui/skeleton.tsx";
import { Switch } from "../ui/switch.tsx";
import {
  api,
  boostPolling,
  CHANNEL_META,
  formatDateTime,
  relativeTime,
  useChannels,
  useFeeds,
} from "../../lib/client.ts";
import type { Channel } from "../../lib/types.ts";
import { cn } from "../../lib/utils.ts";
import { ChannelBindingsSheet } from "./channel-bindings-sheet.tsx";
import { ChannelDialog } from "./channel-dialog.tsx";
import { EmptyState } from "./empty-state.tsx";

export function ChannelsPanel() {
  const { data: channels, isLoading, error } = useChannels();
  const { data: feeds = [] } = useFeeds();
  const [open, setOpen] = useState(false);

  const feedCountByChannel = useMemo(() => {
    const counts = new Map<string, number>();
    for (const feed of feeds) {
      for (const channelId of feed.channelIds) {
        counts.set(channelId, (counts.get(channelId) ?? 0) + 1);
      }
    }
    return counts;
  }, [feeds]);

  return (
    <section aria-labelledby="channels-heading" className="flex flex-col gap-4">
      <div className="flex items-start justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h2
            id="channels-heading"
            className="text-base font-semibold tracking-tight text-foreground text-balance"
          >
            推送渠道
          </h2>
          <p className="text-sm text-muted-foreground text-pretty">
            点击渠道管理绑定的订阅源，新文章将按绑定关系自动推送。
          </p>
        </div>
        <Button onClick={() => setOpen(true)} className="shrink-0">
          <Plus aria-hidden="true" />
          添加渠道
        </Button>
      </div>

      {error
        ? (
          <p
            role="alert"
            className="py-10 text-center text-sm text-destructive"
          >
            {error.message}
          </p>
        )
        : isLoading
        ? (
          <div
            role="status"
            aria-label="加载推送渠道"
            className="grid gap-3.5 sm:grid-cols-2 lg:grid-cols-3"
          >
            {Array.from({ length: 3 }).map((_, index) => (
              <div
                key={index}
                className="flex flex-col gap-4 rounded-xl border border-border/80 bg-card p-4 shadow-xs"
              >
                <div className="flex items-start justify-between gap-3">
                  <div className="flex items-center gap-3">
                    <Skeleton className="size-10 rounded-lg" />
                    <div className="flex flex-col gap-1.5">
                      <Skeleton className="h-4 w-28" />
                      <Skeleton className="h-3 w-16" />
                    </div>
                  </div>
                  <div className="flex items-center gap-2">
                    <Skeleton className="h-5 w-8 rounded-full" />
                    <Skeleton className="size-7 rounded-md" />
                  </div>
                </div>
                <Skeleton className="h-7 w-full rounded-lg" />
                <div className="grid grid-cols-3 gap-2">
                  <Skeleton className="h-9 w-full" />
                  <Skeleton className="h-9 w-full" />
                  <Skeleton className="h-9 w-full" />
                </div>
                <div className="border-t border-border/60 pt-2.5">
                  <Skeleton className="h-4 w-24" />
                </div>
              </div>
            ))}
          </div>
        )
        : !channels?.length
        ? (
          <div className="rounded-xl border border-dashed border-border bg-card">
            <EmptyState
              title="还没有推送渠道"
              description="目前支持 Server酱 Max 和 Telegram 推送渠道。"
              action={
                <Button variant="outline" onClick={() => setOpen(true)}>
                  <Plus aria-hidden="true" />
                  添加第一个渠道
                </Button>
              }
            />
          </div>
        )
        : (
          <ul className="grid gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
            {channels.map((c) => (
              <ChannelCard
                key={c.id}
                channel={c}
                feedCount={feedCountByChannel.get(c.id) ?? 0}
              />
            ))}
          </ul>
        )}

      <ChannelDialog open={open} onOpenChange={setOpen} />
    </section>
  );
}

function ChannelCard({
  channel,
  feedCount,
}: {
  channel: Channel;
  feedCount: number;
}) {
  const [testing, setTesting] = useState(false);
  const [bindingsOpen, setBindingsOpen] = useState(false);
  const [editing, setEditing] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const meta = CHANNEL_META[channel.type];
  const Icon = meta.icon;

  async function toggle(enabled: boolean) {
    await mutate<Channel[]>(
      "/api/channels",
      (list) => list?.map((c) => (c.id === channel.id ? { ...c, enabled } : c)),
      { revalidate: false },
    );
    try {
      await api(`/api/channels/${channel.id}`, {
        method: "PATCH",
        body: { enabled },
      });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "操作失败");
    }
    mutate("/api/channels");
  }

  async function test() {
    if (testing || !channel.enabled) return;
    setTesting(true);
    try {
      await api(`/api/channels/${channel.id}/test`, { method: "POST" });
      toast.success(`测试消息已发送到「${channel.name}」`);
      boostPolling();
    } catch (err) {
      toast.error("测试推送失败", {
        description: err instanceof Error ? err.message : undefined,
      });
    } finally {
      setTesting(false);
      mutate("/api/channels");
      mutate("/api/logs");
    }
  }

  async function remove() {
    setDeleting(true);
    try {
      await api(`/api/channels/${channel.id}`, { method: "DELETE" });
      toast.success("已删除渠道");
      setConfirmDelete(false);
      mutate("/api/channels");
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
        "group/card relative flex flex-col gap-3.5 rounded-xl border border-border/80 bg-card p-4 shadow-xs transition-colors hover:border-border",
        !channel.enabled && "opacity-75",
      )}
    >
      <div className="flex items-start justify-between gap-2.5">
        <div className="flex min-w-0 flex-1 items-center gap-3">
          <div
            className={cn(
              "flex size-10 shrink-0 items-center justify-center rounded-lg transition-colors",
              channel.enabled
                ? "bg-primary/10 text-primary"
                : "bg-muted text-muted-foreground",
            )}
          >
            <Icon className="size-[1.125rem]" aria-hidden="true" />
          </div>
          <div className="flex min-w-0 flex-col gap-0.5">
            <h3 className="truncate text-sm font-medium text-foreground">
              {channel.name}
            </h3>
            <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
              <span className="truncate">{meta.label}</span>
              {!channel.enabled && (
                <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[0.6875rem] leading-none">
                  已停用
                </span>
              )}
              {testing && (
                <span className="inline-flex shrink-0 items-center gap-1 text-[0.6875rem] text-primary">
                  <Loader2 className="size-3 animate-spin" aria-hidden="true" />
                  测试中
                </span>
              )}
            </div>
          </div>
        </div>

        <div className="relative z-10 flex shrink-0 items-center gap-1.5 pt-0.5">
          <Switch
            checked={channel.enabled}
            onCheckedChange={toggle}
            aria-label={`启用 ${channel.name}`}
          />
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={`更多操作 ${channel.name}`}
                className="text-muted-foreground hover:text-foreground"
              >
                {testing
                  ? <Loader2 className="size-4 animate-spin" aria-hidden="true" />
                  : <MoreHorizontal className="size-4" aria-hidden="true" />}
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-40">
              <DropdownMenuItem onSelect={() => setBindingsOpen(true)}>
                <Link2 aria-hidden="true" />
                管理绑定源
              </DropdownMenuItem>
              <DropdownMenuItem
                disabled={testing || !channel.enabled}
                onSelect={() => {
                  test();
                }}
              >
                {testing
                  ? <Loader2 className="animate-spin" aria-hidden="true" />
                  : <Send aria-hidden="true" />}
                {testing ? "发送测试中…" : "发送测试"}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={() => setEditing(true)}>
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

      <p className="truncate rounded-lg bg-muted/65 px-2.5 py-1.5 font-mono text-xs text-muted-foreground">
        {channel.targetPreview}
      </p>

      <dl className="grid grid-cols-3 gap-2">
        <div className="flex flex-col gap-0.5">
          <dt className="text-[0.6875rem] text-muted-foreground">绑定源</dt>
          <dd className="text-sm font-medium tabular-nums text-foreground">
            {feedCount}
          </dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="text-[0.6875rem] text-muted-foreground">已推送</dt>
          <dd className="text-sm font-medium tabular-nums text-foreground">
            {channel.deliveredCount}
          </dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="text-[0.6875rem] text-muted-foreground">最近推送</dt>
          <dd className="truncate text-sm font-medium tabular-nums text-foreground">
            {channel.lastDeliveryAt
              ? (
                <time
                  dateTime={channel.lastDeliveryAt}
                  title={formatDateTime(channel.lastDeliveryAt)}
                >
                  {relativeTime(channel.lastDeliveryAt)}
                </time>
              )
              : "从未"}
          </dd>
        </div>
      </dl>

      <button
        type="button"
        onClick={() => setBindingsOpen(true)}
        aria-label={`管理 ${channel.name} 的绑定源`}
        className="group/bind mt-auto flex w-full cursor-pointer items-center justify-between border-t border-border/60 pt-2.5 text-xs text-muted-foreground transition-colors outline-none after:absolute after:inset-0 after:rounded-xl group-hover/card:text-primary focus-visible:text-primary focus-visible:after:ring-2 focus-visible:after:ring-ring"
      >
        <span>管理绑定源</span>
        <ChevronRight
          className="size-3.5 transition-transform group-hover/card:translate-x-0.5"
          aria-hidden="true"
        />
      </button>

      <ChannelBindingsSheet
        channel={channel}
        open={bindingsOpen}
        onOpenChange={setBindingsOpen}
      />

      <ChannelDialog
        channel={channel}
        open={editing}
        onOpenChange={setEditing}
      />

      <AlertDialog open={confirmDelete} onOpenChange={setConfirmDelete}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>删除推送渠道</AlertDialogTitle>
            <AlertDialogDescription>
              确定删除渠道「{channel.name}」吗？相关订阅绑定会一并移除。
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
