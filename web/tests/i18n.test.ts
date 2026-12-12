import assert from "node:assert/strict";
import test from "node:test";
import {
  i18n,
  parseLanguagePreference,
  resolveLanguage,
} from "../src/i18n.ts";
import en from "../src/locales/en.json" with { type: "json" };
import zhCN from "../src/locales/zh-CN.json" with { type: "json" };

test("语言匹配遵循浏览器优先级，异常配置回退自动模式", () => {
  for (
    const [languages, expected] of [
      [["en-US", "zh-CN"], "en"],
      [["zh-TW", "en-US"], "zh-CN"],
      [["fr-FR", "zh-Hans-CN"], "zh-CN"],
      [["EN-gb"], "en"],
      [["ja-JP"], "en"],
      [[], "en"],
    ] as const
  ) {
    assert.equal(resolveLanguage(languages), expected);
  }
  for (const value of [null, "invalid", "system"]) {
    assert.equal(parseLanguagePreference(value), "system");
  }
  for (const value of ["en", "zh-CN"] as const) {
    assert.equal(parseLanguagePreference(value), value);
  }
});

test("中英文词条、插值参数保持一致，框架正确插入动态内容", () => {
  assert.deepEqual(Object.keys(en).sort(), Object.keys(zhCN).sort());
  const placeholders = (value: string) =>
    [...value.matchAll(/{{(.*?)}}/g)].map((m) => m[1]).sort().join(",");
  for (const key of Object.keys(en) as (keyof typeof en)[]) {
    assert.ok(en[key], `英文词条为空: ${key}`);
    assert.ok(zhCN[key], `中文词条为空: ${key}`);
    assert.equal(
      placeholders(en[key]),
      placeholders(zhCN[key]),
      `插值参数不一致: ${key}`,
    );
  }
  for (const lng of ["en", "zh-CN"]) {
    const message = i18n.t("error.request", { lng, status: 503 });
    assert.ok(message.includes("503"));
    assert.ok(!message.includes("{{"));
  }
});
