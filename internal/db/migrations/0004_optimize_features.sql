-- 订阅源新增排除关键词和自定义抓取周期，渠道类型仅保留 Server酱³ 与 Telegram。
ALTER TABLE feeds ADD COLUMN exclude_keywords TEXT NOT NULL DEFAULT '[]';
ALTER TABLE feeds ADD COLUMN custom_interval INTEGER NOT NULL DEFAULT 0 CHECK(custom_interval IN (0,1));

DELETE FROM notification_channels WHERE type NOT IN ('serverchan','telegram');

CREATE TABLE notification_channels_next (
 id TEXT PRIMARY KEY NOT NULL, name TEXT NOT NULL,
 type TEXT NOT NULL CHECK(type IN ('serverchan','telegram')),
 encrypted_config TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0,1)),
 created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
INSERT INTO notification_channels_next(id,name,type,encrypted_config,enabled,created_at,updated_at)
 SELECT id,name,type,encrypted_config,enabled,created_at,updated_at FROM notification_channels;

CREATE TABLE subscriptions_next (
 feed_id TEXT NOT NULL REFERENCES feeds(id) ON DELETE CASCADE,
 channel_id TEXT NOT NULL REFERENCES notification_channels_next(id) ON DELETE CASCADE,
 PRIMARY KEY(feed_id,channel_id)
);
INSERT INTO subscriptions_next(feed_id,channel_id)
 SELECT feed_id,channel_id FROM subscriptions;

CREATE TABLE deliveries_next (
 id TEXT PRIMARY KEY NOT NULL, item_id TEXT REFERENCES feed_items(id) ON DELETE CASCADE,
 channel_id TEXT NOT NULL REFERENCES notification_channels_next(id) ON DELETE CASCADE,
 status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','sending','sent','failed')),
 attempts INTEGER NOT NULL DEFAULT 0 CHECK(attempts >= 0), last_error TEXT, external_message_id TEXT,
 log_visible INTEGER NOT NULL DEFAULT 1 CHECK(log_visible IN (0,1)),
 sent_at INTEGER, next_attempt_at INTEGER, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
 CHECK(item_id IS NOT NULL OR status='failed' OR (status='sent' AND sent_at IS NOT NULL))
);
INSERT INTO deliveries_next(id,item_id,channel_id,status,attempts,last_error,external_message_id,log_visible,sent_at,next_attempt_at,created_at,updated_at)
 SELECT id,item_id,channel_id,status,attempts,last_error,external_message_id,log_visible,sent_at,next_attempt_at,created_at,updated_at FROM deliveries;

DROP TABLE subscriptions;
DROP TABLE deliveries;
DROP TABLE notification_channels;

ALTER TABLE notification_channels_next RENAME TO notification_channels;
ALTER TABLE subscriptions_next RENAME TO subscriptions;
ALTER TABLE deliveries_next RENAME TO deliveries;

CREATE INDEX subscriptions_channel ON subscriptions(channel_id);
CREATE UNIQUE INDEX deliveries_item_channel ON deliveries(item_id,channel_id);
CREATE INDEX deliveries_retry ON deliveries(status,next_attempt_at);
CREATE INDEX deliveries_channel ON deliveries(channel_id);
CREATE INDEX deliveries_log ON deliveries(log_visible,updated_at);
