import { useMemo, useState } from "react";
import { Download, Loader2, Plus, Search, Upload } from "lucide-react";
import { toast } from "sonner";
import { Button } from "../ui/button.tsx";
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
import { useFeeds } from "../../lib/client.ts";
import type { Feed, FeedStatusFilter } from "../../lib/types.ts";
import { EmptyState } from "./empty-state.tsx";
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
  { value: "all", label: "全部状态" },
  { value: "ok", label: "正常" },
  { value: "error", label: "异常" },
  { value: "disabled", label: "已停用" },
  { value: "unbound", label: "未绑定" },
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
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState<string | null>(null);
  const [localStatus, setLocalStatus] = useState<FeedStatusFilter>("all");
  const [dialogOpen, setDialogOpen] = useState(false);
  const [opmlOpen, setOpmlOpen] = useState(false);
  const [exporting, setExporting] = useState(false);
  const [editing, setEditing] = useState<Feed | null>(null);

  const activeStatus = statusFilter ?? localStatus;
  const setStatus = onStatusFilterChange ?? setLocalStatus;

  const categories = useMemo(
    () => Array.from(new Set(feeds?.map((f) => f.category) ?? [])),
    [feeds],
  );
  const activeCategory = category !== null && categories.includes(category)
    ? category
    : null;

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

  function openCreate() {
    setEditing(null);
    setDialogOpen(true);
  }

  function openEdit(feed: Feed) {
    setEditing(feed);
    setDialogOpen(true);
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
      URL.revokeObjectURL(url);
      toast.success("已导出 OPML 文件");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "导出失败");
    } finally {
      setExporting(false);
    }
  }

  return (
    <section aria-labelledby="feeds-heading" className="flex flex-col gap-4">
      <h2 id="feeds-heading" className="sr-only">
        订阅源
      </h2>
      <div className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <div className="relative w-full sm:w-56">
            <Search
              className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground"
              aria-hidden="true"
            />
            <Input
              value={query}
              onChange={(e) =>
                setQuery(e.target.value)}
              placeholder="搜索名称或地址"
              aria-label="搜索订阅源"
              className="bg-card pl-8"
            />
          </div>
          <div className="grid grid-cols-2 gap-2 sm:flex sm:items-center">
            <Select
              value={activeStatus}
              onValueChange={(value) =>
                setStatus(value as FeedStatusFilter)}
            >
              <SelectTrigger
                aria-label="按状态筛选"
                className="w-full bg-card sm:w-28"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  {STATUS_FILTERS.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
            <Select
              value={activeCategory === null
                ? ALL_CATEGORY
                : encodeCategory(activeCategory)}
              onValueChange={(value) => setCategory(decodeCategory(value))}
              disabled={categories.length === 0}
            >
              <SelectTrigger
                aria-label="按分类筛选"
                className="w-full bg-card sm:w-36 [&>span]:truncate"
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
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            onClick={() => setOpmlOpen(true)}
          >
            <Upload aria-hidden="true" />
            导入 OPML
          </Button>
          <Button
            variant="outline"
            onClick={exportOpml}
            disabled={exporting}
          >
            {exporting
              ? <Loader2 className="animate-spin" aria-hidden="true" />
              : <Download aria-hidden="true" />}
            导出 OPML
          </Button>
          <Button onClick={openCreate}>
            <Plus aria-hidden="true" />
            添加订阅源
          </Button>
        </div>
      </div>

      <div className="overflow-hidden rounded-lg border border-border bg-card">
        <div className="hidden grid-cols-[1fr_9rem_7rem_6rem_auto] items-center gap-4 border-b border-border bg-muted/60 px-4 py-2 text-xs text-muted-foreground md:grid">
          <span>订阅源</span>
          <span>推送渠道</span>
          <span>上次抓取</span>
          <span>启用</span>
          <span className="w-24 text-right">操作</span>
        </div>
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
              className="divide-y divide-border"
            >
              {Array.from({ length: 4 }).map((_, index) => (
                <div
                  key={index}
                  className="grid grid-cols-[1fr_auto] items-center gap-x-4 gap-y-3 px-4 py-3.5 md:grid-cols-[1fr_9rem_7rem_6rem_auto]"
                >
                  <div className="col-span-2 flex items-start gap-3 md:col-span-1">
                    <Skeleton className="mt-1.5 size-2.5 rounded-full" />
                    <div className="flex flex-1 flex-col gap-1.5">
                      <Skeleton className="h-4 w-44 max-w-full" />
                      <Skeleton className="h-3 w-64 max-w-full" />
                    </div>
                  </div>
                  <div className="flex gap-1">
                    <Skeleton className="size-6 rounded" />
                    <Skeleton className="size-6 rounded" />
                  </div>
                  <Skeleton className="hidden h-3 w-14 md:block" />
                  <Skeleton className="hidden h-5 w-9 rounded-full md:block" />
                  <div className="hidden w-24 justify-end gap-1 md:flex">
                    <Skeleton className="size-8 rounded-md" />
                    <Skeleton className="size-8 rounded-md" />
                    <Skeleton className="size-8 rounded-md" />
                  </div>
                </div>
              ))}
            </div>
          )
          : visible.length === 0
          ? (
            <EmptyState
              title={feeds?.length ? "没有匹配的订阅源" : "还没有订阅源"}
              description={feeds?.length
                ? "调整状态、分类或关键词试试。"
                : "添加一个 RSS 或 Atom 地址即可开始抓取。"}
            />
          )
          : (
            <ul className="divide-y divide-border">
              {visible.map((feed) => (
                <FeedRow
                  key={feed.id}
                  feed={feed}
                  onEdit={() => openEdit(feed)}
                />
              ))}
            </ul>
          )}
      </div>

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
