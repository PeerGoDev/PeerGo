-- +goose Up

-- 0 种救援改为「认领日 + 24 天滚动窗口 + 按累计做种小时分档」，并引入空闲作废。
ALTER TABLE economy.zero_seed_rescues
    ADD COLUMN cancelled_at timestamptz,
    ADD COLUMN cancel_reason text CHECK (cancel_reason IN ('idle')),
    ADD COLUMN window_days integer NOT NULL DEFAULT 24 CHECK (window_days BETWEEN 1 AND 90),
    ADD COLUMN first_hours integer NOT NULL DEFAULT 336 CHECK (first_hours > 0),
    ADD COLUMN top_hours integer NOT NULL DEFAULT 576 CHECK (top_hours > first_hours);

-- 同一种子同时只允许一条活跃认领（跨月可续），作废或结算后放开。
ALTER TABLE economy.zero_seed_rescues
    DROP CONSTRAINT zero_seed_rescues_month_start_torrent_id_key;

CREATE UNIQUE INDEX zero_seed_rescues_active_torrent
    ON economy.zero_seed_rescues (torrent_id)
    WHERE settled_at IS NULL AND cancelled_at IS NULL;

CREATE INDEX zero_seed_rescues_idle_scan
    ON economy.zero_seed_rescues (starts_at, id)
    WHERE settled_at IS NULL AND cancelled_at IS NULL;

-- 存量未结算记录：窗口终点从「自然月末」改为「认领日 + 24 天」，档位快照改成新阈值。
UPDATE economy.zero_seed_rescues
SET month_end   = claimed_at + make_interval(days => 24),
    window_days = 24,
    first_hours = 280,
    top_hours   = 480,
    minimum_hours = 280
WHERE settled_at IS NULL AND cancelled_at IS NULL;

-- 策略文档补齐新参数；旧字段保留用于展示与兼容。
UPDATE economy.reseed_bounty_settings
SET document = document || jsonb_build_object(
        'rescue_window_days', 24,
        'rescue_idle_grace_hours', 72,
        'rescue_first_hours', 280,
        'rescue_top_hours', 480,
        'rescue_ban_after_cancels', 3)
WHERE singleton;

-- 额度口径由「自然月」改为「任意连续 30 天」，金额档位统一到 2000/5000：
-- 已部署的库不会重跑建表迁移，旧默认 4000/10000 必须在这里对齐；
-- 管理员已自行调整过金额的实例不动。
UPDATE economy.reseed_bounty_settings
SET document = document || jsonb_build_object(
        'rescue_first_magic', 2000,
        'rescue_top_magic', 5000)
WHERE singleton
  AND (document->>'rescue_first_magic')::int = 4000
  AND (document->>'rescue_top_magic')::int = 10000;

-- 请求补种下线：策略表为 append-only，新增一版关闭记录。
INSERT INTO economy.reseed_reward_policies (revision, enabled, required_hours, magic_amount, issued_at)
SELECT 3, false, required_hours, magic_amount, clock_timestamp()
FROM economy.reseed_reward_policies
WHERE revision = 2
ON CONFLICT (revision) DO NOTHING;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM economy.zero_seed_rescues WHERE cancelled_at IS NOT NULL) THEN
        RAISE EXCEPTION 'rescue cancellation history exists; roll forward';
    END IF;
END
$$;
-- +goose StatementEnd
DROP INDEX IF EXISTS economy.zero_seed_rescues_idle_scan;
DROP INDEX IF EXISTS economy.zero_seed_rescues_active_torrent;
ALTER TABLE economy.zero_seed_rescues
    DROP COLUMN IF EXISTS top_hours,
    DROP COLUMN IF EXISTS first_hours,
    DROP COLUMN IF EXISTS window_days,
    DROP COLUMN IF EXISTS cancel_reason,
    DROP COLUMN IF EXISTS cancelled_at;
ALTER TABLE economy.zero_seed_rescues
    ADD CONSTRAINT zero_seed_rescues_month_start_torrent_id_key UNIQUE (month_start, torrent_id);
