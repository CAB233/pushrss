import { useEffect, useState } from "react";
import { useChannels, useFeeds, useLogs } from "../../lib/client.ts";
import type { FeedStatusFilter } from "../../lib/types.ts";
import {
  AppHeader,
  DASHBOARD_TABS,
  type DashboardTab,
  MobileBottomNav,
} from "./app-header.tsx";
import { ChannelsPanel } from "./channels-panel.tsx";
import { DeliveryLogPanel } from "./delivery-log.tsx";
import { FeedsPanel } from "./feeds-panel.tsx";

export function Dashboard() {
  const { data: feeds } = useFeeds();
  const { data: channels } = useChannels();
  const { data: logs } = useLogs();
  const [tab, setTab] = useState<DashboardTab>("feeds");
  const [feedStatusFilter, setFeedStatusFilter] = useState<FeedStatusFilter>(
    "all",
  );

  const errorFeedCount = feeds?.filter((f) => f.status === "error").length ?? 0;
  const failedLogCount = logs?.filter((log) => !log.ok).length ?? 0;
  const activeTabLabel =
    DASHBOARD_TABS.find((item) => item.id === tab)?.label ?? "订阅源";

  useEffect(() => {
    document.title = `${activeTabLabel} · PushRSS`;
    return () => {
      document.title = "PushRSS";
    };
  }, [activeTabLabel]);

  return (
    <div className="min-h-dvh bg-background">
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded-md focus:bg-primary focus:px-3.5 focus:py-2 focus:text-sm focus:font-medium focus:text-primary-foreground focus:shadow-md focus:outline-none focus:ring-2 focus:ring-ring"
      >
        跳至主内容
      </a>
      <AppHeader
        tab={tab}
        onTabChange={setTab}
        feedCount={feeds?.length}
        channelCount={channels?.length}
        errorFeedCount={errorFeedCount}
        failedLogCount={failedLogCount}
        onShowErrors={() => {
          setTab("feeds");
          setFeedStatusFilter("error");
        }}
      />
      <main
        id="main-content"
        tabIndex={-1}
        className="mx-auto max-w-5xl px-4 pt-5 pb-[calc(5.25rem+env(safe-area-inset-bottom))] outline-none md:px-6 md:pt-7 md:pb-12"
      >
        <section
          role="tabpanel"
          id={`tabpanel-${tab}`}
          aria-labelledby={`tab-desktop-${tab}`}
        >
          {tab === "feeds" && (
            <FeedsPanel
              statusFilter={feedStatusFilter}
              onStatusFilterChange={setFeedStatusFilter}
            />
          )}
          {tab === "channels" && <ChannelsPanel />}
          {tab === "logs" && <DeliveryLogPanel />}
        </section>
      </main>
      <MobileBottomNav
        tab={tab}
        onTabChange={setTab}
        errorFeedCount={errorFeedCount}
        failedLogCount={failedLogCount}
      />
    </div>
  );
}
