import { useSyncExternalStore } from "react";
import useSWR from "swr";
import { Bell, type LucideIcon, Send } from "lucide-react";
import type { Channel, ChannelType, DeliveryLog, Feed } from "./types.ts";

export async function api<T = unknown>(
  url: string,
  init?: { method?: string; body?: unknown },
): Promise<T> {
  if (url === "/api/stats") {
    const start = new Date();
    start.setHours(0, 0, 0, 0);
    const end = new Date(start);
    end.setDate(end.getDate() + 1);
    url += `?start=${start.getTime()}&end=${end.getTime()}`;
  }
  const res = await fetch(url, {
    method: init?.method ?? "GET",
    headers: init?.body ? { "Content-Type": "application/json" } : undefined,
    body: init?.body ? JSON.stringify(init.body) : undefined,
  });
  if (res.status === 204) return undefined as T;
  const data = await res.json().catch(() => ({}));
  if (res.status === 401) {
    globalThis.dispatchEvent(new Event("session-expired"));
  }
  if (!res.ok) {
    throw new Error(
      typeof data.error === "string"
        ? data.error
        : data.error?.message ?? `请求失败 (${res.status})`,
    );
  }
  return data as T;
}

const fetcher = <T>(url: string) => api<T>(url);

let boosted = false;
let boostUntil = 0;
let boostTimer: ReturnType<typeof setTimeout> | null = null;
const boostListeners = new Set<() => void>();

function notifyBoostListeners(): void {
  for (const listener of boostListeners) listener();
}

function subscribeBoost(listener: () => void): () => void {
  boostListeners.add(listener);
  return () => {
    boostListeners.delete(listener);
  };
}

function getBoostSnapshot(): boolean {
  return boosted;
}

export function boostPolling(durationMs = 25_000): void {
  const nextUntil = Date.now() + Math.max(0, durationMs);
  if (nextUntil > boostUntil) {
    boostUntil = nextUntil;
  }
  if (boostTimer !== null) clearTimeout(boostTimer);
  boostTimer = setTimeout(() => {
    boostTimer = null;
    boostUntil = 0;
    if (boosted) {
      boosted = false;
      notifyBoostListeners();
    }
  }, Math.max(0, boostUntil - Date.now()));
  if (!boosted) {
    boosted = true;
    notifyBoostListeners();
  }
}

function usePollingBoosted(): boolean {
  return useSyncExternalStore(subscribeBoost, getBoostSnapshot, () => false);
}

const BOOST_INTERVAL_MS = 2_500;

export function useFeeds() {
  const fast = usePollingBoosted();
  return useSWR<Feed[]>("/api/feeds", fetcher, {
    refreshInterval: fast ? BOOST_INTERVAL_MS : 30_000,
    refreshWhenHidden: false,
  });
}

export function useChannels() {
  const fast = usePollingBoosted();
  return useSWR<Channel[]>("/api/channels", fetcher, {
    refreshInterval: fast ? BOOST_INTERVAL_MS : 30_000,
    refreshWhenHidden: false,
  });
}

export function useLogs() {
  const fast = usePollingBoosted();
  return useSWR<DeliveryLog[]>("/api/logs", fetcher, {
    refreshInterval: fast ? BOOST_INTERVAL_MS : 15_000,
    refreshWhenHidden: false,
  });
}

export function useStats() {
  const fast = usePollingBoosted();
  return useSWR<{ sentToday: number }>("/api/stats", fetcher, {
    refreshInterval: fast ? BOOST_INTERVAL_MS : 30_000,
    refreshWhenHidden: false,
  });
}

export interface ChannelMeta {
  label: string;
  icon: LucideIcon;
  targetLabel: string;
  placeholder: string;
}

export const CHANNEL_META: Record<ChannelType, ChannelMeta> = {
  serverchan: {
    label: "Server酱 Max",
    icon: Bell,
    targetLabel: "SendKey",
    placeholder: "scx-…",
  },
  telegram: {
    label: "Telegram",
    icon: Send,
    targetLabel: "Chat ID",
    placeholder: "-1001234567890 或 @channel_name",
  },
};

export function relativeTime(iso: string | null): string {
  if (!iso) return "从未";
  const diff = Date.now() - new Date(iso).getTime();
  const minutes = Math.floor(diff / 60_000);
  if (minutes < 1) return "刚刚";
  if (minutes < 60) return `${minutes} 分钟前`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours} 小时前`;
  const days = Math.floor(hours / 24);
  if (days < 30) return `${days} 天前`;
  return new Date(iso).toLocaleDateString("zh-CN");
}

export function parseKeywords(input: string): string[] {
  return input
    .split(/[,，\n]/)
    .map((k) => k.trim())
    .filter(Boolean);
}
