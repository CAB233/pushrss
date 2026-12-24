/** rss 页面浏览器验收：同源登录、设置菜单主题与退出、三项导航与移动底栏、双渠道与批量绑定抽屉、订阅源详情抽屉与分层表单、OPML、日志重试与移动端零溢出。 */
import { type ChildProcess, spawn } from "node:child_process";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import { chromium, expect } from "@playwright/test";
import { passwordAuthorization } from "../src/lib/auth.ts";
import type { Feed } from "../src/lib/types.ts";

interface E2EState {
  version: number;
  failTelegram: boolean;
  sent: number;
  pendingJobs: number;
}

interface E2EConfigPatch {
  version?: number;
  failTelegram?: boolean;
  clearJobs?: boolean;
}

const password = "样例登录密码";
const authHeader = passwordAuthorization(password);
const repoRoot = fileURLToPath(new URL("../..", import.meta.url));

async function startE2EServer(): Promise<{
  proc: ChildProcess;
  url: string;
}> {
  const proc = spawn("go", ["run", "./tests/e2e/server"], {
    cwd: repoRoot,
    env: { ...process.env, CGO_ENABLED: "0" },
    stdio: ["ignore", "pipe", "pipe"],
    detached: true,
  });

  let stderr = "";
  proc.stderr?.setEncoding("utf8");
  proc.stderr?.on("data", (chunk: string) => {
    stderr += chunk;
  });

  const url = await new Promise<string>((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(new Error(`Go E2E 测试服务启动超时\n${stderr}`));
    }, 60_000);

    const finish = (err?: Error, resolvedUrl?: string) => {
      clearTimeout(timer);
      rl.close();
      if (err) reject(err);
      else resolve(resolvedUrl!);
    };

    const rl = createInterface({ input: proc.stdout! });
    rl.once("line", (line) => {
      try {
        const parsed = JSON.parse(line) as { url?: unknown };
        if (typeof parsed.url !== "string" || !parsed.url) {
          finish(new Error(`Go E2E 测试服务输出缺少 url 字段：${line}`));
          return;
        }
        finish(undefined, parsed.url);
      } catch (cause) {
        finish(
          new Error(
            `无法解析 Go E2E 测试服务输出：${line} (${String(cause)})\n${stderr}`,
          ),
        );
      }
    });

    proc.once("error", (err) => finish(err));
    proc.once("exit", (code, signal) => {
      finish(
        new Error(
          `Go E2E 测试服务提前退出 (code=${code}, signal=${signal})\n${stderr}`,
        ),
      );
    });
  });

  return { proc, url };
}

function signalServerGroup(proc: ChildProcess, signal: NodeJS.Signals): void {
  const pid = proc.pid;
  if (!pid) return;
  try {
    process.kill(-pid, signal);
  } catch {
    try {
      proc.kill(signal);
    } catch {
      // Process already exited.
    }
  }
}

async function stopE2EServer(proc: ChildProcess): Promise<void> {
  if (proc.exitCode === null && proc.signalCode === null) {
    await new Promise<void>((resolve) => {
      const killTimer = setTimeout(() => {
        signalServerGroup(proc, "SIGKILL");
      }, 5_000);
      proc.once("exit", () => {
        clearTimeout(killTimer);
        resolve();
      });
      signalServerGroup(proc, "SIGTERM");
    });
  }
  proc.stdout?.destroy();
  proc.stderr?.destroy();
}

const server = await startE2EServer();
const baseUrl = server.url.replace(/\/$/, "");

async function getState(): Promise<E2EState> {
  const res = await fetch(`${baseUrl}/__e2e__/state`);
  if (!res.ok) throw new Error(`GET /__e2e__/state 失败: ${res.status}`);
  return (await res.json()) as E2EState;
}

async function setConfig(patch: E2EConfigPatch): Promise<E2EState> {
  const res = await fetch(`${baseUrl}/__e2e__/config`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(patch),
  });
  if (!res.ok) throw new Error(`POST /__e2e__/config 失败: ${res.status}`);
  return (await res.json()) as E2EState;
}

async function drainJobs(): Promise<{ sent: number; processed: number }> {
  const res = await fetch(`${baseUrl}/__e2e__/drain`, { method: "POST" });
  if (!res.ok) throw new Error(`POST /__e2e__/drain 失败: ${res.status}`);
  return (await res.json()) as { sent: number; processed: number };
}

async function listFeeds(): Promise<Feed[]> {
  const res = await fetch(`${baseUrl}/api/feeds`, {
    headers: { Authorization: authHeader },
  });
  if (!res.ok) throw new Error(`GET /api/feeds 失败: ${res.status}`);
  return (await res.json()) as Feed[];
}

const errors: string[] = [];
const browser = await chromium.launch({ headless: true });

try {
  const page = await browser.newPage({
    viewport: { width: 1360, height: 900 },
    locale: "zh-CN",
  });

  const desktopNav = page.getByRole("navigation", { name: "主导航" });
  const mobileNav = page.getByRole("navigation", { name: "底部导航" });

  const expectNoHorizontalOverflow = async (label: string) => {
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth > innerWidth,
    );
    if (overflow) {
      throw new Error(`${label}存在横向溢出`);
    }
  };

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

  // 1. 同源登录与 Cookie 校验
  await page.goto(baseUrl);
  await expect(page.getByText("登录 PushRSS")).toBeVisible();
  await page.screenshot({ path: "/tmp/pushrss-relay-login.png" });
  await page.getByLabel("管理密码").fill("wrong");
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("管理密码错误");
  await page.getByLabel("管理密码").fill(password);
  await page.getByRole("button", { name: "登录", exact: true }).click();

  // 桌面端 3 项导航、极简顶栏（无独立「路由矩阵」标签，无顶栏「立即抓取全部」）
  await expect(desktopNav.getByRole("tab")).toHaveCount(3);
  await expect(desktopNav.getByRole("tab", { name: /路由矩阵/ })).toHaveCount(
    0,
  );
  await expect(page.locator("header").getByRole("button")).toHaveCount(1);
  await expect(page.getByRole("button", { name: "设置", exact: true }))
    .toBeVisible();

  const cookie = (await page.context().cookies()).find((c) =>
    c.name === "pushrss_session"
  );
  if (!cookie?.httpOnly || cookie.sameSite !== "Strict") {
    throw new Error("登录 Cookie 属性错误");
  }

  // 2. 设置菜单内切换主题（深色 / 跟随系统 / 浅色）
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("menuitemradio", { name: "深色", exact: true }).click();
  await expect.poll(() =>
    page.evaluate(() => document.documentElement.classList.contains("dark"))
  ).toBe(true);
  await expect.poll(() =>
    page.evaluate(() =>
      document.querySelector('meta[name="color-scheme"]')?.getAttribute(
        "content",
      )
    )
  ).toBe("dark");
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("menuitemradio", { name: /跟随系统（当前/ }).click();
  await expect.poll(() =>
    page.evaluate(() =>
      document.querySelector('meta[name="color-scheme"]')?.getAttribute(
        "content",
      )
    )
  ).toBe("light dark");
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("menuitemradio", { name: "浅色", exact: true }).click();
  await expect.poll(() =>
    page.evaluate(() => document.documentElement.classList.contains("dark"))
  ).toBe(false);
  await expect.poll(() =>
    page.evaluate(() =>
      document.querySelector('meta[name="color-scheme"]')?.getAttribute(
        "content",
      )
    )
  ).toBe("light");

  await page.reload();
  await expect(desktopNav.getByRole("tab")).toHaveCount(3);
  await expect(page.getByText("还没有订阅源")).toBeVisible();

  // 3. 推送渠道：创建 Server酱 Max 与 Telegram、⋯ 菜单测试与编辑（凭据留空保留原值）、脱敏展示
  await desktopNav.getByRole("tab", { name: /推送渠道/ }).click();
  await page.getByRole("button", { name: "添加渠道", exact: true }).click();
  const channelDialog = page.getByRole("dialog");
  const typeGroup = channelDialog.getByRole("radiogroup", { name: "渠道类型" });
  await expect(typeGroup.getByRole("radio")).toHaveCount(2);
  await typeGroup.getByRole("radio", { name: "Server酱 Max" }).click();
  await channelDialog.getByLabel("名称", { exact: true }).fill("Server酱测试");
  await channelDialog.getByLabel("SendKey").fill("scx-1-BrowserSecret");
  await channelDialog.getByRole("button", { name: "添加渠道", exact: true })
    .click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText("Server酱测试", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "更多操作 Server酱测试" }).click();
  await page.getByRole("menuitem", { name: "发送测试" }).click();
  await expect.poll(async () => (await getState()).sent).toBe(1);
  if ((await page.content()).includes("BrowserSecret")) {
    throw new Error("凭据出现在渠道列表");
  }

  // 添加 Telegram 渠道并验证高级配置与同类型编辑保留凭据
  await page.getByRole("button", { name: "添加渠道", exact: true }).click();
  await typeGroup.getByRole("radio", { name: "Telegram" }).click();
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

  await page.getByRole("button", { name: "更多操作 Telegram测试" }).click();
  await page.getByRole("menuitem", { name: "编辑" }).click();
  await expect(channelDialog.getByLabel("话题 ID（可选）")).toHaveValue("42");
  await expect(channelDialog.getByLabel("禁用链接预览")).toHaveAttribute(
    "aria-checked",
    "true",
  );
  await expect(channelDialog.getByLabel("Bot Token")).toHaveValue("");
  await channelDialog.getByRole("button", { name: "保存", exact: true })
    .click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  // 4. 订阅源：检测、展开高级过滤与调度配置、创建并建立基线
  await desktopNav.getByRole("tab", { name: /订阅源/ }).click();
  await page.getByRole("button", { name: "添加", exact: true }).click();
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

  const advancedToggle = feedDialog.getByRole("button", {
    name: /高级过滤与调度/,
  });
  await expect(advancedToggle).toHaveAttribute("aria-expanded", "false");
  await advancedToggle.click();
  await expect(advancedToggle).toHaveAttribute("aria-expanded", "true");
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
  const afterBaseline = await getState();
  if (afterBaseline.pendingJobs !== 0 || afterBaseline.sent !== 1) {
    throw new Error("首次抓取基线策略错误");
  }

  // 5. 点击订阅源行打开详情抽屉（FeedDetailSheet），验证完整信息与手动刷新实时更新
  await page.getByRole("button", { name: /示例技术源 技术/ }).click();
  const detailSheet = page.getByRole("dialog");
  await expect(detailSheet).toBeVisible();
  await expect(detailSheet.getByText("https://feed.example/rss")).toBeVisible();
  await expect(detailSheet.getByRole("link", { name: "Deno 基线文章" }))
    .toBeVisible();
  await expect(detailSheet.getByText("广告", { exact: true })).toBeVisible();
  await expect(detailSheet.getByText("每 15 分钟")).toBeVisible();
  await expect(detailSheet.getByText("最多 5 条")).toBeVisible();
  await expect(detailSheet.getByRole("link", { name: "打开站点" }))
    .toBeVisible();

  // 手动刷新：Telegram 首次推送失败，Server酱 Max 成功，广告条目被排除
  await setConfig({ version: 1, failTelegram: true });
  await detailSheet.getByRole("button", { name: "立即抓取", exact: true })
    .click();
  await expect.poll(async () => (await getState()).pendingJobs).toBe(1);
  await drainJobs();
  await expect.poll(async () => (await getState()).sent).toBe(2);
  await expect(detailSheet.getByRole("link", { name: "Deno 新文章" }))
    .toBeVisible({ timeout: 10000 });
  await detailSheet.getByRole("button", { name: "关闭" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  // 6. 推送记录：状态胶囊筛选、渠道筛选、失败条目单条重试与 AlertDialog 清空
  await desktopNav.getByRole("tab", { name: /推送记录/ }).click();
  const logStatusGroup = page.getByRole("group", { name: "按推送结果筛选" });
  await logStatusGroup.getByRole("button", { name: /仅看失败/ }).click();
  await expect(page.getByText("模拟 Telegram 推送失败")).toBeVisible();

  await page.getByRole("combobox", { name: "按推送渠道筛选" }).click();
  await page.getByRole("option", { name: "Server酱测试" }).click();
  await expect(page.getByText("没有匹配的推送记录")).toBeVisible();

  await page.getByRole("combobox", { name: "按推送渠道筛选" }).click();
  await page.getByRole("option", { name: "Telegram测试" }).click();
  await expect(
    page.getByRole("button", { name: "重试推送 Deno 新文章", exact: true }),
  ).toBeVisible();

  await setConfig({ failTelegram: false });
  await page.getByRole("button", { name: "重试推送 Deno 新文章", exact: true })
    .click();
  await expect.poll(async () => (await getState()).pendingJobs).toBe(1);
  await drainJobs();
  await expect.poll(async () => (await getState()).sent).toBe(3);

  await logStatusGroup.getByRole("button", { name: "全部", exact: true })
    .click();
  await page.getByRole("combobox", { name: "按推送渠道筛选" }).click();
  await page.getByRole("option", { name: "全部渠道" }).click();

  await page.getByRole("button", { name: "清空", exact: true }).click();
  const clearDialog = page.getByRole("alertdialog");
  await expect(clearDialog).toContainText("清空推送记录");
  await clearDialog.getByRole("button", { name: "清空", exact: true }).click();
  await expect(page.getByText("暂无推送记录")).toBeVisible();

  // 7. 返回订阅源：通过 ⋯ 菜单编辑（验证高级设置摘要徽章与字段回填）、状态胶囊、分类筛选、⋯ 工具菜单（立即抓取全部 / OPML 导出导入）
  await desktopNav.getByRole("tab", { name: /订阅源/ }).click();
  await page.getByRole("button", { name: "更多操作 示例技术源" }).click();
  await page.getByRole("menuitem", { name: "编辑" }).click();
  await expect(feedDialog.getByLabel("订阅地址")).toBeEnabled();
  await expect(advancedToggle).toContainText("已配置 4 项");
  await advancedToggle.click();
  await expect(feedDialog.getByLabel("推送数量上限")).toHaveValue("5");
  await expect(feedDialog.getByLabel("排除关键词")).toHaveValue("广告");
  await expect(feedDialog.getByLabel("抓取周期（分钟）")).toHaveValue("15");
  await expect(feedDialog.getByLabel("关键词过滤")).toHaveValue(
    "Deno，Workers",
  );
  await feedDialog.getByLabel("推送数量上限").fill("1");
  await page.screenshot({
    path: "/tmp/pushrss-feed-settings.png",
    animations: "disabled",
  });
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
  await expect.poll(async () => (await listFeeds())[0]?.notificationLimit).toBe(
    1,
  );
  await page.getByRole("button", { name: "更多操作 示例技术源" }).click();
  await page.getByRole("menuitem", { name: "编辑" }).click();
  await advancedToggle.click();
  await expect(feedDialog.getByLabel("推送数量上限")).toHaveValue("1");
  await feedDialog.getByRole("button", { name: "取消", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  // 状态胶囊筛选与分类筛选
  const feedStatusGroup = page.getByRole("group", { name: "按状态筛选" });
  await feedStatusGroup.getByRole("button", { name: /异常/ }).click();
  await expect(page.getByText("没有匹配的订阅源")).toBeVisible();
  await feedStatusGroup.getByRole("button", { name: /正常/ }).click();
  await expect(page.getByText("示例技术源", { exact: true })).toBeVisible();
  await feedStatusGroup.getByRole("button", { name: /全部/ }).click();

  const categorySelect = page.getByRole("combobox", { name: "按分类筛选" });
  await categorySelect.click();
  await page.getByRole("option", { name: "开发", exact: true }).click();
  await expect(page.getByText("示例技术源", { exact: true })).toBeVisible();
  await categorySelect.click();
  await page.getByRole("option", { name: "全部分类", exact: true }).click();

  // 工具栏 ⋯ 菜单：立即抓取全部、导出 OPML、导入 OPML
  await page.getByRole("button", { name: "更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name: "立即抓取全部" }).click();
  await expect.poll(async () => (await getState()).pendingJobs).toBe(1);
  await setConfig({ clearJobs: true });

  const downloadPromise = page.waitForEvent("download");
  await page.getByRole("button", { name: "更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name: "导出 OPML" }).click();
  const download = await downloadPromise;
  if (download.suggestedFilename() !== "pushrss-feeds.opml") {
    throw new Error(`OPML 导出文件名错误：${download.suggestedFilename()}`);
  }

  await page.getByRole("button", { name: "更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name: "导入 OPML" }).click();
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
  await opmlDialog.locator("form").getByRole("button", {
    name: "关闭",
    exact: true,
  }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText("OPML 导入源", { exact: true })).toBeVisible();
  await setConfig({ clearJobs: true });

  await page.getByLabel("搜索订阅源").fill("no-match");
  await expect(page.getByText("没有匹配的订阅源")).toBeVisible();
  await page.getByLabel("搜索订阅源").fill("");
  await page.screenshot({
    path: "/tmp/pushrss-relay-desktop.png",
    fullPage: true,
  });

  // 8. 渠道批量绑定抽屉（ChannelBindingsSheet，替代原路由矩阵）：搜索、分类筛选、清空当前、全选当前、单条勾选
  await desktopNav.getByRole("tab", { name: /推送渠道/ }).click();
  await page.getByRole("button", { name: "管理 Server酱测试 的绑定源" })
    .click();
  const bindingsSheet = page.getByRole("dialog");
  await expect(bindingsSheet).toBeVisible();
  await expect(bindingsSheet).toContainText("已绑定 1 / 2 个订阅源");

  const sheetCategorySelect = bindingsSheet.getByRole("combobox", {
    name: "按分类筛选",
  });
  await sheetCategorySelect.click();
  await page.getByRole("option", { name: "开发", exact: true }).click();
  await expect(bindingsSheet.getByText("示例技术源", { exact: true }))
    .toBeVisible();
  await sheetCategorySelect.click();
  await page.getByRole("option", { name: "全部分类", exact: true }).click();

  await bindingsSheet.getByLabel("搜索订阅源").fill("示例技术源");
  await expect(bindingsSheet.getByText("OPML 导入源")).toHaveCount(0);
  const sampleBinding = bindingsSheet.getByRole("checkbox", {
    name: "示例技术源 → Server酱测试",
  });
  await expect(sampleBinding).toBeChecked();

  // 一键清空当前 & 全选当前
  await bindingsSheet.getByRole("button", { name: "清空当前", exact: true })
    .click();
  await expect(sampleBinding).not.toBeChecked();
  await bindingsSheet.getByRole("button", { name: "全选当前", exact: true })
    .click();
  await expect(sampleBinding).toBeChecked();

  // 清除搜索并验证单条勾选绑定与计数联动
  await bindingsSheet.getByLabel("搜索订阅源").fill("");
  const opmlBinding = bindingsSheet.getByRole("checkbox", {
    name: "OPML 导入源 → Server酱测试",
  });
  await expect(opmlBinding).not.toBeChecked();
  await opmlBinding.check();
  await expect(opmlBinding).toBeChecked();
  await expect(bindingsSheet).toContainText("已绑定 2 / 2 个订阅源");
  await opmlBinding.uncheck();
  await expect(opmlBinding).not.toBeChecked();
  await expect(bindingsSheet).toContainText("已绑定 1 / 2 个订阅源");
  await bindingsSheet.getByRole("button", { name: "完成", exact: true })
    .click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  // 9. 移动端（390×844）：底部固定 3 项导航、各页零横向溢出、底部 Sheet 表单与分类菜单对齐
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(mobileNav).toBeVisible();
  await expect(mobileNav.getByRole("tab")).toHaveCount(3);
  await expect(desktopNav).toBeHidden();
  await expectNoHorizontalOverflow("手机端推送渠道页");

  await mobileNav.getByRole("tab", { name: "推送记录" }).click();
  await expectNoHorizontalOverflow("手机端推送记录页");

  await mobileNav.getByRole("tab", { name: "订阅源" }).click();
  await expect(mobileNav.getByRole("tab", { name: "订阅源" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(page.getByRole("button", { name: "添加", exact: true }))
    .toBeVisible();
  await expectNoHorizontalOverflow("手机端订阅源页");
  await page.screenshot({
    path: "/tmp/pushrss-relay-mobile.png",
    fullPage: true,
  });

  // 移动端新增时复用已有分类，验证键盘选择、保存与多个订阅源共享分类时的去重
  await page.getByRole("button", { name: "添加", exact: true }).click();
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
  const stored = (await listFeeds()).find((feed) =>
    feed.title === "分类选择测试"
  );
  if (stored?.category !== "开发") throw new Error("已有分类保存失败");

  await page.getByRole("button", { name: "更多操作 分类选择测试" }).click();
  await page.getByRole("menuitem", { name: "编辑" }).click();
  await feedDialog.getByRole("button", { name: "选择已有分类" }).click();
  await expect(page.getByRole("menuitemradio")).toHaveCount(1);
  await expect(page.getByRole("menuitemradio", { name: "开发", exact: true }))
    .toHaveAttribute("aria-checked", "true");
  await page.keyboard.press("Escape");
  await expect(feedDialog).toBeVisible();
  await feedDialog.getByRole("button", { name: "取消", exact: true }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  // 10. 通过 AlertDialog 删除全部订阅源与渠道
  const confirmDeleteDialog = async () => {
    const dialog = page.getByRole("alertdialog");
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", { name: "删除", exact: true }).click();
    await expect(dialog).toHaveCount(0);
  };
  for (const title of ["分类选择测试", "OPML 导入源", "示例技术源"]) {
    await page.getByRole("button", { name: `更多操作 ${title}` }).click();
    await page.getByRole("menuitem", { name: "删除" }).click();
    await confirmDeleteDialog();
  }
  await expect(page.getByText("还没有订阅源")).toBeVisible();

  await mobileNav.getByRole("tab", { name: "推送渠道" }).click();
  for (const name of ["Server酱测试", "Telegram测试"]) {
    await page.getByRole("button", { name: `更多操作 ${name}` }).click();
    await page.getByRole("menuitem", { name: "删除" }).click();
    await confirmDeleteDialog();
  }
  await expect(page.getByText("还没有推送渠道")).toBeVisible();

  // 11. 通过设置菜单退出登录回到密码登录页，且无错误提示
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("menuitem", { name: "退出登录" }).click();
  await expect(page.getByText("登录 PushRSS")).toBeVisible();
  await expect(page.getByLabel("管理密码")).toBeVisible();
  await expect(page.getByRole("alert")).toHaveCount(0);

  if (errors.length) throw new Error(errors.join("\n"));
  console.log(
    "rss 页面验收通过：登录与退出、设置菜单主题切换、三项导航与移动底栏、双渠道与批量绑定抽屉、订阅源详情抽屉与分层表单、OPML、日志筛选与重试、AlertDialog 删除、移动端零溢出",
  );
} finally {
  await browser.close();
  await stopE2EServer(server.proc);
}
