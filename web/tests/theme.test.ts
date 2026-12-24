import assert from "node:assert/strict";
import test from "node:test";

test("theme 同步 meta color-scheme、回到 system 时清理 localStorage 并响应 storage 清空", async () => {
  const storage = new Map<string, string>([["pushrss.theme", "system"]]);
  const attrs = new Map<string, string>([["content", "light dark"]]);
  const classes = new Set<string>();
  const styleProps = new Map<string, string>([["color-scheme", "light"]]);
  const storageListeners: Array<(event: StorageEvent) => void> = [];

  const prevDocDesc = Object.getOwnPropertyDescriptor(globalThis, "document");
  const prevStorageDesc = Object.getOwnPropertyDescriptor(
    globalThis,
    "localStorage",
  );
  const prevMatchMediaDesc = Object.getOwnPropertyDescriptor(
    globalThis,
    "matchMedia",
  );
  const prevAddEventListenerDesc = Object.getOwnPropertyDescriptor(
    globalThis,
    "addEventListener",
  );

  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: {
      getItem: (k: string) => storage.get(k) ?? null,
      setItem: (k: string, v: string) => {
        storage.set(k, v);
      },
      removeItem: (k: string) => {
        storage.delete(k);
      },
    },
  });
  Object.defineProperty(globalThis, "matchMedia", {
    configurable: true,
    value: () => ({
      matches: false,
      addEventListener: () => {},
    }),
  });
  Object.defineProperty(globalThis, "document", {
    configurable: true,
    value: {
      documentElement: {
        classList: {
          toggle: (name: string, force?: boolean) => {
            if (force) classes.add(name);
            else classes.delete(name);
          },
        },
        style: {
          removeProperty: (prop: string) => {
            styleProps.delete(prop);
          },
        },
      },
      querySelector: (selector: string) =>
        selector === 'meta[name="color-scheme"]'
          ? {
            setAttribute: (k: string, v: string) => attrs.set(k, v),
          }
          : null,
    },
  });
  Object.defineProperty(globalThis, "addEventListener", {
    configurable: true,
    value: (type: string, listener: EventListenerOrEventListenerObject) => {
      if (type === "storage" && typeof listener === "function") {
        storageListeners.push(listener as (event: StorageEvent) => void);
      }
    },
  });

  try {
    const theme = await import(`../src/lib/theme.ts?test=${Date.now()}`);
    assert.equal(theme.getThemePreference(), "system");

    theme.setThemePreference("dark");
    assert.equal(storage.get("pushrss.theme"), "dark");
    assert.equal(attrs.get("content"), "dark");
    assert.equal(classes.has("dark"), true);
    assert.equal(styleProps.has("color-scheme"), false);

    theme.setThemePreference("light");
    assert.equal(storage.get("pushrss.theme"), "light");
    assert.equal(attrs.get("content"), "light");
    assert.equal(classes.has("dark"), false);

    theme.setThemePreference("system");
    assert.equal(storage.has("pushrss.theme"), false);
    assert.equal(attrs.get("content"), "light dark");

    // Simulate external dark preference then localStorage.clear() (key === null).
    theme.setThemePreference("dark");
    assert.equal(theme.getThemePreference(), "dark");
    storage.clear();
    for (const listener of storageListeners) {
      listener({ key: null, newValue: null } as StorageEvent);
    }
    assert.equal(theme.getThemePreference(), "system");
    assert.equal(attrs.get("content"), "light dark");
    assert.equal(classes.has("dark"), false);
  } finally {
    const restore = (
      key: string,
      desc: PropertyDescriptor | undefined,
    ) => {
      if (desc) Object.defineProperty(globalThis, key, desc);
      else delete (globalThis as Record<string, unknown>)[key];
    };
    restore("document", prevDocDesc);
    restore("localStorage", prevStorageDesc);
    restore("matchMedia", prevMatchMediaDesc);
    restore("addEventListener", prevAddEventListenerDesc);
  }
});
