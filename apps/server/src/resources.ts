import { Hono } from "hono";
import type { ApiServices } from "./app.ts";
import { DEFAULT_FETCH_INTERVAL_SECONDS } from "../../../packages/shared/scheduling.ts";
import {
  ApiError,
  body,
  boolean,
  feedUrl,
  invalid,
  required,
  string,
} from "./validation.ts";
import type {
  Channel,
  ChannelStats,
  Feed,
  FeedDetails,
} from "../../../packages/db/repositories.ts";
import {
  CHANNEL_TYPES,
  type ChannelType,
  publicUrl,
  validateConfig,
} from "../../../packages/notifier/mod.ts";
import {
  fetchFeed,
  fetchPublicFeed,
  readBody,
} from "../../../packages/core/fetch-feed.ts";
import { parseFeed } from "../../../packages/core/feed.ts";
import { exportOpml, parseOpml } from "../../../packages/core/opml.ts";
import {
  retryDelivery,
  testChannel,
} from "../../../packages/core/notifications.ts";

const OPML_MAX_BODY_BYTES = 512 * 1024;
const iso = (time: number | null) =>
  time === null ? null : new Date(time).toISOString();
async function all<T>(
  list: (limit: number, offset: number) => Promise<T[]>,
): Promise<T[]> {
  const rows: T[] = [];
  for (let offset = 0;; offset += 500) {
    const page = await list(500, offset);
    rows.push(...page);
    if (page.length < 500) return rows;
  }
}
function isUniqueError(error: unknown): boolean {
  let cause: unknown = error;
  for (let i = 0; i < 4 && cause instanceof Error; i++, cause = cause.cause) {
    if (/UNIQUE constraint failed/.test(cause.message)) return true;
  }
  return false;
}
function checkedUrl(value: unknown): string {
  const url = feedUrl(value);
  try {
    return publicUrl(url);
  } catch (cause) {
    throw new ApiError(
      400,
      "INVALID_URL",
      cause instanceof Error ? cause.message : "订阅地址无效",
    );
  }
}
function keywords(value: unknown): string[] {
  if (
    !Array.isArray(value) || value.length > 50 ||
    value.some((v) => typeof v !== "string" || v.length > 200)
  ) invalid();
  return [...new Set((value as string[]).map((v) => v.trim()).filter(Boolean))];
}
function notificationLimit(value: unknown): number {
  if (
    typeof value !== "number" || !Number.isInteger(value) || value < 1 ||
    value > 10
  ) {
    throw new ApiError(400, "INVALID_INPUT", "推送数量上限须为 1–10 的整数");
  }
  return value;
}
function intervalMinutes(value: unknown): number | null {
  if (value === null) return null;
  if (
    typeof value !== "number" || !Number.isInteger(value) || value < 1 ||
    value > 10080
  ) {
    throw new ApiError(400, "INVALID_INPUT", "抓取周期须为 1–10080 的整数分钟");
  }
  return value;
}
function title(value: unknown) {
  return typeof value === "string" && value.length <= 500
    ? value.trim()
    : invalid();
}
function telegramThreadId(
  value: unknown,
  fallback: number | undefined,
): number | undefined {
  if (value === undefined) return fallback;
  if (value === null) return undefined;
  if (typeof value === "number" && Number.isSafeInteger(value) && value > 0) {
    return value;
  }
  invalid();
}
function telegramParseMode(
  value: unknown,
  fallback: "HTML" | "MarkdownV2" | undefined,
): "HTML" | "MarkdownV2" | undefined {
  if (value === undefined) return fallback;
  if (value === null) return undefined;
  if (value === "HTML" || value === "MarkdownV2") return value;
  invalid();
}
function channelConfig(
  type: ChannelType,
  value: Record<string, unknown>,
  previous?: ReturnType<typeof validateConfig>,
) {
  const target = value.target === undefined
    ? previous && ("chatId" in previous ? previous.chatId : previous.sendKey)
    : string(value.target, 4096);
  if (type === "serverchan") {
    try {
      return validateConfig(type, { sendKey: target });
    } catch {
      invalid();
    }
  }
  const prevTelegram = previous && "botToken" in previous
    ? previous
    : undefined;
  const token = value.token === undefined
    ? prevTelegram?.botToken
    : string(value.token, 2048);
  const threadId = telegramThreadId(value.threadId, prevTelegram?.threadId);
  const parseMode = telegramParseMode(value.parseMode, prevTelegram?.parseMode);
  const disablePreview = value.disablePreview === undefined
    ? (prevTelegram?.disablePreview ?? false)
    : boolean(value.disablePreview);
  try {
    return validateConfig(type, {
      botToken: token,
      chatId: target,
      threadId,
      parseMode,
      disablePreview,
    });
  } catch {
    invalid();
  }
}
/** 管理界面资源与表单接口，复用两种运行平台的持久化仓储和队列。 */
export function createResourceApp(services: ApiServices) {
  const app = new Hono();
  const r = services.repositories, now = services.now ?? Date.now;
  const fetchIntervalSeconds = services.fetchIntervalSeconds ??
    DEFAULT_FETCH_INTERVAL_SECONDS;
  async function publicFeed(feed: Feed, details?: FeedDetails) {
    const [bindings, items, count] = details
      ? [
        details.channelIds.map((channelId) => ({ channelId })),
        details.latestItems,
        details.itemCount,
      ]
      : await Promise.all([
        all((limit, offset) => r.subscriptions.list(feed.id, limit, offset)),
        r.items.list(feed.id, 5),
        r.items.countForFeed(feed.id),
      ]);
    return {
      id: feed.id,
      title: feed.title || "未命名订阅",
      url: feed.url,
      siteUrl: feed.siteUrl,
      category: feed.category,
      enabled: feed.enabled,
      keywords: feed.keywords,
      excludeKeywords: feed.excludeKeywords,
      notificationLimit: feed.notificationLimit,
      intervalMinutes: Math.max(1, Math.round(feed.intervalSeconds / 60)),
      customInterval: feed.customInterval,
      channelIds: bindings.map((b) => b.channelId),
      status: feed.lastError
        ? "error"
        : feed.lastFetchedAt === null
        ? "pending"
        : "ok",
      lastError: feed.lastError,
      lastFetchedAt: iso(feed.lastFetchedAt),
      itemCount: count,
      latestItems: items.map((item) => ({
        id: item.id,
        title: item.title,
        link: item.link ?? "",
        summary: (item.summary ?? item.content ?? "").replace(/<[^>]*>/g, " ")
          .slice(0, 280),
        publishedAt: iso(item.publishedAt),
      })),
      createdAt: iso(feed.createdAt),
    };
  }
  async function publicChannel(channel: Channel, details?: ChannelStats) {
    let targetPreview = "凭据待恢复";
    let telegramOptions:
      | {
        threadId: number | null;
        parseMode: "HTML" | "MarkdownV2" | null;
        disablePreview: boolean;
      }
      | undefined;
    try {
      const config = validateConfig(
        channel.type,
        JSON.parse(
          await services.secrets.decrypt(channel.encryptedConfig, channel.id),
        ),
      );
      if ("chatId" in config) {
        targetPreview = config.chatId;
        telegramOptions = {
          threadId: config.threadId ?? null,
          parseMode: config.parseMode ?? null,
          disablePreview: config.disablePreview ?? false,
        };
      } else {
        targetPreview = "SendKey ••••";
      }
    } catch { /* 密钥恢复后可正常使用原配置 */ }
    const stats = details ?? await r.channels.stats(channel.id);
    return {
      id: channel.id,
      name: channel.name,
      type: channel.type,
      targetPreview,
      hasToken: true,
      enabled: channel.enabled,
      ...(channel.type === "telegram"
        ? (telegramOptions ?? {
          threadId: null,
          parseMode: null,
          disablePreview: false,
        })
        : {}),
      ...stats,
      lastDeliveryAt: iso(stats.lastDeliveryAt),
      createdAt: iso(channel.createdAt),
    };
  }
  async function validChannels(value: unknown): Promise<string[]> {
    if (
      !Array.isArray(value) || value.length > 500 ||
      value.some((id) => typeof id !== "string")
    ) invalid();
    const ids = [...new Set(value as string[])];
    for (const id of ids) required(await r.channels.get(id));
    return ids;
  }
  async function bindings(feedId: string, ids: string[]) {
    const current = await all((limit, offset) =>
      r.subscriptions.list(feedId, limit, offset)
    );
    for (const id of ids) {
      await r.subscriptions.add({ feedId, channelId: id });
    }
    for (const row of current) {
      if (!ids.includes(row.channelId)) {
        await r.subscriptions.remove(feedId, row.channelId);
      }
    }
  }
  app.get("/stats", async (c) => {
    const date = new Date(now());
    date.setUTCHours(0, 0, 0, 0);
    const start = c.req.query("start") === undefined
      ? date.getTime()
      : Number(c.req.query("start"));
    const end = c.req.query("end") === undefined
      ? date.getTime() + 86400000
      : Number(c.req.query("end"));
    if (
      !Number.isSafeInteger(start) || !Number.isSafeInteger(end) || start < 0 ||
      end <= start || end - start > 90000000
    ) invalid();
    const stats = await r.stats(start, end);
    return c.json({ sentToday: stats.sentToday });
  });
  app.get("/logs", async (c) =>
    c.json((await r.logs.list()).map((row) => ({
      ...row,
      at: iso(row.at),
      itemLink: row.itemLink ?? "",
    }))));
  app.delete("/logs", async (c) => {
    await r.logs.clear();
    return c.body(null, 204);
  });
  app.post("/logs/:id/retry", async (c) => {
    const id = c.req.param("id");
    const delivery = required(await r.deliveries.get(id));
    if (delivery.status !== "failed" || delivery.itemId === null) {
      throw new ApiError(
        409,
        "DELIVERY_NOT_RETRYABLE",
        "仅支持重试失败的文章推送",
      );
    }
    const retried = await retryDelivery(services, id);
    if (!retried) {
      throw new ApiError(
        409,
        "DELIVERY_NOT_RETRYABLE",
        "仅支持重试失败的文章推送",
      );
    }
    return c.json({ ok: true, id }, 202);
  });
  app.get(
    "/feeds",
    async (c) =>
      c.json(
        await Promise.all(
          (await r.dashboard.feeds()).map((row) => publicFeed(row, row)),
        ),
      ),
  );
  app.get("/feeds/opml", async (c) => {
    const feeds = await all(r.feeds.list);
    const xml = exportOpml(feeds, new Date(now()));
    return c.body(xml, 200, {
      "Content-Type": "application/xml; charset=utf-8",
      "Content-Disposition": 'attachment; filename="pushrss-feeds.opml"',
    });
  });
  app.post("/feeds/opml", async (c) => {
    const b = await body(c, ["xml", "channelIds"], OPML_MAX_BODY_BYTES);
    if (typeof b.xml !== "string" || !b.xml.trim()) invalid();
    const ids = await validChannels(b.channelIds ?? []);
    let entries;
    try {
      entries = parseOpml(b.xml);
    } catch {
      throw new ApiError(400, "INVALID_OPML", "请提供有效的 OPML 文件内容");
    }
    const existing = new Set((await all(r.feeds.list)).map((feed) => feed.url));
    let imported = 0;
    let skipped = 0;
    const failed: { url: string; reason: string }[] = [];
    for (const entry of entries) {
      let url: string;
      try {
        url = checkedUrl(entry.url);
      } catch (cause) {
        failed.push({
          url: entry.url,
          reason: cause instanceof ApiError ? cause.message : "订阅地址无效",
        });
        continue;
      }
      if (existing.has(url)) {
        skipped++;
        continue;
      }
      const time = now();
      let feed: Feed;
      try {
        feed = await r.feeds.save({
          id: crypto.randomUUID(),
          url,
          title: entry.title.slice(0, 500),
          category: entry.category.slice(0, 500) || "未分类",
          keywords: [],
          excludeKeywords: [],
          notificationLimit: 10,
          enabled: false,
          intervalSeconds: fetchIntervalSeconds,
          customInterval: false,
          nextFetchAt: time + fetchIntervalSeconds * 1000,
          createdAt: time,
          updatedAt: time,
        });
      } catch (cause) {
        if (isUniqueError(cause)) {
          existing.add(url);
          skipped++;
        } else {
          failed.push({ url, reason: "保存订阅源失败" });
        }
        continue;
      }
      try {
        await bindings(feed.id, ids);
        await r.feeds.edit(feed.id, { enabled: true, updatedAt: now() });
        await services.queue.enqueue(
          { type: "fetch_feed", feedId: feed.id },
          now(),
        );
        existing.add(url);
        imported++;
      } catch {
        await r.feeds.remove(feed.id);
        failed.push({ url, reason: "初始化订阅源失败" });
      }
    }
    return c.json({ imported, skipped, failed });
  });
  app.post("/feeds/preview", async (c) => {
    const b = await body(c, ["url"]), url = checkedUrl(b.url);
    const abort = new AbortController();
    const timer = setTimeout(() => abort.abort(), 12000);
    try {
      const response = await fetchPublicFeed(url, {
        signal: abort.signal,
        headers: {
          Accept:
            "application/rss+xml, application/atom+xml, application/xml, text/xml",
        },
      }, services.fetch);
      if (!response.ok) {
        await response.body?.cancel();
        throw new ApiError(
          422,
          "FEED_PREVIEW_FAILED",
          `Feed HTTP ${response.status}，请使用订阅源的最终地址`,
        );
      }
      const parsed = parseFeed(
        await readBody(response, 2 * 1024 * 1024),
        response.url || url,
      );
      return c.json({
        title: parsed.title,
        siteUrl: parsed.siteUrl,
        itemCount: parsed.items.length,
        items: parsed.items.slice(0, 3).map(({ title }) => ({ title })),
      });
    } catch (cause) {
      if (cause instanceof ApiError) throw cause;
      throw new ApiError(
        422,
        "FEED_PREVIEW_FAILED",
        abort.signal.aborted
          ? "检测超时"
          : "订阅源检测失败，请检查地址与 Feed 格式",
      );
    } finally {
      clearTimeout(timer);
    }
  });
  app.post("/feeds", async (c) => {
    const b = await body(c, [
      "url",
      "title",
      "category",
      "keywords",
      "excludeKeywords",
      "notificationLimit",
      "intervalMinutes",
      "channelIds",
    ]);
    const ids = await validChannels(b.channelIds ?? []), time = now();
    const customMinutes = b.intervalMinutes === undefined
      ? null
      : intervalMinutes(b.intervalMinutes);
    const intervalSeconds = customMinutes === null
      ? fetchIntervalSeconds
      : customMinutes * 60;
    const feed = await r.feeds.save({
      id: crypto.randomUUID(),
      url: checkedUrl(b.url),
      title: title(b.title ?? ""),
      category: title(b.category ?? "") || "未分类",
      keywords: keywords(b.keywords ?? []),
      excludeKeywords: keywords(b.excludeKeywords ?? []),
      notificationLimit: b.notificationLimit === undefined
        ? 10
        : notificationLimit(b.notificationLimit),
      enabled: false,
      intervalSeconds,
      customInterval: customMinutes !== null,
      nextFetchAt: time + intervalSeconds * 1000,
      createdAt: time,
      updatedAt: time,
    });
    try {
      await bindings(feed.id, ids);
      await r.feeds.edit(feed.id, { enabled: true, updatedAt: now() });
    } catch (cause) {
      await r.feeds.remove(feed.id);
      throw cause;
    }
    await fetchFeed(r, feed.id, { fetch: services.fetch, now });
    return c.json(await publicFeed(required(await r.feeds.get(feed.id))), 201);
  });
  app.patch("/feeds/:id", async (c) => {
    const id = c.req.param("id"), old = required(await r.feeds.get(id));
    const b = await body(c, [
      "url",
      "title",
      "category",
      "keywords",
      "excludeKeywords",
      "notificationLimit",
      "intervalMinutes",
      "channelIds",
      "enabled",
    ]);
    const nextInterval = b.intervalMinutes === undefined
      ? undefined
      : intervalMinutes(b.intervalMinutes);
    const nextIntervalSeconds = nextInterval === undefined
      ? old.intervalSeconds
      : nextInterval === null
      ? fetchIntervalSeconds
      : nextInterval * 60;
    const changes: Parameters<typeof r.feeds.edit>[1] = {
      ...(b.url === undefined ? {} : { url: checkedUrl(b.url) }),
      title: b.title === undefined ? old.title : string(b.title),
      category: b.category === undefined
        ? old.category
        : title(b.category) || "未分类",
      keywords: b.keywords === undefined ? old.keywords : keywords(b.keywords),
      excludeKeywords: b.excludeKeywords === undefined
        ? old.excludeKeywords
        : keywords(b.excludeKeywords),
      notificationLimit: b.notificationLimit === undefined
        ? old.notificationLimit
        : notificationLimit(b.notificationLimit),
      enabled: b.enabled === undefined ? old.enabled : boolean(b.enabled),
      ...(nextInterval === undefined ? {} : {
        intervalSeconds: nextIntervalSeconds,
        customInterval: nextInterval !== null,
        nextFetchAt: old.nextFetchAt +
          (nextIntervalSeconds - old.intervalSeconds) * 1000,
      }),
      updatedAt: now(),
    };
    if (b.channelIds !== undefined) {
      await bindings(id, await validChannels(b.channelIds));
    }
    return c.json(await publicFeed(required(await r.feeds.edit(id, changes))));
  });
  app.delete("/feeds/:id", async (c) => {
    required(await r.feeds.get(c.req.param("id")));
    await r.feeds.remove(c.req.param("id"));
    return c.body(null, 204);
  });
  async function refresh(feed: Feed) {
    if (!feed.enabled) {
      throw new ApiError(409, "FEED_DISABLED", "请先启用订阅源");
    }
    await services.queue.enqueue(
      { type: "fetch_feed", feedId: feed.id },
      now(),
    );
    return {
      feedId: feed.id,
      ok: true,
      accepted: true,
      newItems: 0,
      delivered: 0,
      failed: 0,
    };
  }
  app.post("/feeds/refresh-all", async (c) => {
    const feeds = (await all(r.feeds.list)).filter((feed) => feed.enabled);
    const results = [];
    for (const feed of feeds) results.push(await refresh(feed));
    return c.json(results, 202);
  });
  app.post(
    "/feeds/:id/refresh",
    async (c) =>
      c.json(
        await refresh(required(await r.feeds.get(c.req.param("id")))),
        202,
      ),
  );
  app.get(
    "/channels",
    async (c) =>
      c.json(
        await Promise.all(
          (await r.dashboard.channels()).map((row) => publicChannel(row, row)),
        ),
      ),
  );
  app.post("/channels", async (c) => {
    const b = await body(c, [
      "type",
      "name",
      "target",
      "token",
      "threadId",
      "parseMode",
      "disablePreview",
    ]);
    const type = b.type as ChannelType;
    if (!CHANNEL_TYPES.includes(type)) invalid();
    const config = channelConfig(type, b);
    const id = crypto.randomUUID(), time = now();
    const channel = await r.channels.save({
      id,
      name: string(b.name),
      type,
      enabled: true,
      encryptedConfig: await services.secrets.encrypt(
        JSON.stringify(config),
        id,
      ),
      createdAt: time,
      updatedAt: time,
    });
    return c.json(await publicChannel(channel), 201);
  });
  app.patch("/channels/:id", async (c) => {
    const old = required(await r.channels.get(c.req.param("id")));
    const b = await body(c, [
      "name",
      "enabled",
      "type",
      "target",
      "token",
      "threadId",
      "parseMode",
      "disablePreview",
    ]);
    const type = b.type === undefined ? old.type : b.type as ChannelType;
    if (!CHANNEL_TYPES.includes(type)) invalid();
    let encryptedConfig = old.encryptedConfig;
    if (
      type !== old.type || b.target !== undefined || b.token !== undefined ||
      b.threadId !== undefined || b.parseMode !== undefined ||
      b.disablePreview !== undefined
    ) {
      let previous: ReturnType<typeof validateConfig> | undefined;
      if (type === old.type) {
        try {
          previous = validateConfig(
            old.type,
            JSON.parse(
              await services.secrets.decrypt(old.encryptedConfig, old.id),
            ),
          );
        } catch { /* 完整的新凭据可用于修复原配置。 */ }
      }
      encryptedConfig = await services.secrets.encrypt(
        JSON.stringify(channelConfig(type, b, previous)),
        old.id,
      );
    }
    return c.json(
      await publicChannel(
        await r.channels.save({
          ...old,
          type,
          encryptedConfig,
          name: b.name === undefined ? old.name : string(b.name),
          enabled: b.enabled === undefined ? old.enabled : boolean(b.enabled),
          updatedAt: now(),
        }),
      ),
    );
  });
  app.delete("/channels/:id", async (c) => {
    required(await r.channels.get(c.req.param("id")));
    await r.channels.remove(c.req.param("id"));
    return c.body(null, 204);
  });
  app.post("/channels/:id/test", async (c) => {
    required(await r.channels.get(c.req.param("id")));
    const result = await testChannel(services, c.req.param("id"));
    await r.channels.recordTest(
      c.req.param("id"),
      now(),
      result.ok ? undefined : result.error,
    );
    if (!result.ok) {
      throw new ApiError(502, "NOTIFICATION_FAILED", result.error);
    }
    return c.json(result);
  });
  return app;
}
