export type ChannelType = "serverchan" | "telegram";

export type FeedStatus = "pending" | "ok" | "error";

export type FeedStatusFilter = "all" | "ok" | "error" | "disabled" | "unbound";

export interface FeedItem {
  id: string;
  title: string;
  link: string;
  summary: string;
  publishedAt: string | null;
}

export interface Feed {
  id: string;
  title: string;
  url: string;
  siteUrl: string;
  category: string;
  enabled: boolean;
  keywords: string[];
  excludeKeywords: string[];
  notificationLimit: number;
  intervalMinutes: number;
  customInterval: boolean;
  channelIds: string[];
  status: FeedStatus;
  lastError: string | null;
  lastFetchedAt: string | null;
  itemCount: number;
  latestItems: FeedItem[];
  createdAt: string;
}

export interface Channel {
  id: string;
  name: string;
  type: ChannelType;
  targetPreview: string;
  hasToken: boolean;
  enabled: boolean;
  threadId?: number | null;
  parseMode?: "HTML" | "MarkdownV2" | null;
  disablePreview?: boolean;
  deliveredCount: number;
  lastDeliveryAt: string | null;
  createdAt: string;
}

export interface DeliveryLog {
  id: string;
  at: string;
  feedTitle: string;
  channelId: string;
  channelName: string;
  channelType: ChannelType;
  itemTitle: string;
  itemLink: string;
  ok: boolean;
  retryable: boolean;
  error: string | null;
}

export interface RefreshResult {
  feedId: string;
  ok: boolean;
  newItems: number;
  delivered: number;
  failed: number;
  error?: string;
}

export interface OpmlImportResult {
  imported: number;
  skipped: number;
  failed: { url: string; reason: string }[];
}
