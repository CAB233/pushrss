import { useEffect, useRef, useState } from "react";
import {
  AlertCircle,
  Check,
  Clock,
  Copy,
  ExternalLink,
  Pencil,
  RefreshCw,
} from "lucide-react";
import { toast } from "sonner";
import { mutate } from "swr";
import { Badge } from "../ui/badge.tsx";
import { Button } from "../ui/button.tsx";
import {
  Sheet,
  SheetBody,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "../ui/sheet.tsx";
import { safeLink } from "../../api.ts";
import {
  api,
  boostPolling,
  CHANNEL_META,
  formatDateTime,
  relativeTime,
  useChannels,
} from "../../lib/client.ts";
import type { Feed, RefreshResult } from "../../lib/types.ts";
import { cn } from "../../lib/utils.ts";
import { StatusDot } from "./status-dot.tsx";

interface FeedDetailSheetProps {
  feed: Feed | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onEdit: (feed: Feed) => void;
}

function statusBadgeInfo(feed: Feed): { label: string; className: string } {
  if (!feed.enabled) {
    return {
      label: "已停用",
      className: "bg-muted text-muted-foreground",
    };
  }
  switch (feed.status) {
    case "ok":
      return {
        label: "正常",
        className:
          "bg-emerald-500/12 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-400",
      };
    case "error":
      return {
        label: "异常",
        className: "bg-destructive/12 text-destructive",
      };
    case "pending":
      return {
        label: "待抓取",
        className: "bg-muted text-muted-foreground",
      };
  }
}

export function FeedDetailSheet({
  feed,
  open,
  onOpenChange,
  onEdit,
}: FeedDetailSheetProps) {
  const { data: channels = [] } = useChannels();
  const [refreshing, setRefreshing] = useState(false);
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    setCopied(false);
    if (copyTimerRef.current !== null) {
      clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
    return () => {
      if (copyTimerRef.current !== null) {
        clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
    };
  }, [feed?.id, open]);

  const bound = feed
    ? channels.filter((c) => feed.channelIds.includes(c.id))
    : [];
  const siteLink = feed ? safeLink(feed.siteUrl) : undefined;
  const statusInfo = feed ? statusBadgeInfo(feed) : null;

  async function copyUrl() {
    if (!feed) return;
    try {
      await navigator.clipboard.writeText(feed.url);
      setCopied(true);
      toast.success("已复制订阅地址");
      if (copyTimerRef.current !== null) {
        clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = setTimeout(() => {
        copyTimerRef.current = null;
        setCopied(false);
      }, 1800);
    } catch {
      toast.error("复制失败，请手动选中复制");
    }
  }

  async function refresh() {
    if (!feed || !feed.enabled) return;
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

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="responsive">
        {feed && (
          <>
            <SheetHeader>
              <div className="flex items-start gap-2.5">
                <StatusDot
                  status={feed.status}
                  disabled={!feed.enabled}
                  decorative
                  className="mt-1.5"
                />
                <div className="min-w-0 flex-1 space-y-2">
                  <SheetTitle className="break-words text-base font-semibold leading-snug text-balance">
                    {feed.title}
                  </SheetTitle>
                  <SheetDescription asChild>
                    <div className="flex flex-wrap items-center gap-2 text-xs">
                      {statusInfo && (
                        <Badge
                          variant="secondary"
                          className={cn("font-medium", statusInfo.className)}
                        >
                          {statusInfo.label}
                        </Badge>
                      )}
                      {feed.category && (
                        <Badge variant="outline" className="font-normal">
                          {feed.category}
                        </Badge>
                      )}
                      <span className="inline-flex items-center gap-1 tabular-nums text-muted-foreground">
                        <Clock className="size-3" aria-hidden="true" />
                        {feed.lastFetchedAt
                          ? (
                            <time
                              dateTime={feed.lastFetchedAt}
                              title={formatDateTime(feed.lastFetchedAt)}
                            >
                              {relativeTime(feed.lastFetchedAt)}
                            </time>
                          )
                          : "从未"}
                      </span>
                    </div>
                  </SheetDescription>
                </div>
              </div>
            </SheetHeader>

            <SheetBody className="space-y-5">
              {feed.status === "error" && feed.lastError && (
                <div
                  role="alert"
                  className="flex items-start gap-2.5 rounded-xl border border-destructive/25 bg-destructive/8 px-3.5 py-3 text-xs text-destructive"
                >
                  <AlertCircle
                    className="mt-0.5 size-4 shrink-0"
                    aria-hidden="true"
                  />
                  <div className="min-w-0 space-y-0.5">
                    <p className="font-medium">最近抓取异常</p>
                    <p className="break-words leading-relaxed opacity-90">
                      {feed.lastError}
                    </p>
                  </div>
                </div>
              )}

              {/* 订阅地址与站点链接 */}
              <section className="space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <h3 className="text-xs font-medium text-muted-foreground">
                    订阅地址
                  </h3>
                  {siteLink && (
                    <a
                      href={siteLink}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground transition-colors hover:text-primary"
                    >
                      打开站点
                      <ExternalLink className="size-3" aria-hidden="true" />
                    </a>
                  )}
                </div>
                <div className="flex items-start gap-2 rounded-xl border border-border/80 bg-muted/35 px-3 py-2.5">
                  <code className="min-w-0 flex-1 break-all font-mono text-xs leading-relaxed text-foreground/90">
                    {feed.url}
                  </code>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    onClick={copyUrl}
                    aria-label="复制订阅地址"
                    title="复制订阅地址"
                    className="shrink-0 text-muted-foreground hover:text-foreground"
                  >
                    {copied
                      ? (
                        <Check
                          className="text-emerald-600 dark:text-emerald-500"
                          aria-hidden="true"
                        />
                      )
                      : <Copy aria-hidden="true" />}
                  </Button>
                </div>
              </section>

              {/* 已绑定渠道 */}
              <section className="space-y-2">
                <h3 className="text-xs font-medium text-muted-foreground">
                  推送渠道
                </h3>
                {bound.length === 0
                  ? (
                    <p className="rounded-xl border border-dashed border-border/80 bg-muted/20 px-3.5 py-2.5 text-xs text-muted-foreground">
                      暂未绑定推送渠道，点击下方「编辑」或在「推送渠道」中绑定。
                    </p>
                  )
                  : (
                    <div className="flex flex-wrap gap-1.5">
                      {bound.map((c) => {
                        const Icon = CHANNEL_META[c.type].icon;
                        return (
                          <span
                            key={c.id}
                            className={cn(
                              "inline-flex items-center gap-1.5 rounded-full border border-border/80 bg-background px-2.5 py-1 text-xs text-foreground",
                              !c.enabled && "opacity-50",
                            )}
                          >
                            <Icon
                              className="size-3.5 text-muted-foreground"
                              aria-hidden="true"
                            />
                            <span className="truncate">{c.name}</span>
                            {!c.enabled && (
                              <span className="text-[0.6875rem] text-muted-foreground">
                                已停用
                              </span>
                            )}
                          </span>
                        );
                      })}
                    </div>
                  )}
              </section>

              {/* 过滤规则与调度 */}
              <section className="space-y-2">
                <h3 className="text-xs font-medium text-muted-foreground">
                  过滤与调度
                </h3>
                <dl className="divide-y divide-border/60 rounded-xl border border-border/80 bg-muted/25 text-xs">
                  <div className="grid grid-cols-2 divide-x divide-border/60">
                    <div className="space-y-1 px-3.5 py-2.5">
                      <dt className="text-muted-foreground">抓取周期</dt>
                      <dd className="flex items-center gap-1.5 font-medium tabular-nums text-foreground">
                        <span>每 {feed.intervalMinutes} 分钟</span>
                        {feed.customInterval && (
                          <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[0.625rem] font-medium text-primary">
                            自定义
                          </span>
                        )}
                      </dd>
                    </div>
                    <div className="space-y-1 px-3.5 py-2.5">
                      <dt className="text-muted-foreground">每次推送上限</dt>
                      <dd className="font-medium tabular-nums text-foreground">
                        最多 {feed.notificationLimit} 条
                      </dd>
                    </div>
                  </div>
                  <div className="space-y-1.5 px-3.5 py-2.5">
                    <dt className="text-muted-foreground">关键词过滤</dt>
                    <dd>
                      {feed.keywords.length === 0
                        ? (
                          <span className="text-muted-foreground">
                            推送全部内容
                          </span>
                        )
                        : (
                          <div className="flex flex-wrap gap-1.5">
                            {feed.keywords.map((kw) => (
                              <span
                                key={kw}
                                className="rounded-md bg-background px-2 py-0.5 text-xs text-foreground ring-1 ring-border/70"
                              >
                                {kw}
                              </span>
                            ))}
                          </div>
                        )}
                    </dd>
                  </div>
                  <div className="space-y-1.5 px-3.5 py-2.5">
                    <dt className="text-muted-foreground">排除关键词</dt>
                    <dd>
                      {feed.excludeKeywords.length === 0
                        ? <span className="text-muted-foreground">无</span>
                        : (
                          <div className="flex flex-wrap gap-1.5">
                            {feed.excludeKeywords.map((kw) => (
                              <span
                                key={kw}
                                className="rounded-md bg-destructive/8 px-2 py-0.5 text-xs text-destructive ring-1 ring-destructive/20"
                              >
                                {kw}
                              </span>
                            ))}
                          </div>
                        )}
                    </dd>
                  </div>
                </dl>
              </section>

              {/* 最新文章 */}
              <section className="space-y-2">
                <div className="flex items-baseline justify-between gap-2">
                  <h3 className="text-xs font-medium text-muted-foreground">
                    最新文章
                  </h3>
                  <span className="text-xs tabular-nums text-muted-foreground">
                    共 {feed.itemCount} 条
                    {feed.latestItems.length > 0 &&
                        feed.latestItems.length < feed.itemCount
                      ? `，显示最新 ${feed.latestItems.length} 条`
                      : ""}
                  </span>
                </div>

                {feed.latestItems.length === 0
                  ? (
                    <p className="rounded-xl border border-dashed border-border/80 bg-muted/20 px-3.5 py-6 text-center text-xs text-muted-foreground">
                      暂无文章记录，点击下方「立即抓取」获取最新内容。
                    </p>
                  )
                  : (
                    <ol className="divide-y divide-border/60 rounded-xl border border-border/80 bg-background/60">
                      {feed.latestItems.map((item) => {
                        const link = safeLink(item.link);
                        const summary = item.summary.trim();
                        return (
                          <li key={item.id} className="px-3.5 py-3">
                            <div className="flex items-start justify-between gap-3">
                              {link
                                ? (
                                  <a
                                    href={link}
                                    target="_blank"
                                    rel="noopener noreferrer"
                                    className="group inline-flex min-w-0 items-start gap-1.5 text-sm font-medium leading-snug text-foreground transition-colors hover:text-primary"
                                  >
                                    <span className="break-words">
                                      {item.title}
                                    </span>
                                    <ExternalLink
                                      className="mt-1 size-3 shrink-0 text-muted-foreground opacity-60 transition-opacity group-hover:text-primary group-hover:opacity-100"
                                      aria-hidden="true"
                                    />
                                  </a>
                                )
                                : (
                                  <span className="min-w-0 break-words text-sm font-medium leading-snug text-foreground">
                                    {item.title}
                                  </span>
                                )}
                              {item.publishedAt && (
                                <time
                                  dateTime={item.publishedAt}
                                  title={formatDateTime(item.publishedAt)}
                                  className="shrink-0 pt-0.5 text-[0.6875rem] tabular-nums text-muted-foreground"
                                >
                                  {relativeTime(item.publishedAt)}
                                </time>
                              )}
                            </div>
                            {summary && (
                              <p className="mt-1 line-clamp-2 text-xs leading-relaxed text-muted-foreground text-pretty">
                                {summary}
                              </p>
                            )}
                          </li>
                        );
                      })}
                    </ol>
                  )}
              </section>
            </SheetBody>

            <SheetFooter className="flex-row items-center justify-end gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  onOpenChange(false);
                  onEdit(feed);
                }}
              >
                <Pencil aria-hidden="true" />
                编辑
              </Button>
              <Button
                type="button"
                onClick={refresh}
                disabled={refreshing || !feed.enabled}
                title={!feed.enabled ? "订阅源已停用" : "立即抓取"}
              >
                <RefreshCw
                  className={cn(refreshing && "animate-spin")}
                  aria-hidden="true"
                />
                {refreshing ? "正在抓取…" : "立即抓取"}
              </Button>
            </SheetFooter>
          </>
        )}
      </SheetContent>
    </Sheet>
  );
}
