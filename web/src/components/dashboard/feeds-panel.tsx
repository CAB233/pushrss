import { useEffect, useMemo, useRef, useState } from "react";
import {
  Download,
  Loader2,
  MoreHorizontal,
  Plus,
  RefreshCw,
  Rss,
  Search,
  Upload,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { mutate } from "swr";
import { Button } from "../ui/button.tsx";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu.tsx";
import { Input } from "../ui/input.tsx";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select.tsx";
import { Skeleton } from "../ui/skeleton.tsx";
import { api, boostPolling, useChannels, useFeeds } from "../../lib/client.ts";
import type { Feed, FeedStatusFilter, RefreshResult } from "../../lib/types.ts";
import { cn } from "../../lib/utils.ts";
import { EmptyState } from "./empty-state.tsx";
import { FeedDetailSheet } from "./feed-detail-sheet.tsx";
import { FeedDialog } from "./feed-dialog.tsx";
import { FeedRow } from "./feed-row.tsx";
import { OpmlDialog } from "./opml-dialog.tsx";

const ALL_CATEGORY = "__all__";
const encodeCategory = (category: string) => `cat:${category}`;
const decodeCategory = (value: string) =>
  value === ALL_CATEGORY
    ? null
    : value.startsWith("cat:")
    ? value.slice(4)
    : null;

const STATUS_FILTERS: readonly { value: FeedStatusFilter; label: string }[] = [
  { value: "all", label: "全部" },
  { value: "error", label: "异常" },
  { value: "disabled", label: "已停用" },
  { value: "unbound", label: "未绑定" },
  { value: "ok", label: "正常" },
];

function matchesStatus(feed: Feed, filter: FeedStatusFilter): boolean {
  switch (filter) {
    case "all":
      return true;
    case "ok":
      return feed.enabled && feed.status === "ok";
    case "error":
      return feed.status === "error";
    case "disabled":
      return !feed.enabled;
    case "unbound":
      return feed.channelIds.length === 0;
  }
}

export interface FeedsPanelProps {
  statusFilter?: FeedStatusFilter;
  onStatusFilterChange?: (v: FeedStatusFilter) => void;
}

export function FeedsPanel({
  statusFilter,
  onStatusFilterChange,
}: FeedsPanelProps = {}) {
  const { data: feeds, isLoading, error } = useFeeds();
  const { data: channels = [] } = useChannels();
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState<string | null>(null);
  const [localStatus, setLocalStatus] = useState<FeedStatusFilter>("all");
  const [dialogOpen, setDialogOpen] = useState(false);
  const [opmlOpen, setOpmlOpen] = useState(false);
  const [refreshingAll, setRefreshingAll] = useState(false);
  const [exporting, setExporting] = useState(false);
  const [editing, setEditing] = useState<Feed | null>(null);
  const [selectedFeedId, setSelectedFeedId] = useState<string | null>(null);
  const pillStripRef = useRef<HTMLDivElement>(null);
  const [pillScrollHints, setPillScrollHints] = useState({
    left: false,
    right: false,
  });

  const activeStatus = statusFilter ?? localStatus;
  const setStatus = onStatusFilterChange ?? setLocalStatus;

  const channelsById = useMemo(
    () => new Map(channels.map((channel) => [channel.id, channel])),
    [channels],
  );

  useEffect(() => {
    const el = pillStripRef.current;
    if (!el) return;
    const updateHints = () => {
      const left = el.scrollLeft > 2;
      const right = el.scrollLeft + el.clientWidth < el.scrollWidth - 2;
      setPillScrollHints((prev) =>
        prev.left === left && prev.right === right ? prev : { left, right }
      );
    };
    updateHints();
    el.addEventListener("scroll", updateHints, { passive: true });
    const observer = new ResizeObserver(updateHints);
    observer.observe(el);
    return () => {
      el.removeEventListener("scroll", updateHints);
      observer.disconnect();
    };
  }, [feeds?.length]);

  const categories = useMemo(
    () =>
      Array.from(
        new Set((feeds ?? []).map((f) => f.category).filter(Boolean)),
      ),
    [feeds],
  );
  const activeCategory = category !== null && categories.includes(category)
    ? category
    : null;

  const statusCounts = useMemo(() => {
    const list = feeds ?? [];
    const counts: Record<FeedStatusFilter, number> = {
      all: list.length,
      ok: 0,
      error: 0,
      disabled: 0,
      unbound: 0,
    };
    for (const feed of list) {
      if (matchesStatus(feed, "ok")) counts.ok += 1;
      if (matchesStatus(feed, "error")) counts.error += 1;
      if (matchesStatus(feed, "disabled")) counts.disabled += 1;
      if (matchesStatus(feed, "unbound")) counts.unbound += 1;
    }
    return counts;
  }, [feeds]);

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase();
    return (feeds ?? []).filter(
      (f) =>
        matchesStatus(f, activeStatus) &&
        (activeCategory === null || f.category === activeCategory) &&
        (!q || f.title.toLowerCase().includes(q) ||
          f.url.toLowerCase().includes(q)),
    );
  }, [feeds, query, activeCategory, activeStatus]);

  const selectedFeed = useMemo(
    () => (feeds ?? []).find((f) => f.id === selectedFeedId) ?? null,
    [feeds, selectedFeedId],
  );

  const hasFilters = Boolean(
    query.trim() || activeStatus !== "all" || activeCategory !== null,
  );

  function openCreate() {
    setEditing(null);
    setDialogOpen(true);
  }

  function openEdit(feed: Feed) {
    setEditing(feed);
    setDialogOpen(true);
  }

  function resetFilters() {
    setQuery("");
    setCategory(null);
    setStatus("all");
  }

  async function refreshAll() {
    setRefreshingAll(true);
    try {
      const results = await api<RefreshResult[]>("/api/feeds/refresh-all", {
        method: "POST",
      });
      boostPolling();
      toast.success(`已提交 ${results.length} 个订阅源的抓取任务`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "刷新失败");
    } finally {
      setRefreshingAll(false);
      mutate("/api/feeds");
      mutate("/api/channels");
    }
  }

  async function exportOpml() {
    setExporting(true);
    try {
      const res = await fetch("/api/feeds/opml", {
        credentials: "same-origin",
      });
      if (res.status === 401) {
        globalThis.dispatchEvent(new Event("session-expired"));
        return;
      }
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        const message = typeof data.error === "string"
          ? data.error
          : data.error?.message ?? `导出失败 (${res.status})`;
        throw new Error(message);
      }
      const blob = await res.blob();
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = "pushrss-feeds.opml";
      document.body.appendChild(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 60_000);
      toast.success("已导出 OPML 文件");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "导出失败");
    } finally {
      setExporting(false);
    }
  }

  const busyMenuAction = refreshingAll || exporting;

  return (
    <section aria-labelledby="feeds-heading" className="flex flex-col gap-3.5">
      <h2 id="feeds-heading" className="sr-only">
        订阅源
      </h2>

      {/* 极简工具栏：搜索 + 唯一主按钮「添加」 + 更多操作菜单 */}
      <search aria-label="筛选订阅源" className="flex flex-col gap-3.5">
        <div className="flex items-center gap-2">
          <div className="relative min-w-0 flex-1">
            <Search
              className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground"
              aria-hidden="true"
            />
            <Input
              type="search"
              enterKeyHint="search"
              autoCorrect="off"
              spellCheck={false}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="搜索名称或地址"
              aria-label="搜索订阅源"
              className="h-9 rounded-lg border-border/80 bg-card pl-9 pr-9 shadow-xs [&::-webkit-search-cancel-button]:hidden"
            />
            {query && (
              <button
                type="button"
                onClick={() => setQuery("")}
                aria-label="清空搜索"
                className="absolute right-1.5 top-1/2 flex size-6 -translate-y-1/2 items-center justify-center rounded-full text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <X className="size-3.5" aria-hidden="true" />
              </button>
            )}
          </div>

          <Button
            onClick={openCreate}
            className="h-9 shrink-0 rounded-lg px-3.5 shadow-xs"
          >
            <Plus className="size-4" aria-hidden="true" />
            <span>添加</span>
          </Button>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="outline"
                size="icon"
                aria-label="更多操作"
                title="更多操作"
                className="size-9 shrink-0 rounded-lg border-border/80 bg-card shadow-xs"
              >
                {busyMenuAction
                  ? <Loader2 className="size-4 animate-spin" aria-hidden="true" />
                  : <MoreHorizontal className="size-4" aria-hidden="true" />}
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-44">
              <DropdownMenuItem
                onSelect={refreshAll}
                disabled={refreshingAll || !(feeds && feeds.length > 0)}
              >
                <RefreshCw
                  className={cn(refreshingAll && "animate-spin")}
                  aria-hidden="true"
                />
                {refreshingAll ? "正在抓取全部…" : "立即抓取全部"}
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem onSelect={() => setOpmlOpen(true)}>
                <Upload aria-hidden="true" />
                导入 OPML
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={exportOpml} disabled={exporting}>
                {exporting
                  ? <Loader2 className="animate-spin" aria-hidden="true" />
                  : <Download aria-hidden="true" />}
                {exporting ? "正在导出…" : "导出 OPML"}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>

        {/* 轻量横向可滚动状态胶囊条 + 紧凑分类筛选 */}
        <div className="flex min-w-0 items-center gap-2">
          <div className="relative min-w-0 flex-1">
            <div
              ref={pillStripRef}
              role="group"
              aria-label="按状态筛选"
              className="flex items-center gap-1.5 overflow-x-auto overscroll-x-contain px-0.5 py-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
            >
              {STATUS_FILTERS.map((item) => {
                const count = statusCounts[item.value];
                const active = activeStatus === item.value;
                const isErrorPill = item.value === "error";
                const hasErrors = isErrorPill && count > 0;

                return (
                  <button
                    key={item.value}
                    type="button"
                    aria-pressed={active}
                    onClick={() => setStatus(item.value)}
                    className={cn(
                      "inline-flex h-8 shrink-0 items-center gap-1.5 rounded-full px-3 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                      active
                        ? isErrorPill
                          ? "bg-destructive text-white shadow-xs"
                          : "bg-primary text-primary-foreground shadow-xs"
                        : hasErrors
                        ? "bg-destructive/8 text-destructive ring-1 ring-destructive/20 hover:bg-destructive/14"
                        : "bg-card/80 text-muted-foreground ring-1 ring-border/75 hover:bg-card hover:text-foreground",
                    )}
                  >
                    {hasErrors && !active && (
                      <span
                        className="size-1.5 rounded-full bg-destructive"
                        aria-hidden="true"
                      />
                    )}
                    <span>{item.label}</span>
                    <span
                      className={cn(
                        "tabular-nums",
                        active
                          ? "opacity-90"
                          : hasErrors
                          ? "text-destructive"
                          : "text-muted-foreground",
                      )}
                    >
                      {count}
                    </span>
                  </button>
                );
              })}
            </div>
            {pillScrollHints.left && (
              <span
                aria-hidden="true"
                className="pointer-events-none absolute inset-y-0 left-0 w-5 bg-gradient-to-r from-background to-transparent"
              />
            )}
            {pillScrollHints.right && (
              <span
                aria-hidden="true"
                className="pointer-events-none absolute inset-y-0 right-0 w-5 bg-gradient-to-l from-background to-transparent"
              />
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
                  "h-8 w-auto max-w-[8.5rem] shrink-0 rounded-full px-3 py-1 text-xs shadow-xs sm:max-w-[11rem] [&>span]:truncate [&_svg]:size-3.5",
                  activeCategory !== null
                    ? "border-primary/40 bg-primary/10 font-medium text-primary dark:bg-primary/15"
                    : "border-border/80 bg-card",
                )}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent align="end">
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
      </search>

      {/* 极简订阅源列表卡片 */}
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
              aria-label="加载订阅源"
              className="divide-y divide-border/70"
            >
              {Array.from({ length: 4 }).map((_, index) => (
                <div
                  key={index}
                  className="flex min-h-[60px] items-center justify-between gap-3 px-4 py-3"
                >
                  <div className="flex min-w-0 flex-1 items-start gap-3">
                    <Skeleton className="mt-1.5 size-2.5 rounded-full" />
                    <div className="flex flex-1 flex-col gap-2">
                      <div className="flex items-center gap-2">
                        <Skeleton className="h-4 w-40 max-w-full" />
                        <Skeleton className="h-4 w-12 rounded-md" />
                      </div>
                      <div className="flex items-center gap-2">
                        <Skeleton className="size-5 rounded-md" />
                        <Skeleton className="h-3 w-14" />
                      </div>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <Skeleton className="h-5 w-9 rounded-full" />
                    <Skeleton className="size-8 rounded-md" />
                  </div>
                </div>
              ))}
            </div>
          )
          : visible.length === 0
          ? (
            <EmptyState
              icon={feeds?.length
                ? <Search aria-hidden="true" />
                : <Rss aria-hidden="true" />}
              title={feeds?.length ? "没有匹配的订阅源" : "还没有订阅源"}
              description={feeds?.length
                ? "调整状态、分类或关键词试试。"
                : "添加一个 RSS 或 Atom 地址，即可开始定时抓取与推送。"}
              action={feeds?.length && hasFilters
                ? (
                  <Button variant="outline" size="sm" onClick={resetFilters}>
                    重置筛选
                  </Button>
                )
                : !feeds?.length
                ? (
                  <Button size="sm" onClick={openCreate}>
                    <Plus aria-hidden="true" />
                    添加订阅源
                  </Button>
                )
                : undefined}
            />
          )
          : (
            <ul className="divide-y divide-border/70">
              {visible.map((feed) => (
                <FeedRow
                  key={feed.id}
                  feed={feed}
                  channelsById={channelsById}
                  onSelect={() => setSelectedFeedId(feed.id)}
                  onEdit={() => openEdit(feed)}
                />
              ))}
            </ul>
          )}
      </div>

      <FeedDetailSheet
        feed={selectedFeed}
        open={selectedFeed !== null}
        onOpenChange={(open) => {
          if (!open) setSelectedFeedId(null);
        }}
        onEdit={openEdit}
      />
      <FeedDialog
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        feed={editing}
        categories={categories}
      />
      <OpmlDialog open={opmlOpen} onOpenChange={setOpmlOpen} />
    </section>
  );
}
