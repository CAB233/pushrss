/** rss 页面浏览器验收：同源登录、主题与退出、双渠道、表单、OPML、日志重试、路由与移动端，模拟出站请求。 */
import { chromium, expect } from "@playwright/test";
import { type ApiServices, createApp } from "../apps/server/src/app.ts";
import { openDatabase } from "../packages/platform/deno/sqlite.ts";
import { migrate } from "../packages/platform/deno/migrate.ts";
import { createRepositories } from "../packages/db/repositories.ts";
import { createSecretStore } from "../packages/core/secrets.ts";
import { sessionSigningSecret } from "../packages/shared/auth.ts";
import { handleJob } from "../packages/core/jobs.ts";
import { testMigrations } from "../tests/migrations.ts";
import type { Job } from "../packages/shared/contracts.ts";

const database = openDatabase(":memory:");
migrate(database.client, await testMigrations());
const repositories = createRepositories(database.db), jobs: Job[] = [];
let version = 0, sent = 0, failTelegram = false;
const password = "样例登录密码";
const feedXml = () =>
  `<rss version="2.0"><channel><title>示例技术源</title><link>https://feed.example/</link><item><guid>baseline</guid><title>Deno 基线文章</title><link>https://feed.example/first</link><description>基础摘要</description></item>${
    version
      ? "<item><guid>new</guid><title>Deno 新文章</title><link>https://feed.example/new</link><description>更新摘要</description></item><item><guid>ad</guid><title>Deno 广告文章</title><link>https://feed.example/ad</link><description>推广内容</description></item>"
      : ""
  }</channel></rss>`;
const services: ApiServices = {
  repositories,
  adminPassword: password,
  sessionSecret: sessionSigningSecret(btoa("a".repeat(32)), password),
  secrets: await createSecretStore(btoa("a".repeat(32))),
  fetch: (() => Promise.resolve(new Response(feedXml()))) as typeof fetch,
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
            error: "模拟 Telegram 推送失败",
            retryable: false,
            outcome: "rejected" as const,
          });
        }
        sent++;
        return Promise.resolve({ ok: true as const, externalMessageId: "7" });
      },
    },
  },
};
const app = createApp("deno", services);
const staticContentTypes: Record<string, string> = {
  "/": "text/html",
  "/favicon.svg": "image/svg+xml",
  "/favicon.ico": "image/x-icon",
  "/favicon-96x96.png": "image/png",
  "/apple-touch-icon.png": "image/png",
  "/web-app-manifest-192x192.png": "image/png",
  "/web-app-manifest-512x512.png": "image/png",
  "/site.webmanifest": "application/manifest+json",
};
const server = Deno.serve(
  { hostname: "127.0.0.1", port: 0, onListen() {} },
  async (request) => {
    const path = new URL(request.url).pathname;
    if (path.startsWith("/api/") || path === "/health") {
      return app.fetch(
        request,
      );
    }
    if (
      !(path in staticContentTypes) &&
      !/^\/assets\/[a-zA-Z0-9_.-]+$/.test(path)
    ) return new Response("Not found", { status: 404 });
    try {
      return new Response(
        await Deno.readFile(
          new URL(
            `../apps/web/dist${path === "/" ? "/index.html" : path}`,
            import.meta.url,
          ),
        ),
        {
          headers: {
            "content-type": staticContentTypes[path] ??
              (path.endsWith(".js")
                ? "application/javascript"
                : path.endsWith(".css")
                ? "text/css"
                : path.endsWith(".svg")
                ? "image/svg+xml"
                : "text/html"),
          },
        },
      );
    } catch {
      return new Response("Not found", { status: 404 });
    }
  },
);
const errors: string[] = [],
  browser = await chromium.launch({ headless: true });
try {
  const page = await browser.newPage({
    viewport: { width: 1360, height: 900 },
    locale: "zh-CN",
  });
  const expectCategoryMenuAligned = async () => {
    await expect.poll(async () => {
      const field = await page.locator(
        '[data-slot="input-group"]:has(#feed-category)',
      ).boundingBox();
      const menu = await page.getByRole("menu").boundingBox();
      if (!field || !menu) return Infinity;
      return Math.max(
        Math.abs(menu.x - field.x),
        Math.abs(menu.x + menu.width - field.x - field.width),
      );
    }, { message: "分类菜单两侧应与输入框对齐" }).toBeLessThan(1);
  };
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("dialog", async (dialog) => {
    errors.push(`不应调用浏览器原生弹窗：${dialog.message()}`);
    await dialog.dismiss();
  });
  await page.goto(`http://127.0.0.1:${server.addr.port}`);
  await expect(page.getByText("登录 PushRSS")).toBeVisible();
  await page.screenshot({ path: "/tmp/pushrss-relay-login.png" });
  await page.getByLabel("管理密码").fill("wrong");
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("管理密码错误");
  await page.getByLabel("管理密码").fill(password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await expect(page.getByRole("tab")).toHaveCount(4);
  await expect(page.locator("header").getByRole("button")).toHaveCount(3);
  const logoutButton = page.getByRole("button", { name: "退出登录" });
  await expect(logoutButton).toBeVisible();
  await expect(logoutButton).toHaveText("");
  const cookie = (await page.context().cookies()).find((c) =>
    c.name === "pushrss_session"
  );
  if (!cookie?.httpOnly || cookie.sameSite !== "Strict") {
    throw new Error("登录 Cookie 属性错误");
  }

  // 验证深色/浅色主题切换
  await page.getByRole("button", { name: "切换主题" }).click();
  await page.getByRole("menuitemradio", { name: "深色" }).click();
  await expect.poll(() =>
    page.evaluate(() => document.documentElement.classList.contains("dark"))
  ).toBe(true);
  await page.getByRole("button", { name: "切换主题" }).click();
  await page.getByRole("menuitemradio", { name: "浅色" }).click();
  await expect.poll(() =>
    page.evaluate(() => document.documentElement.classList.contains("dark"))
  ).toBe(false);

  await page.reload();
  await expect(page.getByRole("tab")).toHaveCount(4);
  await expect(page.getByText("还没有订阅源")).toBeVisible();

  // 推送渠道：仅 Server酱 Max 与 Telegram
  await page.getByRole("tab", { name: "推送渠道" }).click();
  await page.getByRole("button", { name: "添加渠道", exact: true }).click();
  const channelDialog = page.getByRole("dialog");
  await channelDialog.getByLabel("渠道类型").click();
  await expect(page.getByRole("option")).toHaveCount(2);
  await page.getByRole("option", { name: "Server酱 Max" }).click();
  await channelDialog.getByLabel("名称", { exact: true }).fill("Server酱测试");
  await channelDialog.getByLabel("SendKey").fill("scx-1-BrowserSecret");
  await channelDialog.getByRole("button", { name: "添加渠道", exact: true })
    .click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText("Server酱测试", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "发送测试", exact: true }).click();
  await expect.poll(() => sent).toBe(1);
  if ((await page.content()).includes("BrowserSecret")) {
    throw new Error("凭据出现在渠道列表");
  }

  // 添加 Telegram 渠道并验证高级配置
  await page.getByRole("button", { name: "添加渠道", exact: true }).click();
  await channelDialog.getByLabel("渠道类型").click();
  await page.getByRole("option", { name: "Telegram" }).click();
  await channelDialog.getByLabel("名称", { exact: true }).fill("Telegram测试");
  await channelDialog.getByLabel("Bot Token").fill("123:TelegramSecret");
  await channelDialog.getByLabel("Chat ID").fill("-100123456");
  await channelDialog.getByLabel("话题 ID（可选）").fill("42");
  await channelDialog.getByLabel("消息格式").click();
  await page.getByRole("option", { name: "HTML" }).click();
  await channelDialog.getByLabel("禁用链接预览").click();
  await channelDialog.getByRole("button", { name: "添加渠道", exact: true })
    .click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText("Telegram测试", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "编辑 Telegram测试" }).click();
  await expect(channelDialog.getByLabel("话题 ID（可选）")).toHaveValue("42");
  await expect(channelDialog.getByLabel("禁用链接预览")).toHaveAttribute(
    "aria-checked",
    "true",
  );
  await channelDialog.getByRole("button", { name: "取消", exact: true })
    .click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  // 订阅源：创建时支持排除关键词、推送数量上限与自定义抓取周期
  await page.getByRole("tab", { name: "订阅源" }).click();
  await page.getByRole("button", { name: "添加订阅源", exact: true }).click();
  const feedDialog = page.getByRole("dialog");
  await expect(
    feedDialog.getByRole("button", { name: "选择已有分类" }),
  ).toBeDisabled();
  await feedDialog.getByLabel("订阅地址").fill("https://feed.example/rss");
  await feedDialog.getByRole("button", { name: "检测", exact: true }).click();
  await expect(feedDialog.getByLabel("名称", { exact: true })).toHaveValue(
    "示例技术源",
  );
  await feedDialog.getByLabel("分类", { exact: true }).fill("技术");
  await feedDialog.getByLabel("关键词过滤").fill("Deno，Workers");
  await feedDialog.getByLabel("排除关键词").fill("广告");
  await feedDialog.getByLabel("推送数量上限").fill("5");
  await feedDialog.getByLabel("抓取周期（分钟）").fill("15");
  for (const checkbox of await feedDialog.getByRole("checkbox").all()) {
    await checkbox.check();
  }
  await feedDialog.getByRole("button", { name: "添加并抓取", exact: true })
    .click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText("示例技术源", { exact: true })).toBeVisible();
  if (jobs.length !== 0 || sent !== 1) throw new Error("首次抓取基线策略错误");

  await page.getByRole("button", { name: /示例技术源 技术/ }).click();
  await expect(page.getByRole("link", { name: "Deno 基线文章" })).toBeVisible();
  await expect(page.getByText("排除：广告")).toBeVisible();
  await expect(page.getByText("每 15 分钟")).toBeVisible();
  await expect(page.getByRole("link", { name: "打开站点" })).toBeVisible();

  // 手动刷新：Telegram 首次推送失败，Server酱 Max 成功，广告条目被排除
  version = 1;
  failTelegram = true;
  await page.getByRole("button", { name: "立即抓取", exact: true }).click();
  await expect.poll(() => jobs.length).toBe(1);
  while (jobs.length) {
    await handleJob(services, jobs.shift()!, { fetch: services.fetch });
  }
  await expect.poll(() => sent).toBe(2);
  await expect(page.getByRole("link", { name: "Deno 新文章" })).toBeVisible({
    timeout: 10000,
  });

  // 推送记录：按状态/渠道筛选、失败条目重试与 AlertDialog 清空
  await page.getByRole("tab", { name: /推送记录/ }).click();
  await page.getByRole("combobox", { name: "按推送结果筛选" }).click();
  await page.getByRole("option", { name: "仅看失败", exact: true }).click();
  await expect(page.getByText("模拟 Telegram 推送失败")).toBeVisible();
  await page.getByRole("combobox", { name: "按推送渠道筛选" }).click();
  await page.getByRole("option", { name: "Server酱测试" }).click();
  await expect(page.getByText("没有匹配的推送记录")).toBeVisible();
  await page.getByRole("combobox", { name: "按推送渠道筛选" }).click();
  await page.getByRole("option", { name: "Telegram测试" }).click();
  await expect(page.getByRole("button", { name: "重试", exact: true }))
    .toBeVisible();
  failTelegram = false;
  await page.getByRole("button", { name: "重试", exact: true }).click();
  await expect.poll(() => jobs.length).toBe(1);
  while (jobs.length) {
    await handleJob(services, jobs.shift()!, { fetch: services.fetch });
  }
  await expect.poll(() => sent).toBe(3);
  await page.getByRole("combobox", { name: "按推送结果筛选" }).click();
  await page.getByRole("option", { name: "全部状态", exact: true }).click();
  await page.getByRole("button", { name: "清空记录", exact: true }).click();
  const clearDialog = page.getByRole("alertdialog");
  await expect(clearDialog).toContainText("清空推送记录");
  await clearDialog.getByRole("button", { name: "清空", exact: true }).click();
  await expect(page.getByText("暂无推送记录")).toBeVisible();

  // 返回订阅源：验证编辑订阅地址可用、状态筛选与 OPML 导出/导入
  await page.getByRole("tab", { name: "订阅源" }).click();
  await page.getByRole("button", { name: "编辑", exact: true }).click();
  await expect(feedDialog.getByLabel("订阅地址")).toBeEnabled();
  await expect(feedDialog.getByLabel("推送数量上限")).toHaveValue("5");
  await expect(feedDialog.getByLabel("排除关键词")).toHaveValue("广告");
  await expect(feedDialog.getByLabel("抓取周期（分钟）")).toHaveValue("15");
  await feedDialog.getByLabel("推送数量上限").fill("1");
  await page.screenshot({
    path: "/tmp/pushrss-feed-settings.png",
    animations: "disabled",
  });
  await expect(feedDialog.getByLabel("关键词过滤")).toHaveValue(
    "Deno，Workers",
  );
  await feedDialog.getByRole("button", { name: "选择已有分类" }).click();
  await expect(page.getByRole("menuitemradio")).toHaveCount(1);
  await expect(page.getByRole("menuitemradio", { name: "技术", exact: true }))
    .toHaveAttribute("aria-checked", "true");
  await page.screenshot({
    path: "/tmp/pushrss-category-desktop.png",
    animations: "disabled",
  });
  await expectCategoryMenuAligned();
  await page.getByRole("menuitemradio", { name: "技术", exact: true }).click();
  await expect(feedDialog.getByLabel("分类", { exact: true })).toHaveValue(
    "技术",
  );
  await feedDialog.getByLabel("分类", { exact: true }).fill("开发");
  await feedDialog.getByRole("button", { name: "保存", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect.poll(async () =>
    (await repositories.feeds.list())[0].notificationLimit
  ).toBe(1);
  await page.getByRole("button", { name: "编辑", exact: true }).click();
  await expect(feedDialog.getByLabel("推送数量上限")).toHaveValue("1");
  await feedDialog.getByRole("button", { name: "取消", exact: true }).click();

  // 状态、分类筛选与 OPML 导出/导入
  const statusSelect = page.getByRole("combobox", { name: "按状态筛选" });
  await statusSelect.click();
  await page.getByRole("option", { name: "异常", exact: true }).click();
  await expect(page.getByText("没有匹配的订阅源")).toBeVisible();
  await statusSelect.click();
  await page.getByRole("option", { name: "正常", exact: true }).click();
  await expect(page.getByText("示例技术源", { exact: true })).toBeVisible();
  await statusSelect.click();
  await page.getByRole("option", { name: "全部状态", exact: true }).click();

  const categorySelect = page.getByRole("combobox", { name: "按分类筛选" });
  await categorySelect.click();
  await page.getByRole("option", { name: "开发", exact: true }).click();
  await expect(page.getByText("示例技术源", { exact: true })).toBeVisible();
  await categorySelect.click();
  await page.getByRole("option", { name: "全部分类", exact: true }).click();

  const downloadPromise = page.waitForEvent("download");
  await page.getByRole("button", { name: "导出 OPML", exact: true }).click();
  const download = await downloadPromise;
  if (download.suggestedFilename() !== "pushrss-feeds.opml") {
    throw new Error(`OPML 导出文件名错误：${download.suggestedFilename()}`);
  }

  await page.getByRole("button", { name: "导入 OPML", exact: true }).click();
  const opmlDialog = page.getByRole("dialog");
  await opmlDialog.getByLabel("OPML 内容").fill(
    `<?xml version="1.0" encoding="UTF-8"?>
<opml version="2.0"><body>
  <outline text="开发">
    <outline type="rss" text="重复源" xmlUrl="https://feed.example/rss"/>
    <outline type="rss" text="OPML 导入源" xmlUrl="https://feed.example/opml"/>
  </outline>
</body></opml>`,
  );
  await opmlDialog.getByRole("checkbox").first().check();
  await opmlDialog.getByRole("button", { name: "开始导入", exact: true })
    .click();
  await expect(opmlDialog.getByRole("status")).toContainText(
    "导入完成：新增 1 个，跳过 1 个，失败 0 个",
  );
  await opmlDialog.getByRole("button", { name: "关闭", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText("OPML 导入源", { exact: true })).toBeVisible();
  jobs.length = 0;

  await page.getByLabel("搜索订阅源").fill("no-match");
  await expect(page.getByText("没有匹配的订阅源")).toBeVisible();
  await page.getByLabel("搜索订阅源").fill("");
  await page.screenshot({
    path: "/tmp/pushrss-relay-desktop.png",
    fullPage: true,
  });

  // 路由矩阵：分类与搜索筛选、按行批量切换与按列批量切换
  await page.getByRole("tab", { name: "路由矩阵" }).click();
  const matrixCategorySelect = page.getByRole("combobox", {
    name: "按分类筛选",
  });
  await matrixCategorySelect.click();
  await page.getByRole("option", { name: "开发", exact: true }).click();
  await expect(page.getByText("示例技术源", { exact: true })).toBeVisible();
  await matrixCategorySelect.click();
  await page.getByRole("option", { name: "全部分类", exact: true }).click();
  await page.getByLabel("搜索订阅源").fill("示例技术源");
  await expect(page.getByText("OPML 导入源")).toHaveCount(0);
  const binding = page.getByRole("checkbox", {
    name: "示例技术源 → Server酱测试",
  });
  const telegramBinding = page.getByRole("checkbox", {
    name: "示例技术源 → Telegram测试",
  });
  await expect(binding).toBeChecked();
  await expect(telegramBinding).toBeChecked();
  // 点击行首按钮整行取消绑定
  await page.locator("tbody th button").first().click();
  await expect(binding).not.toBeChecked();
  await expect(telegramBinding).not.toBeChecked();
  // 点击列首按钮整列重新绑定
  await page.getByRole("button", { name: "Server酱测试", exact: true }).click();
  await expect(binding).toBeChecked();
  await page.getByLabel("搜索订阅源").fill("");

  await page.getByRole("tab", { name: "订阅源" }).click();
  await expect(page.getByRole("tab", { name: "订阅源" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.getByRole("button", { name: "编辑", exact: true }).first())
    .toBeVisible();
  await page.screenshot({
    path: "/tmp/pushrss-relay-mobile.png",
    fullPage: true,
  });
  if (
    await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)
  ) throw new Error("手机页面横向溢出");

  // 新增时复用已有分类，验证键盘选择、保存与多个订阅源共享分类时的去重。
  await page.getByRole("button", { name: "添加订阅源", exact: true }).click();
  await feedDialog.getByLabel("订阅地址").fill("https://feed.example/second");
  await feedDialog.getByLabel("名称", { exact: true }).fill("分类选择测试");
  const categoryTrigger = feedDialog.getByRole("button", {
    name: "选择已有分类",
  });
  await categoryTrigger.focus();
  await categoryTrigger.press("ArrowDown");
  await expect(page.getByRole("menuitemradio", { name: "开发", exact: true }))
    .toBeVisible();
  await page.screenshot({
    path: "/tmp/pushrss-category-mobile.png",
    animations: "disabled",
  });
  await expectCategoryMenuAligned();
  await page.setViewportSize({ width: 600, height: 844 });
  await expectCategoryMenuAligned();
  await page.setViewportSize({ width: 390, height: 844 });
  await expectCategoryMenuAligned();
  await page.keyboard.press("Home");
  await page.keyboard.press("Enter");
  await expect(feedDialog.getByLabel("分类", { exact: true })).toHaveValue(
    "开发",
  );
  await expect(feedDialog).toBeVisible();
  await feedDialog.getByRole("button", { name: "添加并抓取", exact: true })
    .click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  const categoryFeed = page.getByRole("listitem").filter({
    has: page.getByText("分类选择测试", { exact: true }),
  });
  await expect(categoryFeed).toBeVisible();
  const stored = (await repositories.feeds.list()).find((feed) =>
    feed.title === "分类选择测试"
  );
  if (stored?.category !== "开发") throw new Error("已有分类保存失败");
  await categoryFeed.getByRole("button", { name: "编辑", exact: true }).click();
  await feedDialog.getByRole("button", { name: "选择已有分类" }).click();
  await expect(page.getByRole("menuitemradio")).toHaveCount(1);
  await expect(page.getByRole("menuitemradio", { name: "开发", exact: true }))
    .toHaveAttribute("aria-checked", "true");
  await page.keyboard.press("Escape");
  await expect(feedDialog).toBeVisible();
  await feedDialog.getByRole("button", { name: "取消", exact: true }).click();

  // 通过 AlertDialog 删除全部订阅源与渠道
  const confirmDeleteDialog = async () => {
    const dialog = page.getByRole("alertdialog");
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", { name: "删除", exact: true }).click();
    await expect(dialog).toHaveCount(0);
  };
  await categoryFeed.getByRole("button", { name: "删除", exact: true }).click();
  await confirmDeleteDialog();
  await expect(categoryFeed).toHaveCount(0);
  for (let i = 0; i < 2; i++) {
    await page.getByRole("button", { name: "删除", exact: true }).first()
      .click();
    await confirmDeleteDialog();
  }
  await expect(page.getByText("还没有订阅源")).toBeVisible();
  await page.getByRole("tab", { name: "推送渠道" }).click();
  await page.getByRole("button", { name: "删除 Server酱测试" }).click();
  await confirmDeleteDialog();
  await page.getByRole("button", { name: "删除 Telegram测试" }).click();
  await confirmDeleteDialog();
  await expect(page.getByText("还没有推送渠道")).toBeVisible();

  // 通过顶部退出登录按钮回到密码登录页，且无错误提示。
  await page.getByRole("button", { name: "退出登录" }).click();
  await expect(page.getByText("登录 PushRSS")).toBeVisible();
  await expect(page.getByLabel("管理密码")).toBeVisible();
  await expect(page.getByRole("alert")).toHaveCount(0);

  if (errors.length) throw new Error(errors.join("\n"));
  console.log(
    "rss 页面验收通过：登录与退出、主题切换、双渠道与 Telegram 选项、排除词与周期、OPML、日志筛选与重试、AlertDialog 删除、路由筛选与批量切换、移动端",
  );
} finally {
  await browser.close();
  await server.shutdown();
  database.close();
}
