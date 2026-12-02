import { type ApiServices, createApp } from "../apps/server/src/app.ts";
import type { Repositories } from "../packages/db/repositories.ts";
import { createSecretStore } from "../packages/core/secrets.ts";
import { fetchFeed, fetchPublicFeed } from "../packages/core/fetch-feed.ts";
import { dispatchItems, sendDelivery } from "../packages/core/notifications.ts";
import { CHANNEL_TYPES, publicUrl } from "../packages/notifier/mod.ts";
import type { Job } from "../packages/shared/contracts.ts";
import { equal, rejects } from "./data-contract.ts";

export async function verifyRelay(repositories: Repositories) {
  const jobs: Job[] = [], channels: string[] = [];
  let version = 0, sent = 0, failTelegram = false;
  const document = () =>
    `<rss version="2.0"><channel><title>样例源</title><link>https://relay.example/</link>${
      Array.from({ length: version === 0 ? 2 : 16 }, (_, i) =>
        `<item><guid>relay-${i}</guid><title>${
          i === 2 ? "other" : i === 3 ? "Deno 广告" : "Deno"
        } ${i}</title><link>https://relay.example/${i}</link><description>摘要</description><pubDate>${
          new Date(1700000000000 + i * 1000).toUTCString()
        }</pubDate></item>`).join("")
    }</channel></rss>`;
  const services: ApiServices = {
    repositories,
    adminPassword: "relay-test",
    sessionSecret: "relay-session-test",
    secrets: await createSecretStore(btoa("r".repeat(32))),
    fetch: (() => Promise.resolve(new Response(document()))) as typeof fetch,
    queue: {
      enqueue(job) {
        jobs.push(job);
        return Promise.resolve();
      },
    },
    notifiers: {
      serverchan: {
        send() {
          sent++;
          return Promise.resolve({ ok: true as const });
        },
      },
      telegram: {
        send() {
          if (failTelegram) {
            return Promise.resolve({
              ok: false as const,
              error: "模拟推送失败",
              retryable: false,
              outcome: "rejected" as const,
            });
          }
          sent++;
          return Promise.resolve({ ok: true as const, externalMessageId: "9" });
        },
      },
    },
  };
  const app = createApp("deno", services);
  async function api(path: string, method = "GET", body?: unknown) {
    const response = await app.request("/api" + path, {
      method,
      headers: {
        Authorization: "Bearer relay-test",
        "Content-Type": "application/json",
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const data = response.status === 204 ? undefined : await response.json();
    if (!response.ok) throw new Error(JSON.stringify(data));
    return data;
  }
  try {
    equal((await app.request("/api/feeds")).status, 401);
    equal([...CHANNEL_TYPES], ["serverchan", "telegram"]);
    for (const type of CHANNEL_TYPES) {
      const channel = await api("/channels", "POST", {
        type,
        name: `relay-${type}`,
        target: type === "serverchan" ? "sctp1tRelaySecret" : "-100123",
        ...(type === "telegram"
          ? {
            token: "123:RelaySecret",
            threadId: 99,
            parseMode: "HTML",
            disablePreview: true,
          }
          : {}),
      });
      channels.push(channel.id);
      equal(JSON.stringify(channel).includes("RelaySecret"), false);
      if (type === "telegram") {
        equal(channel.threadId, 99);
        equal(channel.parseMode, "HTML");
        equal(channel.disablePreview, true);
        const edited = await api(`/channels/${channel.id}`, "PATCH", {
          threadId: null,
          parseMode: "MarkdownV2",
          disablePreview: false,
        });
        equal(edited.threadId, null);
        equal(edited.parseMode, "MarkdownV2");
        equal(edited.disablePreview, false);
        equal(JSON.stringify(edited).includes("RelaySecret"), false);
      }
      await api(`/channels/${channel.id}/test`, "POST");
    }
    equal(sent, 2);
    const preview = await api("/feeds/preview", "POST", {
      url: "https://relay.example/feed",
    });
    equal(preview.title, "样例源");
    equal(preview.itemCount, 2);
    const feed = await api("/feeds", "POST", {
      url: "https://relay.example/feed",
      title: "",
      category: "技术",
      keywords: ["Deno"],
      excludeKeywords: ["广告"],
      notificationLimit: 5,
      intervalMinutes: 15,
      channelIds: channels,
    });
    equal(feed.notificationLimit, 5);
    equal(feed.excludeKeywords, ["广告"]);
    equal(feed.intervalMinutes, 15);
    equal(feed.customInterval, true);
    equal(feed.title, "样例源");
    equal(feed.category, "技术");
    equal(feed.status, "ok");
    equal(feed.itemCount, 2);
    equal(feed.siteUrl, "https://relay.example/");
    equal(feed.channelIds.length, 2);
    equal(
      (await repositories.items.list(feed.id)).every((item) => !item.notify),
      true,
    );
    equal(jobs.length, 0);
    version = 1;
    const updated = await fetchFeed(repositories, feed.id, {
      fetch: services.fetch,
    });
    if (updated.status !== "updated") throw new Error("RSS 样例抓取失败");
    equal(updated.added.length, 14);
    equal(updated.notificationItems.length, 5);
    equal(
      updated.notificationItems.every((item) =>
        item.title.includes("Deno") && !item.title.includes("广告")
      ),
      true,
    );
    const deliveries = await dispatchItems(services, updated.notificationItems);
    equal(deliveries.length, 10);
    const telegramId = channels[1];
    const deliveryRows = await Promise.all(
      deliveries.map((id) => repositories.deliveries.get(id)),
    );
    const failedTarget = deliveryRows.find((row) =>
      row?.channelId === telegramId
    )!;
    for (const id of deliveries) {
      failTelegram = id === failedTarget.id;
      equal(
        await sendDelivery(services, id),
        id === failedTarget.id ? "failed" : "sent",
      );
    }
    failTelegram = false;
    // 验证日志包含 channelId / retryable 以及 /api/logs/:id/retry 状态码。
    const logs = await api("/logs") as {
      id: string;
      channelId: string;
      ok: boolean;
      retryable: boolean;
    }[];
    const failedLog = logs.find((row) => row.id === failedTarget.id);
    equal(failedLog?.channelId, telegramId);
    equal(failedLog?.ok, false);
    equal(failedLog?.retryable, true);
    const sentLog = logs.find((row) => row.ok);
    equal(sentLog?.retryable, false);
    equal(
      (await app.request(`/api/logs/${sentLog!.id}/retry`, {
        method: "POST",
        headers: { Authorization: "Bearer relay-test" },
      })).status,
      409,
    );
    // 失败的测试记录（item_id 为空）不可重试。
    failTelegram = true;
    equal(
      (await app.request(`/api/channels/${telegramId}/test`, {
        method: "POST",
        headers: { Authorization: "Bearer relay-test" },
      })).status,
      502,
    );
    failTelegram = false;
    const failedTestLog = (await api("/logs") as {
      id: string;
      ok: boolean;
      retryable: boolean;
    }[]).find((row) => !row.ok && !row.retryable);
    if (!failedTestLog) throw new Error("缺少失败测试日志");
    equal(
      (await app.request(`/api/logs/${failedTestLog.id}/retry`, {
        method: "POST",
        headers: { Authorization: "Bearer relay-test" },
      })).status,
      409,
    );
    const retryRes = await app.request(`/api/logs/${failedTarget.id}/retry`, {
      method: "POST",
      headers: { Authorization: "Bearer relay-test" },
    });
    equal(retryRes.status, 202);
    equal(await retryRes.json(), { ok: true, id: failedTarget.id });
    equal(
      jobs.some((job) =>
        job.type === "send_notification" && job.deliveryId === failedTarget.id
      ),
      true,
    );
    equal(await sendDelivery(services, failedTarget.id), "sent");
    equal(
      (await api("/channels")).find((c: { id: string }) => c.id === channels[0])
        .deliveredCount,
      6,
    );
    // 验证 OPML 导出与导入（含去重、渠道绑定、非法地址与超过 16 KiB 的载荷）。
    const opmlExport = await app.request("/api/feeds/opml", {
      headers: { Authorization: "Bearer relay-test" },
    });
    equal(opmlExport.status, 200);
    equal(
      opmlExport.headers.get("content-type"),
      "application/xml; charset=utf-8",
    );
    equal(
      opmlExport.headers.get("content-disposition"),
      'attachment; filename="pushrss-feeds.opml"',
    );
    const opmlXml = await opmlExport.text();
    equal(opmlXml.includes('xmlUrl="https://relay.example/feed"'), true);
    equal(opmlXml.includes('text="技术"'), true);
    const padding = "<!-- " + "a".repeat(20 * 1024) + " -->";
    const importXml = `<?xml version="1.0" encoding="UTF-8"?>
<opml version="2.0">${padding}<body>
  <outline text="技术">
    <outline type="rss" text="重复源" xmlUrl="https://relay.example/feed"/>
    <outline type="rss" text="导入源A &amp; 博客" xmlUrl="https://relay.example/opml-a"/>
  </outline>
  <outline type="rss" text="未分类源" xmlUrl="https://relay.example/opml-b"/>
  <outline type="rss" text="内网源" xmlUrl="http://127.0.0.1/private.xml"/>
</body></opml>`;
    const jobsBeforeImport = jobs.length;
    const importResult = await api("/feeds/opml", "POST", {
      xml: importXml,
      channelIds: [channels[0]],
    });
    equal(importResult.imported, 2);
    equal(importResult.skipped, 1);
    equal(importResult.failed.length, 1);
    equal(importResult.failed[0].url, "http://127.0.0.1/private.xml");
    equal(jobs.length - jobsBeforeImport, 2);
    const allFeeds = await api("/feeds") as {
      id: string;
      url: string;
      title: string;
      category: string;
      channelIds: string[];
    }[];
    const opmlA = allFeeds.find((f) =>
      f.url === "https://relay.example/opml-a"
    );
    const opmlB = allFeeds.find((f) =>
      f.url === "https://relay.example/opml-b"
    );
    equal(opmlA?.title, "导入源A & 博客");
    equal(opmlA?.category, "技术");
    equal(opmlA?.channelIds, [channels[0]]);
    equal(opmlB?.category, "未分类");
    equal(opmlB?.channelIds, [channels[0]]);
    await api(`/feeds/${opmlA!.id}`, "DELETE");
    await api(`/feeds/${opmlB!.id}`, "DELETE");

    const refresh = await api(`/feeds/${feed.id}/refresh`, "POST");
    equal(refresh.accepted, true);
    // 验证编辑订阅源地址（重置缓存与错误）、排除词与恢复默认周期。
    await repositories.feeds.updateFetch(feed.id, {
      etag: '"v-old"',
      lastModified: "Fri, 25 Sep 2026 00:00:00 GMT",
      lastError: "旧错误",
      failureCount: 3,
    });
    await api(`/feeds/${feed.id}`, "PATCH", {
      url: "https://relay.example/feed-moved",
      notificationLimit: 1,
      category: "阅读",
      keywords: [],
      excludeKeywords: ["推广"],
      intervalMinutes: null,
      channelIds: [channels[0]],
    });
    const storedMoved = await repositories.feeds.get(feed.id);
    equal(storedMoved?.url, "https://relay.example/feed-moved");
    equal(storedMoved?.etag, null);
    equal(storedMoved?.lastModified, null);
    equal(storedMoved?.lastError, null);
    equal(storedMoved?.failureCount, 0);
    equal(storedMoved?.customInterval, false);
    const changed = (await api("/feeds")).find((f: { id: string }) =>
      f.id === feed.id
    );
    equal(changed.url, "https://relay.example/feed-moved");
    equal(changed.notificationLimit, 1);
    equal(changed.category, "阅读");
    equal(changed.excludeKeywords, ["推广"]);
    equal(changed.customInterval, false);
    equal(changed.intervalMinutes, 30);
    for (const notificationLimit of [0, -1, 11, 1.5, "1", null]) {
      equal(
        (await app.request(`/api/feeds/${feed.id}`, {
          method: "PATCH",
          headers: {
            Authorization: "Bearer relay-test",
            "Content-Type": "application/json",
          },
          body: JSON.stringify({ notificationLimit }),
        })).status,
        400,
      );
    }
    equal(
      (await api(`/feeds/${feed.id}`, "PATCH", { title: "样例源" }))
        .notificationLimit,
      1,
    );
    equal(changed.channelIds, [channels[0]]);
    equal(changed.latestItems.length, 5);
    await api(`/feeds/${feed.id}`, "PATCH", { enabled: false });
    equal(
      (await app.request(`/api/feeds/${feed.id}/refresh`, {
        method: "POST",
        headers: { Authorization: "Bearer relay-test" },
      })).status,
      409,
    );
    await api(`/channels/${channels[0]}`, "DELETE");
    equal((await repositories.subscriptions.list(feed.id)).length, 0);
    await api(`/feeds/${feed.id}`, "DELETE");
  } finally {
    for (const feed of await repositories.feeds.list(500)) {
      if (feed.url.startsWith("https://relay.example/")) {
        await repositories.feeds.remove(feed.id);
      }
    }
    for (const id of channels) await repositories.channels.remove(id);
  }
  for (
    const value of [
      "http://127.0.0.1/feed",
      "http://[::1]/feed",
      "http://192.168.0.1/feed",
      "file:///tmp/feed",
      "https://u:p@rss.example/feed",
    ]
  ) {
    await rejects(() => Promise.resolve(publicUrl(value)));
  }
  equal(publicUrl("https://fc2.example/feed"), "https://fc2.example/feed");
  const redirects: string[] = [];
  const redirectFetch = ((url, init) => {
    equal(init?.redirect, "manual");
    redirects.push(String(url));
    return Promise.resolve(
      redirects.length === 1
        ? new Response(null, { status: 301, headers: { location: "/new" } })
        : new Response("<rss/>"),
    );
  }) as typeof fetch;
  equal(
    (await fetchPublicFeed("https://relay.example/old", {}, redirectFetch))
      .status,
    200,
  );
  equal(redirects, ["https://relay.example/old", "https://relay.example/new"]);
  await rejects(() =>
    fetchPublicFeed(
      "https://relay.example/old",
      {},
      (() =>
        Promise.resolve(
          new Response(null, {
            status: 302,
            headers: { location: "http://127.0.0.1/" },
          }),
        )) as typeof fetch,
    )
  );
}
