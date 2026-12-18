import { useState } from "react";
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

  return (
    <div className="min-h-dvh bg-background">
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
      <main className="mx-auto max-w-5xl px-4 pt-5 pb-[calc(5.25rem+env(safe-area-inset-bottom))] md:px-6 md:pt-7 md:pb-12">
        <section role="tabpanel" aria-label={activeTabLabel}>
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
