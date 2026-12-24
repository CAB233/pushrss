import { useEffect, useRef, useState } from "react";
import {
  CheckCircle2,
  ChevronDown,
  Loader2,
  Search,
  SlidersHorizontal,
} from "lucide-react";
import { toast } from "sonner";
import { mutate } from "swr";
import { Badge } from "../ui/badge.tsx";
import { Button } from "../ui/button.tsx";
import { Checkbox } from "../ui/checkbox.tsx";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "../ui/dialog.tsx";
import { Input } from "../ui/input.tsx";
import { Label } from "../ui/label.tsx";
import { CategoryInput } from "./category-input.tsx";
import {
  api,
  CHANNEL_META,
  parseKeywords,
  useChannels,
} from "../../lib/client.ts";
import type { Feed } from "../../lib/types.ts";
import { cn } from "../../lib/utils.ts";

interface PreviewResult {
  title: string;
  itemCount: number;
  items: { title: string }[];
}

interface FeedDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  feed?: Feed | null;
  categories: readonly string[];
}

export function FeedDialog({
  open,
  onOpenChange,
  feed,
  categories,
}: FeedDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        {open && (
          <FeedForm
            key={feed?.id ?? "new"}
            feed={feed ?? null}
            categories={categories}
            onDone={() => onOpenChange(false)}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function FeedForm({
  feed,
  onDone,
  categories,
}: {
  feed: Feed | null;
  onDone: () => void;
  categories: readonly string[];
}) {
  const isEdit = Boolean(feed);
  const { data: channels = [] } = useChannels();
  const [url, setUrl] = useState(feed?.url ?? "");
  const [title, setTitle] = useState(feed?.title ?? "");
  const [category, setCategory] = useState(feed?.category ?? "");
  const [keywords, setKeywords] = useState(feed?.keywords.join("，") ?? "");
  const [excludeKeywords, setExcludeKeywords] = useState(
    feed?.excludeKeywords.join("，") ?? "",
  );
  const [notificationLimit, setNotificationLimit] = useState(
    String(feed?.notificationLimit ?? 10),
  );
  const [intervalMinutes, setIntervalMinutes] = useState(
    feed?.customInterval ? String(feed.intervalMinutes) : "",
  );
  const [channelIds, setChannelIds] = useState<string[]>(
    feed?.channelIds ?? [],
  );
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [preview, setPreview] = useState<PreviewResult | null>(null);
  const [checking, setChecking] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [invalidField, setInvalidField] = useState<
    "limit" | "interval" | null
  >(null);
  const limitInputRef = useRef<HTMLInputElement>(null);
  const intervalInputRef = useRef<HTMLInputElement>(null);
  const focusPendingRef = useRef<"limit" | "interval" | null>(null);

  useEffect(() => {
    if (!advancedOpen || !focusPendingRef.current) return;
    const target = focusPendingRef.current === "limit"
      ? limitInputRef.current
      : intervalInputRef.current;
    focusPendingRef.current = null;
    target?.focus();
  }, [advancedOpen, invalidField]);

  const configuredAdvancedCount = [
    parseKeywords(keywords).length > 0,
    parseKeywords(excludeKeywords).length > 0,
    notificationLimit.trim() !== "" && Number(notificationLimit) !== 10,
    intervalMinutes.trim() !== "",
  ].filter(Boolean).length;

  async function checkUrl() {
    if (!url.trim()) return;
    setChecking(true);
    setError(null);
    setPreview(null);
    try {
      const result = await api<PreviewResult>("/api/feeds/preview", {
        method: "POST",
        body: { url },
      });
      setPreview(result);
      if (!title) setTitle(result.title);
    } catch (err) {
      setError(err instanceof Error ? err.message : "检测失败");
    } finally {
      setChecking(false);
    }
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const limitNum = Number(notificationLimit);
    if (
      !Number.isInteger(limitNum) || limitNum < 1 || limitNum > 10
    ) {
      setInvalidField("limit");
      focusPendingRef.current = "limit";
      setAdvancedOpen(true);
      setError("推送数量上限需为 1–10 的整数。");
      if (advancedOpen) {
        focusPendingRef.current = null;
        limitInputRef.current?.focus();
      }
      return;
    }
    const trimmedInterval = intervalMinutes.trim();
    if (trimmedInterval) {
      const intervalNum = Number(trimmedInterval);
      if (
        !Number.isInteger(intervalNum) || intervalNum < 1 ||
        intervalNum > 10080
      ) {
        setInvalidField("interval");
        focusPendingRef.current = "interval";
        setAdvancedOpen(true);
        setError("抓取周期需为 1–10080 分钟的整数。");
        if (advancedOpen) {
          focusPendingRef.current = null;
          intervalInputRef.current?.focus();
        }
        return;
      }
    }

    setInvalidField(null);
    setSaving(true);
    setError(null);
    const intervalField = trimmedInterval
      ? { intervalMinutes: Number(trimmedInterval) }
      : isEdit
      ? { intervalMinutes: null }
      : {};
    const body = {
      url: url.trim(),
      title,
      category,
      keywords: parseKeywords(keywords),
      excludeKeywords: parseKeywords(excludeKeywords),
      notificationLimit: limitNum,
      channelIds,
      ...intervalField,
    };
    try {
      if (feed) {
        await api(`/api/feeds/${feed.id}`, { method: "PATCH", body });
        toast.success("订阅源已更新");
      } else {
        const created = await api<Feed>("/api/feeds", {
          method: "POST",
          body,
        });
        if (created.status === "error") {
          toast.warning("已添加，但首次抓取失败", {
            description: created.lastError ?? undefined,
          });
        } else {
          toast.success("订阅源已添加", {
            description:
              `已建立基线，共 ${created.itemCount} 条，后续新内容将自动推送`,
          });
        }
      }
      await mutate("/api/feeds");
      onDone();
    } catch (err) {
      setError(err instanceof Error ? err.message : "保存失败");
    } finally {
      setSaving(false);
    }
  }

  function toggleChannel(id: string, checked: boolean) {
    setChannelIds((prev) =>
      checked ? [...prev, id] : prev.filter((c) => c !== id)
    );
  }

  return (
    <form onSubmit={handleSubmit} className="flex flex-col gap-5">
      <DialogHeader>
        <DialogTitle>{isEdit ? "编辑订阅源" : "添加订阅源"}</DialogTitle>
        <DialogDescription>
          支持 RSS 2.0、RSS 1.0 (RDF) 与 Atom 格式。
        </DialogDescription>
      </DialogHeader>

      {/* 基础设置 */}
      <div className="flex flex-col gap-4">
        <div className="flex flex-col gap-2">
          <Label htmlFor="feed-url">订阅地址</Label>
          <div className="flex gap-2">
            <Input
              id="feed-url"
              type="url"
              inputMode="url"
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              required
              value={url}
              onChange={(e) => {
                setUrl(e.target.value);
                setPreview(null);
              }}
              placeholder="https://example.com/feed.xml"
              className="bg-background font-mono"
            />
            <Button
              type="button"
              variant="outline"
              onClick={checkUrl}
              disabled={checking || !url.trim()}
              className="shrink-0"
            >
              {checking
                ? <Loader2 className="animate-spin" aria-hidden="true" />
                : <Search aria-hidden="true" />}
              检测
            </Button>
          </div>
          {preview && (
            <div className="flex flex-col gap-1 rounded-lg border border-emerald-600/20 bg-emerald-500/8 px-3 py-2.5 text-sm text-foreground dark:border-emerald-500/25 dark:bg-emerald-500/12">
              <p className="flex items-center gap-1.5 font-medium tabular-nums">
                <CheckCircle2
                  className="size-4 shrink-0 text-emerald-600 dark:text-emerald-500"
                  aria-hidden="true"
                />
                <span className="truncate">
                  {preview.title || "未命名订阅"}，共 {preview.itemCount} 条
                </span>
              </p>
              {preview.items[0] && (
                <p className="truncate text-xs text-muted-foreground">
                  最新：{preview.items[0].title}
                </p>
              )}
            </div>
          )}
        </div>

        <div className="grid gap-4 sm:grid-cols-2">
          <div className="flex flex-col gap-2">
            <Label htmlFor="feed-title">名称</Label>
            <Input
              id="feed-title"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="留空则使用订阅标题"
              required={isEdit}
              className="bg-background"
            />
          </div>
          <div className="flex flex-col gap-2">
            <Label htmlFor="feed-category">分类</Label>
            <CategoryInput
              id="feed-category"
              value={category}
              onChange={setCategory}
              categories={categories}
            />
          </div>
        </div>

        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1.5 text-sm font-medium">推送到</legend>
          {channels.length === 0
            ? (
              <p className="rounded-lg border border-dashed border-border/80 bg-muted/30 px-3.5 py-3 text-sm text-muted-foreground">
                还没有推送渠道，可先保存，稍后在「推送渠道」中添加。
              </p>
            )
            : (
              <div className="grid gap-2 sm:grid-cols-2">
                {channels.map((c) => {
                  const Icon = CHANNEL_META[c.type].icon;
                  return (
                    <Label
                      key={c.id}
                      className="flex cursor-pointer items-center gap-2.5 rounded-lg border border-border/80 bg-background px-3 py-2.5 font-normal transition-colors hover:bg-muted/40 has-[[data-state=checked]]:border-primary/60 has-[[data-state=checked]]:bg-primary/5"
                    >
                      <Checkbox
                        checked={channelIds.includes(c.id)}
                        onCheckedChange={(v) => toggleChannel(c.id, v === true)}
                      />
                      <Icon
                        className="size-4 shrink-0 text-muted-foreground"
                        aria-hidden="true"
                      />
                      <span className="truncate">{c.name}</span>
                    </Label>
                  );
                })}
              </div>
            )}
        </fieldset>
      </div>

      {/* 高级过滤与调度（默认折叠） */}
      <div className="overflow-hidden rounded-xl border border-border/80 bg-muted/25">
        <button
          type="button"
          onClick={() => setAdvancedOpen((v) => !v)}
          aria-expanded={advancedOpen}
          aria-controls="feed-advanced-settings"
          className="flex w-full items-center justify-between gap-2 px-3.5 py-3 text-left text-sm font-medium text-foreground transition-colors hover:bg-muted/45 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
        >
          <span className="flex min-w-0 items-center gap-2">
            <SlidersHorizontal
              className="size-4 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
            <span>高级过滤与调度</span>
            {configuredAdvancedCount > 0 && (
              <Badge
                variant="secondary"
                className="rounded-full bg-primary/10 px-2 py-0 text-[0.6875rem] font-medium tabular-nums text-primary"
              >
                已配置 {configuredAdvancedCount} 项
              </Badge>
            )}
          </span>
          <ChevronDown
            className={cn(
              "size-4 shrink-0 text-muted-foreground transition-transform duration-200",
              advancedOpen && "rotate-180",
            )}
            aria-hidden="true"
          />
        </button>

        {advancedOpen && (
          <div
            id="feed-advanced-settings"
            className="flex flex-col gap-4 border-t border-border/70 px-3.5 py-4"
          >
            <div className="flex flex-col gap-2">
              <Label htmlFor="feed-keywords">关键词过滤</Label>
              <Input
                id="feed-keywords"
                aria-describedby="feed-keywords-help"
                value={keywords}
                onChange={(e) => setKeywords(e.target.value)}
                placeholder="用逗号分隔，留空则推送全部"
                className="bg-background"
              />
              <p
                id="feed-keywords-help"
                className="text-xs text-muted-foreground text-pretty"
              >
                仅当标题或摘要包含任一关键词时才推送。
              </p>
            </div>

            <div className="flex flex-col gap-2">
              <Label htmlFor="feed-exclude-keywords">排除关键词</Label>
              <Input
                id="feed-exclude-keywords"
                aria-describedby="feed-exclude-keywords-help"
                value={excludeKeywords}
                onChange={(e) => setExcludeKeywords(e.target.value)}
                placeholder="用逗号分隔，命中任一词则不推送"
                className="bg-background"
              />
              <p
                id="feed-exclude-keywords-help"
                className="text-xs text-muted-foreground text-pretty"
              >
                标题或摘要包含任一排除词时跳过推送。
              </p>
            </div>

            <div className="grid gap-4 sm:grid-cols-2">
              <div className="flex flex-col gap-2">
                <Label htmlFor="feed-notification-limit">推送数量上限</Label>
                <Input
                  ref={limitInputRef}
                  id="feed-notification-limit"
                  type="number"
                  inputMode="numeric"
                  min={1}
                  max={10}
                  step={1}
                  required
                  aria-invalid={invalidField === "limit" || undefined}
                  aria-describedby={invalidField === "limit" && error
                    ? "feed-form-error"
                    : undefined}
                  value={notificationLimit}
                  onChange={(e) => {
                    setNotificationLimit(e.target.value);
                    if (invalidField === "limit") setInvalidField(null);
                  }}
                  className="bg-background tabular-nums"
                />
              </div>
              <div className="flex flex-col gap-2">
                <Label htmlFor="feed-interval-minutes">抓取周期（分钟）</Label>
                <Input
                  ref={intervalInputRef}
                  id="feed-interval-minutes"
                  type="number"
                  inputMode="numeric"
                  min={1}
                  max={10080}
                  step={1}
                  aria-invalid={invalidField === "interval" || undefined}
                  aria-describedby={invalidField === "interval" && error
                    ? "feed-form-error"
                    : undefined}
                  value={intervalMinutes}
                  onChange={(e) => {
                    setIntervalMinutes(e.target.value);
                    if (invalidField === "interval") setInvalidField(null);
                  }}
                  placeholder="留空使用默认周期"
                  className="bg-background tabular-nums"
                />
              </div>
            </div>
          </div>
        )}
      </div>

      {error && (
        <p
          id="feed-form-error"
          role="alert"
          className="rounded-lg bg-destructive/10 px-3 py-2 text-sm text-destructive"
        >
          {error}
        </p>
      )}

      <DialogFooter>
        <Button type="button" variant="outline" onClick={onDone}>
          取消
        </Button>
        <Button type="submit" disabled={saving}>
          {saving && <Loader2 className="animate-spin" aria-hidden="true" />}
          {isEdit ? "保存" : "添加并抓取"}
        </Button>
      </DialogFooter>
    </form>
  );
}
