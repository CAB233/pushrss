import { useMemo, useRef, useState } from "react";
import { Search } from "lucide-react";
import { toast } from "sonner";
import { mutate } from "swr";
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
import { Skeleton } from "../ui/skeleton.tsx";
import { api, CHANNEL_META, useChannels, useFeeds } from "../../lib/client.ts";
import type { Feed } from "../../lib/types.ts";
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

export function RoutingMatrix() {
  const { data: feeds = [], isLoading: feedsLoading, error: feedsError } =
    useFeeds();
  const {
    data: channels = [],
    isLoading: channelsLoading,
    error: channelsError,
  } = useChannels();

  const [query, setQuery] = useState("");
  const [category, setCategory] = useState<string | null>(null);
  const pending = useRef(new Set<string>());
  const [busy, setBusy] = useState(false);

  const categories = useMemo(
    () => Array.from(new Set(feeds.map((f) => f.category))),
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
        (!q || f.title.toLowerCase().includes(q) ||
          f.url.toLowerCase().includes(q)),
    );
  }, [feeds, query, activeCategory]);

  async function updateFeedChannels(feed: Feed, channelIds: string[]) {
    if (pending.current.has(feed.id)) return;
    pending.current.add(feed.id);
    setBusy(true);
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
      toast.error(err instanceof Error ? err.message : "更新失败");
    } finally {
      try {
        await mutate("/api/feeds");
      } finally {
        pending.current.delete(feed.id);
        setBusy(pending.current.size > 0);
      }
    }
  }

  async function setBinding(feed: Feed, channelId: string, on: boolean) {
    const channelIds = on
      ? [...feed.channelIds, channelId]
      : feed.channelIds.filter((id) => id !== channelId);
    await updateFeedChannels(feed, channelIds);
  }

  async function setRow(feed: Feed, on: boolean) {
    const channelIds = on ? channels.map((c) => c.id) : [];
    await updateFeedChannels(feed, channelIds);
  }

  async function setColumn(channelId: string, on: boolean) {
    const targets = visibleFeeds.filter((f) =>
      f.channelIds.includes(channelId) !== on
    );
    await Promise.all(targets.map((f) => setBinding(f, channelId, on)));
  }

  if (feedsError || channelsError) {
    return (
      <p role="alert" className="py-10 text-center text-sm text-destructive">
        {(feedsError ?? channelsError).message}
      </p>
    );
  }

  if (feedsLoading || channelsLoading) {
    return (
      <section aria-labelledby="matrix-heading" className="flex flex-col gap-3">
        <h2 id="matrix-heading" className="sr-only">
          路由矩阵
        </h2>
        <div
          role="status"
          aria-label="加载路由矩阵"
          className="overflow-hidden rounded-lg border border-border bg-card"
        >
          <div className="flex items-center justify-between border-b border-border bg-muted/60 px-4 py-3">
            <Skeleton className="h-4 w-28" />
            <div className="flex gap-6">
              <Skeleton className="h-4 w-16" />
              <Skeleton className="h-4 w-16" />
            </div>
          </div>
          <div className="divide-y divide-border">
            {Array.from({ length: 4 }).map((_, index) => (
              <div
                key={index}
                className="flex items-center justify-between px-4 py-3"
              >
                <div className="flex items-center gap-2">
                  <Skeleton className="size-2.5 rounded-full" />
                  <Skeleton className="h-4 w-40" />
                </div>
                <div className="flex gap-14 pr-5">
                  <Skeleton className="size-4 rounded" />
                  <Skeleton className="size-4 rounded" />
                </div>
              </div>
            ))}
          </div>
        </div>
      </section>
    );
  }

  if (feeds.length === 0 || channels.length === 0) {
    return (
      <section aria-labelledby="matrix-heading" className="flex flex-col gap-3">
        <h2 id="matrix-heading" className="sr-only">
          路由矩阵
        </h2>
        <div className="rounded-lg border border-dashed border-border bg-card">
          <EmptyState
            title="路由矩阵需要订阅源和渠道"
            description="添加至少一个订阅源和一个推送渠道后，可以在这里配置它们的推送关系。"
          />
        </div>
      </section>
    );
  }

  return (
    <section aria-labelledby="matrix-heading" className="flex flex-col gap-4">
      <h2 id="matrix-heading" className="sr-only">
        路由矩阵
      </h2>

      <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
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
              placeholder="搜索订阅源"
              aria-label="搜索订阅源"
              className="bg-card pl-8"
            />
          </div>
          <Select
            value={activeCategory === null
              ? ALL_CATEGORY
              : encodeCategory(activeCategory)}
            onValueChange={(value) =>
              setCategory(decodeCategory(value))}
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
        <p className="text-xs text-muted-foreground">
          点击行首订阅源或列首渠道，可整行或整列切换绑定。
        </p>
      </div>

      {visibleFeeds.length === 0
        ? (
          <div className="rounded-lg border border-border bg-card">
            <EmptyState
              title="没有匹配的订阅源"
              description="调整分类或搜索关键词试试。"
            />
          </div>
        )
        : (
          <div className="overflow-x-auto rounded-lg border border-border bg-card">
            <table className="w-full border-collapse text-sm">
              <thead>
                <tr className="border-b border-border bg-muted/60">
                  <th
                    scope="col"
                    className="sticky left-0 z-10 min-w-56 bg-muted px-4 py-3 text-left text-xs font-normal text-muted-foreground"
                  >
                    订阅源 ╲ 渠道
                  </th>
                  {channels.map((c) => {
                    const Icon = CHANNEL_META[c.type].icon;
                    const all = visibleFeeds.every((f) =>
                      f.channelIds.includes(c.id)
                    );
                    return (
                      <th
                        key={c.id}
                        scope="col"
                        className="min-w-28 border-l border-border px-2 py-2 font-normal"
                      >
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => setColumn(c.id, !all)}
                          className={cn(
                            "flex w-full flex-col items-center gap-1 rounded-md px-1.5 py-1 transition-colors hover:bg-background",
                            !c.enabled && "opacity-50",
                          )}
                          title={all ? "整列取消" : "整列全选"}
                        >
                          <Icon
                            className="size-4 text-accent-foreground"
                            aria-hidden="true"
                          />
                          <span className="max-w-24 truncate text-xs">
                            {c.name}
                          </span>
                          <span
                            aria-hidden="true"
                            className="text-[11px] text-muted-foreground"
                          >
                            {all ? "取消全选" : "全选"}
                          </span>
                        </button>
                      </th>
                    );
                  })}
                </tr>
              </thead>
              <tbody>
                {visibleFeeds.map((f) => {
                  const allRow = channels.every((c) =>
                    f.channelIds.includes(c.id)
                  );
                  return (
                    <tr
                      key={f.id}
                      className="border-b border-border last:border-b-0 hover:bg-accent/40"
                    >
                      <th
                        scope="row"
                        className="sticky left-0 z-10 bg-card px-2.5 py-1.5 text-left font-normal"
                      >
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => setRow(f, !allRow)}
                          title={allRow ? "整行取消" : "整行全选"}
                          className="group flex w-full items-center justify-between gap-2 rounded-md px-1.5 py-1 text-left transition-colors hover:bg-muted"
                        >
                          <span className="flex min-w-0 items-center gap-2">
                            <StatusDot status={f.status} />
                            <span
                              className={cn(
                                "max-w-44 truncate",
                                !f.enabled &&
                                  "text-muted-foreground line-through",
                              )}
                            >
                              {f.title}
                            </span>
                          </span>
                          <span
                            aria-hidden="true"
                            className="shrink-0 text-[11px] text-muted-foreground opacity-60 group-hover:opacity-100"
                          >
                            {allRow ? "取消" : "全选"}
                          </span>
                        </button>
                      </th>
                      {channels.map((c) => {
                        const on = f.channelIds.includes(c.id);
                        return (
                          <td
                            key={c.id}
                            className={cn(
                              "border-l border-border text-center",
                              on && "bg-accent/70",
                            )}
                          >
                            <label className="flex h-11 cursor-pointer items-center justify-center">
                              <Checkbox
                                disabled={busy}
                                checked={on}
                                onCheckedChange={(v) =>
                                  setBinding(f, c.id, v === true)}
                                aria-label={`${f.title} → ${c.name}`}
                              />
                            </label>
                          </td>
                        );
                      })}
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
    </section>
  );
}
