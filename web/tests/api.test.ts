import assert from "node:assert/strict";
import test from "node:test";
import {
  ApiError,
  createApi,
  createSession,
  safeLink,
} from "../src/api.ts";
import { passwordAuthorization } from "../src/lib/auth.ts";

test("管理客户端认证、错误、无内容响应及安全链接", async () => {
  assert.equal(passwordAuthorization("test"), "Basic YWRtaW46dGVzdA==");

  let expired = false;
  const api = createApi(
    "test",
    () => {
      expired = true;
    },
    ((_url, init) => {
      assert.equal(
        (init?.headers as Record<string, string>).Authorization,
        "Basic YWRtaW46dGVzdA==",
      );
      return Promise.resolve(
        new Response(JSON.stringify({ error: { message: "密码错误" } }), {
          status: 401,
        }),
      );
    }) as typeof fetch,
  );

  await assert.rejects(
    () => api("/status"),
    (error: unknown) => {
      assert.ok(error instanceof ApiError);
      assert.equal(error.status, 401);
      assert.equal(expired, true);
      return true;
    },
  );

  const empty = createApi(
    "test",
    () => {},
    (() =>
      Promise.resolve(new Response(null, { status: 204 }))) as typeof fetch,
  );
  assert.equal(await empty("/feeds/a", "DELETE"), undefined);

  const calls: string[] = [];
  const sessionRequest = ((_url, init) => {
    const headers = init?.headers as Record<string, string> | undefined;
    calls.push(`${init?.method}:${headers?.Authorization ?? "cookie"}`);
    assert.equal(init?.credentials, "same-origin");
    return Promise.resolve(
      new Response(init?.method === "DELETE" ? null : "{}", {
        status: init?.method === "DELETE" ? 204 : 200,
      }),
    );
  }) as typeof fetch;

  await createSession("中文密码", sessionRequest);
  await createApi(undefined, () => {}, sessionRequest)("/status");
  assert.equal(
    calls[0],
    "POST:Basic YWRtaW46" +
      btoa(String.fromCharCode(...new TextEncoder().encode("中文密码"))),
  );
  assert.equal(calls[1], "GET:cookie");

  for (
    const value of [
      "javascript:alert(1)",
      "data:text/html,test",
      null,
      "/relative",
    ]
  ) {
    assert.equal(safeLink(value), undefined);
  }
  assert.equal(safeLink("https://example.com"), "https://example.com/");

  const networkBoom = new TypeError("socket hang up");
  const failingFetch = (() => Promise.reject(networkBoom)) as typeof fetch;
  await assert.rejects(
    () => createApi("test", () => {}, failingFetch)("/status"),
    (error: unknown) => {
      assert.ok(error instanceof Error);
      assert.equal(error.cause, networkBoom);
      return true;
    },
  );
  await assert.rejects(
    () => createSession("test", failingFetch),
    (error: unknown) => {
      assert.ok(error instanceof Error);
      assert.equal(error.cause, networkBoom);
      return true;
    },
  );
});
