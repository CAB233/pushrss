import { fetchFeed, fingerprint, parseFeed } from "../packages/core/mod.ts";
import type { Repositories } from "../packages/db/repositories.ts";
import { equal, rejects } from "./data-contract.ts";
export async function verifyFeeds(
  repos: Repositories,
  rss: string,
  atom: string,
) {
  const a = parseFeed(rss, "https://example.com/feed.xml");
  equal(a.title, "新闻 & 技术");
  equal(a.items[0], {
    guid: "001",
    title: "标题 & 测试",
    link: "https://example.com/posts/1",
    content: "<p>正文</p>",
    summary: "<p>摘要</p>",
    author: "作者",
    publishedAt: 1790294400000,
  });
  equal(a.items[2].publishedAt, null);
  equal(a.items[4].title, "无标题");
  const b = parseFeed(atom);
  equal(
    parseFeed(
      '<a:feed xmlns:a="http://www.w3.org/2005/Atom"><a:entry><a:id>001</a:id><a:title>前缀</a:title></a:entry></a:feed>',
    ).items[0].guid,
    "001",
  );
  equal(b.items[0].link, "https://example.com/blog/posts/1");
  equal(b.items[0].author, "默认作者");
  equal(b.items[0].content, "<p>正文</p>");
  equal(b.items[0].publishedAt, a.items[0].publishedAt);
  equal(b.items[1].author, "甲, 乙");
  equal(b.items[1].content?.includes("<p>内容</p>"), true);
  equal(await fingerprint(a.items[0]), "guid:001");
  equal(await fingerprint(a.items[2]), "link:https://example.com/posts/2");
  equal((await fingerprint(a.items[3])).startsWith("hash:"), true);
  equal(
    await fingerprint(a.items[3]),
    await fingerprint({ ...a.items[3], content: "修改正文" }),
  );
  await rejects(() => parseFeed("<rss>"));
  await rejects(() =>
    parseFeed('<!DOCTYPE rss [<!ENTITY x "test">]><rss><channel/></rss>')
  );
  const id = crypto.randomUUID();
  const other = crypto.randomUUID();
  let time = 1000;
  const now = () => time;
  const create = (id: string, title = "自定义标题") =>
    repos.feeds.save({
      id,
      url: `https://example.com/${id}`,
      title,
      intervalSeconds: 60,
      nextFetchAt: 0,
      createdAt: 0,
      updatedAt: 0,
    });
  let response = () =>
    new Response(rss, {
      headers: {
        etag: '"v1"',
        "last-modified": "Fri, 25 Sep 2026 00:00:00 GMT",
      },
    });
  let headers = new Headers();
  const mock: typeof fetch = (_input, init) => {
    headers = new Headers(init?.headers);
    return Promise.resolve(response());
  };
  const run = () => fetchFeed(repos, id, { fetch: mock, now });
  await create(id);
  await create(other, "");
  try {
    const first = await run();
    if (first.status !== "updated") throw new Error("首次抓取失败");
    equal(first.added.length, 4);
    equal(first.notificationItems.length, 0);
    equal(first.initial, true);
    equal(headers.has("if-none-match"), false);
    equal((await repos.feeds.get(id))?.title, "自定义标题");
    const repeat = await run();
    if (repeat.status !== "updated") throw new Error("重复抓取失败");
    equal(repeat.added.length, 0);
    equal(headers.get("if-none-match"), '"v1"');
    equal(headers.get("if-modified-since"), "Fri, 25 Sep 2026 00:00:00 GMT");
    time = 2000;
    response = () =>
      new Response(null, { status: 304, headers: { etag: '"v2"' } });
    equal((await run()).status, "not_modified");
    equal((await repos.feeds.get(id))?.nextFetchAt, 62000);
    equal((await repos.feeds.get(id))?.etag, '"v2"');
    equal(
      (await fetchFeed(repos, other, { fetch: mock, now })).status,
      "failed",
    );
    equal((await repos.feeds.get(other))?.title, "");
    for (const status of [404, 429, 500]) {
      response = () => new Response("私密响应内容", { status });
      equal(await run(), {
        status: "failed",
        error: `Feed HTTP 错误：${status}`,
      });
    }
    response = () => new Response("<broken>");
    equal((await run()).status, "failed");
    equal((await repos.feeds.get(id))?.lastFetchedAt, 2000);
    equal((await repos.feeds.get(id))?.failureCount, 4);
    response = () => new Response(atom);
    const recovered = await run();
    if (recovered.status !== "updated") throw new Error("恢复失败");
    equal(recovered.notificationItems.length, 1);
    equal((await repos.feeds.get(id))?.failureCount, 0);
    equal((await repos.feeds.get(id))?.lastError, null);
    equal((await repos.feeds.get(id))?.etag, null);
    const second = await fetchFeed(repos, other, { fetch: mock, now });
    if (second.status !== "updated") throw new Error("第二个 Feed 失败");
    equal(second.added.length, 2);
    equal(second.notificationItems.length, 0);
    equal(second.initial, true);
    equal((await repos.feeds.get(other))?.title, b.title);
    response = () =>
      new Response(
        `<rss version="2.0"><channel><title>测试</title>
        <item><guid>older</guid><title>较早</title><pubDate>Fri, 25 Sep 2026 00:00:00 GMT</pubDate></item>
        <item><guid>newer</guid><title>最新</title><pubDate>Sat, 26 Sep 2026 00:00:00 GMT</pubDate></item>
        </channel></rss>`,
      );
    const manual = await fetchFeed(repos, other, {
      fetch: mock,
      now,
    });
    if (manual.status !== "updated") throw new Error("手动刷新失败");
    equal(manual.added.length, 2);
    equal(manual.notificationItems.map((item) => item.title), ["最新", "较早"]);
    equal((await repos.feeds.get(other))?.title, b.title);
    response = () =>
      new Response(
        `<rss version="2.0"><channel><title>测试</title>
        <item><guid>newer</guid><title>最新</title><pubDate>Sat, 26 Sep 2026 00:00:00 GMT</pubDate></item>
        <item><guid>middle</guid><title>中间</title><pubDate>Fri, 25 Sep 2026 12:00:00 GMT</pubDate></item>
        <item><guid>earliest</guid><title>更早</title><pubDate>Thu, 24 Sep 2026 00:00:00 GMT</pubDate></item>
        </channel></rss>`,
      );
    const scheduled = await fetchFeed(repos, other, { fetch: mock, now });
    if (scheduled.status !== "updated") throw new Error("定时抓取失败");
    equal(scheduled.notificationItems.map((item) => item.title), [
      "中间",
      "更早",
    ]);
    await repos.feeds.edit(other, { notificationLimit: 1, keywords: ["匹配"] });
    response = () =>
      new Response(
        `<rss version="2.0"><channel><title>测试</title>
      <item><guid>limited-old</guid><title>匹配较早</title><pubDate>Sun, 27 Sep 2026 00:00:00 GMT</pubDate></item>
      <item><guid>limited-new</guid><title>匹配最新</title><pubDate>Mon, 28 Sep 2026 00:00:00 GMT</pubDate></item>
      <item><guid>limited-new</guid><title>匹配重复</title><pubDate>Mon, 28 Sep 2026 00:00:00 GMT</pubDate></item>
      <item><guid>limited-filtered</guid><title>过滤</title><pubDate>Tue, 29 Sep 2026 00:00:00 GMT</pubDate></item>
      <item><guid>limited-undated</guid><title>匹配无时间</title></item>
      </channel></rss>`,
      );
    const limited = await fetchFeed(repos, other, { fetch: mock, now });
    if (limited.status !== "updated") throw new Error("限制推送失败");
    equal(limited.added.length, 4);
    equal(limited.notificationItems.map((item) => item.title), ["匹配最新"]);
    equal(limited.added.filter((item) => item.notify).length, 1);
    const limitedRepeat = await fetchFeed(repos, other, { fetch: mock, now });
    if (limitedRepeat.status !== "updated") {
      throw new Error("限制推送重复抓取失败");
    }
    equal(limitedRepeat.added.length, 0);
    equal(limitedRepeat.notificationItems.length, 0);
    await repos.feeds.edit(other, { notificationLimit: 2 });
    response = () =>
      new Response(
        `<rss version="2.0"><channel><title>测试</title>
      <item><guid>limited-new</guid><title>匹配已抓取</title><pubDate>Mon, 28 Sep 2026 00:00:00 GMT</pubDate></item>
      <item><guid>undated-a</guid><title>匹配第一条</title></item>
      <item><guid>undated-a</guid><title>匹配重复条目</title></item>
      <item><guid>undated-b</guid><title>匹配第二条</title></item>
      <item><guid>undated-c</guid><title>匹配第三条</title></item>
      </channel></rss>`,
      );
    const undated = await fetchFeed(repos, other, { fetch: mock, now });
    if (undated.status !== "updated") throw new Error("无时间文章抓取失败");
    equal(undated.notificationItems.map((item) => item.title), [
      "匹配第一条",
      "匹配第二条",
    ]);
    // 排除关键词匹配标题与摘要（忽略大小写），被排除文章仍入库去重。
    await repos.feeds.edit(other, {
      notificationLimit: 10,
      keywords: ["发布"],
      excludeKeywords: ["广告", "SPAM"],
    });
    response = () =>
      new Response(
        `<rss version="2.0"><channel><title>测试</title>
      <item><guid>ex-1</guid><title>新版本发布</title><description>正常更新说明</description></item>
      <item><guid>ex-2</guid><title>新版本发布 广告推广</title><description>普通内容</description></item>
      <item><guid>ex-3</guid><title>功能发布</title><description>包含 spam 推广</description></item>
      <item><guid>ex-4</guid><title>无关新闻</title><description>普通内容</description></item>
      </channel></rss>`,
      );
    const excluded = await fetchFeed(repos, other, { fetch: mock, now });
    if (excluded.status !== "updated") throw new Error("排除关键词抓取失败");
    equal(excluded.added.length, 4);
    equal(excluded.notificationItems.map((item) => item.title), ["新版本发布"]);
    await repos.feeds.edit(other, {
      keywords: [],
      excludeKeywords: ["推广"],
    });
    response = () =>
      new Response(
        `<rss version="2.0"><channel><title>测试</title>
      <item><guid>ex-5</guid><title>日常更新</title><description>内容正常</description></item>
      <item><guid>ex-6</guid><title>品牌推广</title><description>内容</description></item>
      </channel></rss>`,
      );
    const excludedAll = await fetchFeed(repos, other, { fetch: mock, now });
    if (excludedAll.status !== "updated") {
      throw new Error("空关键词配合排除词抓取失败");
    }
    equal(excludedAll.added.length, 2);
    equal(excludedAll.notificationItems.map((item) => item.title), [
      "日常更新",
    ]);
    equal(
      (await fetchFeed(repos, id, { fetch: mock, now, maxBytes: 10 })).status,
      "failed",
    );
    const network: typeof fetch = () =>
      Promise.reject(new Error("含私密 URL 的网络错误"));
    equal(await fetchFeed(repos, id, { fetch: network, now }), {
      status: "failed",
      error: "Feed 抓取或保存失败",
    });
    const timeout: typeof fetch = (_input, init) =>
      new Promise((_resolve, reject) => {
        init?.signal?.addEventListener(
          "abort",
          () => reject(new Error("abort")),
          { once: true },
        );
      });
    equal(await fetchFeed(repos, id, { fetch: timeout, now, timeoutMs: 5 }), {
      status: "failed",
      error: "Feed 抓取超时",
    });
    const current = (await repos.feeds.get(id))!;
    const slowBody: typeof fetch = (_input, init) =>
      Promise.resolve(
        new Response(
          new ReadableStream({
            start(controller) {
              controller.enqueue(new TextEncoder().encode("<rss>"));
              init?.signal?.addEventListener(
                "abort",
                () => controller.error(new Error("abort")),
                { once: true },
              );
            },
          }),
        ),
      );
    equal(await fetchFeed(repos, id, { fetch: slowBody, now, timeoutMs: 5 }), {
      status: "failed",
      error: "Feed 抓取超时",
    });
    // 更换地址保留文章；旧请求的文章写入和缓存更新由 SQL 条件隔离。
    const beforeCount = (await repos.items.list(id)).length;
    await repos.feeds.edit(id, {
      url: "https://moved.example/rss",
      nextFetchAt: time,
    });
    equal((await repos.feeds.get(id))?.etag, null);
    equal((await repos.feeds.get(id))?.lastFetchedAt, null);
    equal((await repos.items.list(id)).length, beforeCount);
    await repos.feeds.updateFetch(
      id,
      { etag: "stale", lastFetchedAt: time },
      current.url,
    );
    equal((await repos.feeds.get(id))?.etag, null);
    equal(
      await repos.items.insert({
        id: crypto.randomUUID(),
        feedId: id,
        fingerprint: "stale",
        title: "旧请求",
        createdAt: time,
      }, current.url),
      undefined,
    );
    equal(
      (await fetchFeed(repos, id, {
        fetch: async () => {
          await repos.feeds.edit(id, {
            url: "https://moved-again.example/rss",
          });
          return new Response(rss);
        },
      })).status,
      "skipped",
    );
    response = () => new Response(rss);
    const moved = await run();
    if (moved.status !== "updated") throw new Error("新地址抓取失败");
    // 相对链接会按新地址解析为新链接；GUID 相同的历史条目继续去重。
    equal(moved.added.length, 1);
    equal(moved.notificationItems.length, 0);
    const movedRepeat = await run();
    if (movedRepeat.status !== "updated") throw new Error("新地址重复抓取失败");
    equal(movedRepeat.added.length, 0);
    equal(headers.has("if-none-match"), false);
    await repos.feeds.save({ ...current, enabled: false });
    equal(await fetchFeed(repos, id, { fetch: network }), {
      status: "skipped",
    });
    equal(await fetchFeed(repos, "missing", { fetch: network }), {
      status: "skipped",
    });
  } finally {
    await repos.feeds.remove(id);
    await repos.feeds.remove(other);
  }
}
