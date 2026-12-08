-- +goose Up

-- 补种相关站内消息：悬赏被接单（通知发布者）、0 种救援结算与作废（通知认领人）。
-- 沿用 community.*_notifications 的既有形态：一条业务事实一行、可标记已读、可归档。

CREATE TABLE community.reseed_bounty_notifications (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    bounty_id uuid NOT NULL REFERENCES economy.reseed_bounties (id) ON DELETE CASCADE,
    recipient_user_id uuid NOT NULL REFERENCES identity.users (id) ON DELETE CASCADE,
    -- 同一悬赏允许多个用户接单，通知按接单人区分，否则第二个人会被唯一约束吞掉。
    actor_user_id uuid NOT NULL REFERENCES identity.users (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('reseed_bounty_accepted')),
    created_at timestamptz NOT NULL,
    read_at timestamptz,
    archived_at timestamptz,
    UNIQUE (bounty_id, recipient_user_id, actor_user_id, kind),
    CHECK (read_at IS NULL OR read_at >= created_at),
    CHECK (archived_at IS NULL OR archived_at >= created_at)
);

CREATE INDEX reseed_bounty_notifications_recipient_recent_idx
    ON community.reseed_bounty_notifications (recipient_user_id, created_at DESC, id DESC)
    WHERE archived_at IS NULL;

CREATE INDEX reseed_bounty_notifications_recipient_unread_idx
    ON community.reseed_bounty_notifications (recipient_user_id, created_at DESC, id DESC)
    WHERE read_at IS NULL AND archived_at IS NULL;

CREATE TABLE community.zero_seed_rescue_notifications (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    rescue_id uuid NOT NULL REFERENCES economy.zero_seed_rescues (id) ON DELETE CASCADE,
    recipient_user_id uuid NOT NULL REFERENCES identity.users (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('zero_seed_rescue_settled', 'zero_seed_rescue_cancelled')),
    created_at timestamptz NOT NULL,
    read_at timestamptz,
    archived_at timestamptz,
    UNIQUE (rescue_id, recipient_user_id, kind),
    CHECK (read_at IS NULL OR read_at >= created_at),
    CHECK (archived_at IS NULL OR archived_at >= created_at)
);

CREATE INDEX zero_seed_rescue_notifications_recipient_recent_idx
    ON community.zero_seed_rescue_notifications (recipient_user_id, created_at DESC, id DESC)
    WHERE archived_at IS NULL;

CREATE INDEX zero_seed_rescue_notifications_recipient_unread_idx
    ON community.zero_seed_rescue_notifications (recipient_user_id, created_at DESC, id DESC)
    WHERE read_at IS NULL AND archived_at IS NULL;

-- +goose Down
DROP TABLE IF EXISTS community.zero_seed_rescue_notifications;
DROP TABLE IF EXISTS community.reseed_bounty_notifications;
