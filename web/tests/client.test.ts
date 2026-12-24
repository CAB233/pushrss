import assert from "node:assert/strict";
import test from "node:test";
import { formatDateTime, relativeTime } from "../src/lib/client.ts";

test("relativeTime 与 formatDateTime 正确处理空值、非法日期、过去与未来时间", () => {
  assert.equal(relativeTime(null), "从未");
  assert.equal(relativeTime("not-a-date"), "未知");
  assert.equal(formatDateTime(null), undefined);
  assert.equal(formatDateTime("not-a-date"), undefined);

  const now = Date.now();
  assert.equal(relativeTime(new Date(now - 10_000).toISOString()), "刚刚");
  assert.equal(relativeTime(new Date(now + 10_000).toISOString()), "刚刚");
  assert.match(relativeTime(new Date(now - 5 * 60_000).toISOString()), /5/);
  assert.match(
    relativeTime(new Date(now + 5 * 60_000).toISOString()),
    /5.*后/,
  );
  assert.match(relativeTime(new Date(now - 3 * 3_600_000).toISOString()), /3/);
  assert.equal(
    relativeTime(new Date(now - 86_400_000).toISOString()),
    "昨天",
  );
  assert.match(
    relativeTime("2020-01-15T00:00:00.000Z"),
    /2020/,
  );
  assert.ok(formatDateTime("2020-01-15T00:00:00.000Z"));
});
