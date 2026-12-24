import { useEffect, useMemo, useRef, useState } from "react";
import { Loader2, Search, X } from "lucide-react";
import { toast } from "sonner";
import { mutate } from "swr";
import { Button } from "../ui/button.tsx";
import { Checkbox } from "../ui/checkbox.tsx";
import { Input } from "../ui/input.tsx";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select.tsx";
import {
  Sheet,
  SheetBody,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "../ui/sheet.tsx";
import { Skeleton } from "../ui/skeleton.tsx";
import { api, CHANNEL_META, useFeeds } from "../../lib/client.ts";
import type { Channel, Feed } from "../../lib/types.ts";
import { cn } from "../../lib/utils.ts";
import { EmptyState } from "./empty-state.tsx";
import { StatusDot } from "./status-dot.tsx";

const ALL_CATEGORY = "__all__";
const encodeCategory = (category: string) => `cat:${category}`;
const decodeCategory = (value: string) =>
  value === ALL_CATEGORY
    ? null
    : value.startsWith("cat:")
    ? value.slice(4)
    : null;

export function ChannelBindingsSheet({
  channel,
  open,
  onOpenChange,
}: {
  channel: Channel;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { data: feeds = [], isLoading, error } = useFeeds();
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState<string | null>(null);
  const pendingRef = useRef(new Set<string>());
  const [pendingIds, setPendingIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const [batchBusy, setBatchBusy] = useState(false);

  useEffect(() => {
    if (open) {
      setQuery("");
      setCategory(null);
    }
  }, [open, channel.id]);

  const meta = CHANNEL_META[channel.type];
  const Icon = meta.icon;

  const categories = useMemo(
    () => Array.from(new Set(feeds.map((f) => f.category).filter(Boolean))),
    [feeds],
  );
  const activeCategory = category !== null && categories.includes(category)
    ? category
    : null;

  const visibleFeeds = useMemo(() => {
    const q = query.trim().toLowerCase();
    return feeds.filter(
      (f) =>
        (activeCategory === null || f.category === activeCategory) &&
        (!q ||
          f.title.toLowerCase().includes(q) ||
          f.url.toLowerCase().includes(q)),
    );
  }, [feeds, query, activeCategory]);

  const boundTotal = useMemo(
    () => feeds.filter((f) => f.channelIds.includes(channel.id)).length,
    [feeds, channel.id],
  );
  const visibleBoundCount = useMemo(
    () => visibleFeeds.filter((f) => f.channelIds.includes(channel.id)).length,
    [visibleFeeds, channel.id],
  );

  const allVisibleBound = visibleFeeds.length > 0 &&
    visibleBoundCount === visibleFeeds.length;
  const noneVisibleBound = visibleBoundCount === 0;
  const anyBusy = batchBusy || pendingIds.size > 0;

  function syncPending() {
    setPendingIds(new Set(pendingRef.current));
  }

  async function setBinding(feed: Feed, on: boolean) {
    if (pendingRef.current.has(feed.id) || batchBusy) return;
    const channelIds = on
      ? Array.from(new Set([...feed.channelIds, channel.id]))
      : feed.channelIds.filter((id) => id !== channel.id);

    pendingRef.current.add(feed.id);
    syncPending();
    try {
      await mutate<Feed[]>(
        "/api/feeds",
        (list) =>
          list?.map((f) => (f.id === feed.id ? { ...f, channelIds } : f)),
        { revalidate: false },
      );
      await api(`/api/feeds/${feed.id}`, {
        method: "PATCH",
        body: { channelIds },
      });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "更新绑定失败");
    } finally {
      try {
        await mutate("/api/feeds");
      } finally {
        pendingRef.current.delete(feed.id);
        syncPending();
      }
    }
  }

  async function setBatch(on: boolean) {
    if (batchBusy) return;
    const targets = visibleFeeds.filter(
      (f) =>
        f.channelIds.includes(channel.id) !== on &&
        !pendingRef.current.has(f.id),
    );
    if (targets.length === 0) return;

    const nextById = new Map<string, string[]>();
    for (const feed of targets) {
      const nextIds = on
        ? Array.from(new Set([...feed.channelIds, channel.id]))
        : feed.channelIds.filter((id) => id !== channel.id);
      nextById.set(feed.id, nextIds);
      pendingRef.current.add(feed.id);
    }

    setBatchBusy(true);
    syncPending();
    try {
      await mutate<Feed[]>(
        "/api/feeds",
        (list) =>
          list?.map((f) => {
            const next = nextById.get(f.id);
            return next ? { ...f, channelIds: next } : f;
          }),
        { revalidate: false },
      );

      const results = await Promise.allSettled(
        targets.map((feed) =>
          api(`/api/feeds/${feed.id}`, {
            method: "PATCH",
            body: { channelIds: nextById.get(feed.id)! },
          })
        ),
      );

      const failures = results.filter(
        (r): r is PromiseRejectedResult => r.status === "rejected",
      );
      if (failures.length > 0) {
        const firstReason = failures[0].reason;
        toast.error(
          failures.length === 1 && firstReason instanceof Error
            ? firstReason.message
            : `有 ${failures.length} 个订阅源更新失败`,
        );
      }
    } finally {
      try {
        await mutate("/api/feeds");
      } finally {
        for (const feed of targets) {
          pendingRef.current.delete(feed.id);
        }
        syncPending();
        setBatchBusy(false);
      }
    }
  }

  const isFiltered = query.trim().length > 0 || activeCategory !== null;

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="responsive">
        <SheetHeader>
          <div className="flex min-w-0 items-center gap-3">
            <div
              className={cn(
                "flex size-9 shrink-0 items-center justify-center rounded-lg",
                channel.enabled
                  ? "bg-primary/10 text-primary"
                  : "bg-muted text-muted-foreground",
              )}
            >
              <Icon className="size-4" aria-hidden="true" />
            </div>
            <div className="flex min-w-0 flex-col gap-0.5">
              <div className="flex min-w-0 items-center gap-2">
                <SheetTitle className="truncate">{channel.name}</SheetTitle>
                <span className="shrink-0 rounded-md bg-muted px-1.5 py-0.5 text-[0.6875rem] font-normal text-muted-foreground">
                  {meta.label}
                </span>
              </div>
              <SheetDescription className="tabular-nums">
                已绑定 {boundTotal} / {feeds.length} 个订阅源
                {!channel.enabled ? "（渠道已停用）" : ""}
              </SheetDescription>
            </div>
          </div>
        </SheetHeader>

        {feeds.length > 0 && (
          <search
            aria-label="筛选订阅源"
            className="flex flex-col gap-2.5 border-b border-border/80 px-5 py-3"
          >
            <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
              <div className="relative min-w-0 flex-1">
                <Search
                  className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground"
                  aria-hidden="true"
                />
                <Input
                  type="search"
                  enterKeyHint="search"
                  autoCorrect="off"
                  spellCheck={false}
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  placeholder="搜索订阅源名称或地址"
                  aria-label="搜索订阅源"
                  className="h-9 bg-background pl-8 pr-9 [&::-webkit-search-cancel-button]:hidden"
                />
                {query && (
                  <button
                    type="button"
                    onClick={() => setQuery("")}
                    aria-label="清除搜索"
                    className="absolute right-1.5 top-1/2 flex size-6 -translate-y-1/2 items-center justify-center rounded-full text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    <X className="size-3.5" aria-hidden="true" />
                  </button>
                )}
              </div>

              {categories.length > 0 && (
                <Select
                  value={activeCategory === null
                    ? ALL_CATEGORY
                    : encodeCategory(activeCategory)}
                  onValueChange={(value) => setCategory(decodeCategory(value))}
                >
                  <SelectTrigger
                    aria-label="按分类筛选"
                    className={cn(
                      "h-9 w-full sm:w-36 [&>span]:truncate",
                      activeCategory !== null
                        ? "border-primary/40 bg-primary/10 font-medium text-primary dark:bg-primary/15"
                        : "bg-background",
                    )}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      <SelectItem value={ALL_CATEGORY}>全部分类</SelectItem>
                      {categories.map((c) => (
                        <SelectItem key={c} value={encodeCategory(c)}>
                          {c}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              )}
            </div>

            <div className="flex items-center justify-between gap-2 text-xs">
              <span className="flex items-center gap-1.5 text-muted-foreground tabular-nums">
                {anyBusy && (
                  <Loader2
                    className="size-3 animate-spin text-primary"
                    aria-hidden="true"
                  />
                )}
                {isFiltered
                  ? `匹配 ${visibleFeeds.length} 个 · 已选 ${visibleBoundCount} 个`
                  : `共 ${feeds.length} 个 · 已选 ${boundTotal} 个`}
              </span>
              <div className="flex shrink-0 items-center gap-1">
                <Button
                  variant="ghost"
                  size="xs"
                  disabled={anyBusy || allVisibleBound ||
                    visibleFeeds.length === 0}
                  onClick={() => setBatch(true)}
                  className="text-muted-foreground hover:text-foreground"
                >
                  全选当前
                </Button>
                <span className="text-border" aria-hidden="true">
                  /
                </span>
                <Button
                  variant="ghost"
                  size="xs"
                  disabled={anyBusy || noneVisibleBound}
                  onClick={() => setBatch(false)}
                  className="text-muted-foreground hover:text-foreground"
                >
                  清空当前
                </Button>
              </div>
            </div>
          </search>
        )}

        <SheetBody className="px-3 py-2.5 sm:px-4">
          {error
            ? (
              <p
                role="alert"
                className="px-2 py-10 text-center text-sm text-destructive"
              >
                {error.message}
              </p>
            )
            : isLoading
            ? (
              <div
                role="status"
                aria-label="加载订阅源列表"
                className="flex flex-col gap-1.5 px-2 py-2"
              >
                {Array.from({ length: 5 }).map((_, index) => (
                  <div
                    key={index}
                    className="flex items-center justify-between gap-3 rounded-lg px-2 py-3"
                  >
                    <div className="flex min-w-0 flex-1 items-center gap-2.5">
                      <Skeleton className="size-2.5 shrink-0 rounded-full" />
                      <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                        <Skeleton className="h-4 w-44 max-w-full" />
                        <Skeleton className="h-3 w-16" />
                      </div>
                    </div>
                    <Skeleton className="size-4 shrink-0 rounded" />
                  </div>
                ))}
              </div>
            )
            : feeds.length === 0
            ? (
              <EmptyState
                title="还没有订阅源"
                description="先在「订阅源」页面添加订阅源，再回来配置该渠道的推送绑定。"
              />
            )
            : visibleFeeds.length === 0
            ? (
              <EmptyState
                title="没有匹配的订阅源"
                description="调整分类或搜索关键词试试。"
                action={isFiltered
                  ? (
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => {
                        setQuery("");
                        setCategory(null);
                      }}
                    >
                      重置筛选
                    </Button>
                  )
                  : undefined}
              />
            )
            : (
              <ul className="flex flex-col gap-1">
                {visibleFeeds.map((feed) => {
                  const bound = feed.channelIds.includes(channel.id);
                  const rowBusy = batchBusy || pendingIds.has(feed.id);
                  return (
                    <li key={feed.id}>
                      <label
                        className={cn(
                          "flex min-h-[52px] cursor-pointer items-center justify-between gap-3 rounded-lg px-3 py-2.5 transition-colors select-none",
                          bound
                            ? "bg-primary/[0.06] hover:bg-primary/[0.1] dark:bg-primary/10 dark:hover:bg-primary/15"
                            : "hover:bg-accent/60",
                          rowBusy && "opacity-70",
                        )}
                      >
                        <div className="flex min-w-0 flex-1 items-start gap-2.5">
                          <StatusDot
                            status={feed.status}
                            disabled={!feed.enabled}
                            className="mt-1.5"
                          />
                          <div className="flex min-w-0 flex-1 flex-col gap-1">
                            <span
                              className={cn(
                                "truncate text-sm font-medium leading-snug",
                                !feed.enabled &&
                                  "text-muted-foreground line-through",
                              )}
                              title={feed.title}
                            >
                              {feed.title}
                            </span>
                            <div className="flex flex-wrap items-center gap-1.5 text-[0.6875rem] text-muted-foreground">
                              {feed.category && (
                                <span className="max-w-36 truncate rounded bg-muted px-1.5 py-0.5">
                                  {feed.category}
                                </span>
                              )}
                              {!feed.enabled && (
                                <span className="rounded bg-muted px-1.5 py-0.5">
                                  已停用
                                </span>
                              )}
                              {feed.status === "error" && (
                                <span className="text-destructive">
                                  抓取异常
                                </span>
                              )}
                            </div>
                          </div>
                        </div>

                        <span className="flex size-8 shrink-0 items-center justify-center">
                          <Checkbox
                            disabled={rowBusy}
                            checked={bound}
                            onCheckedChange={(v) =>
                              setBinding(feed, v === true)}
                            aria-label={`${feed.title} → ${channel.name}`}
                          />
                        </span>
                      </label>
                    </li>
                  );
                })}
              </ul>
            )}
        </SheetBody>

        <SheetFooter className="flex-row items-center justify-between gap-3">
          <span className="text-xs text-muted-foreground">
            勾选后自动保存
          </span>
          <Button size="sm" onClick={() => onOpenChange(false)}>
            完成
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  );
}
