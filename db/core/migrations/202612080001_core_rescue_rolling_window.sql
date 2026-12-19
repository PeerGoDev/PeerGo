-- +goose Up

-- 0 种救援改为「认领日 + 滚动窗口 + 按累计做种小时分档」，并引入空闲作废。
-- rule_version 区分创建时的结算规则：1 = 旧版（自然月末 + minimum_hours
-- / first_days / top_days 分档），2 = 新版（滚动窗口 + first_hours / top_hours）。
-- 存量未结算任务一律标为 1，新认领由 ClaimRescue 显式写 2 并附带策略快照。
ALTER TABLE economy.zero_seed_rescues
    ADD COLUMN cancelled_at timestamptz,
    ADD COLUMN cancel_reason text CHECK (cancel_reason IN ('idle')),
    ADD COLUMN window_days integer NOT NULL DEFAULT 24 CHECK (window_days BETWEEN 1 AND 90),
    ADD COLUMN first_hours integer NOT NULL DEFAULT 336 CHECK (first_hours > 0),
    ADD COLUMN top_hours integer NOT NULL DEFAULT 576 CHECK (top_hours > first_hours),
    ADD COLUMN rule_version integer NOT NULL DEFAULT 1 CHECK (rule_version IN (1, 2));

-- 同一种子同时只允许一条活跃认领（跨月可续），作废或结算后放开。
ALTER TABLE economy.zero_seed_rescues
    DROP CONSTRAINT zero_seed_rescues_month_start_torrent_id_key;

CREATE UNIQUE INDEX zero_seed_rescues_active_torrent
    ON economy.zero_seed_rescues (torrent_id)
    WHERE settled_at IS NULL AND cancelled_at IS NULL;

CREATE INDEX zero_seed_rescues_idle_scan
    ON economy.zero_seed_rescues (starts_at, id)
    WHERE settled_at IS NULL AND cancelled_at IS NULL;

-- 存量未结算任务的 month_end、minimum_hours、first_days、top_days 均不改写：
-- 它们按创建时的规则由 settleRescue 的 rule_version=1 分支结算。
-- 新规则只作用于新任务，且数值来自后台设置而非迁移硬编码。

-- 策略文档仅补齐缺失的新参数；管理员已在后台配置过的数值一律保留
-- （jsonb_build_object(...) || document 让既有键优先）。
UPDATE economy.reseed_bounty_settings
SET document = jsonb_build_object(
        'rescue_window_days', 24,
        'rescue_idle_grace_hours', 72,
        'rescue_first_hours', 280,
        'rescue_top_hours', 480,
        'rescue_ban_after_cancels', 3) || document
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
    IF EXISTS (SELECT 1 FROM economy.zero_seed_rescues WHERE rule_version = 2) THEN
        RAISE EXCEPTION 'new-rule rescues exist; roll forward';
    END IF;
END
$$;
-- +goose StatementEnd
DROP INDEX IF EXISTS economy.zero_seed_rescues_idle_scan;
DROP INDEX IF EXISTS economy.zero_seed_rescues_active_torrent;
ALTER TABLE economy.zero_seed_rescues
    DROP COLUMN IF EXISTS rule_version,
    DROP COLUMN IF EXISTS top_hours,
    DROP COLUMN IF EXISTS first_hours,
    DROP COLUMN IF EXISTS window_days,
    DROP COLUMN IF EXISTS cancel_reason,
    DROP COLUMN IF EXISTS cancelled_at;
ALTER TABLE economy.zero_seed_rescues
    ADD CONSTRAINT zero_seed_rescues_month_start_torrent_id_key UNIQUE (month_start, torrent_id);
