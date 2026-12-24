import { useSyncExternalStore } from "react";

export type ThemePreference = "system" | "light" | "dark";
export type ResolvedTheme = "light" | "dark";

const STORAGE_KEY = "pushrss.theme";
const MEDIA_QUERY = "(prefers-color-scheme: dark)";

const listeners = new Set<() => void>();

function isThemePreference(value: string | null): value is ThemePreference {
  return value === "system" || value === "light" || value === "dark";
}

function readStoredPreference(): ThemePreference {
  try {
    const raw = globalThis.localStorage?.getItem(STORAGE_KEY) ?? null;
    return isThemePreference(raw) ? raw : "system";
  } catch {
    return "system";
  }
}

function readSystemDark(): boolean {
  try {
    return globalThis.matchMedia?.(MEDIA_QUERY).matches ?? false;
  } catch {
    return false;
  }
}

let currentTheme: ThemePreference = readStoredPreference();
let currentSystemDark: boolean = readSystemDark();
let initialized = false;

function applyThemeToDom(pref: ThemePreference, systemDark: boolean): void {
  const doc = globalThis.document;
  if (!doc?.documentElement) return;
  const dark = pref === "dark" || (pref === "system" && systemDark);
  doc.documentElement.classList.toggle("dark", dark);
  doc.documentElement.style.removeProperty("color-scheme");
  const meta = doc.querySelector('meta[name="color-scheme"]');
  if (meta) {
    meta.setAttribute("content", pref === "system" ? "light dark" : pref);
  }
}

function notify(): void {
  for (const listener of listeners) listener();
}

function ensureInitialized(): void {
  if (initialized) return;
  initialized = true;
  applyThemeToDom(currentTheme, currentSystemDark);

  const media = globalThis.matchMedia?.(MEDIA_QUERY);
  if (media) {
    const onMediaChange = (event: MediaQueryListEvent) => {
      currentSystemDark = event.matches;
      applyThemeToDom(currentTheme, currentSystemDark);
      notify();
    };
    media.addEventListener("change", onMediaChange);
  }

  globalThis.addEventListener?.("storage", (event: StorageEvent) => {
    if (event.key !== STORAGE_KEY && event.key !== null) return;
    currentTheme = event.key === null
      ? readStoredPreference()
      : isThemePreference(event.newValue)
      ? event.newValue
      : "system";
    applyThemeToDom(currentTheme, currentSystemDark);
    notify();
  });
}

function subscribe(listener: () => void): () => void {
  ensureInitialized();
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function getThemePreference(): ThemePreference {
  return currentTheme;
}

export function getResolvedTheme(): ResolvedTheme {
  return currentTheme === "dark" ||
      (currentTheme === "system" && currentSystemDark)
    ? "dark"
    : "light";
}

export function getSystemTheme(): ResolvedTheme {
  return currentSystemDark ? "dark" : "light";
}

export function setThemePreference(next: ThemePreference): void {
  ensureInitialized();
  currentTheme = next;
  try {
    if (next === "system") {
      globalThis.localStorage?.removeItem(STORAGE_KEY);
    } else {
      globalThis.localStorage?.setItem(STORAGE_KEY, next);
    }
  } catch {
    // Ignore storage write errors in restricted browsing modes.
  }
  applyThemeToDom(currentTheme, currentSystemDark);
  notify();
}

export function useTheme(): {
  theme: ThemePreference;
  resolvedTheme: ResolvedTheme;
  systemTheme: ResolvedTheme;
  setTheme: (next: ThemePreference) => void;
} {
  const theme = useSyncExternalStore(
    subscribe,
    getThemePreference,
    () => "system" as ThemePreference,
  );
  const resolvedTheme = useSyncExternalStore(
    subscribe,
    getResolvedTheme,
    () => "light" as ResolvedTheme,
  );
  const systemTheme = useSyncExternalStore(
    subscribe,
    getSystemTheme,
    () => "light" as ResolvedTheme,
  );
  return { theme, resolvedTheme, systemTheme, setTheme: setThemePreference };
}
