-- +goose Up

-- 清理初版「按天计奖励」时代遗留、改版后从未参与判定的三个字段。
-- 语义已由 rescue_first_hours / rescue_top_hours（累计小时分档）取代，
-- 保留只会在后台和契约里制造「两套门槛」的误解。
ALTER TABLE economy.zero_seed_rescues
    DROP CONSTRAINT IF EXISTS zero_seed_rescues_check,
    DROP CONSTRAINT IF EXISTS zero_seed_rescues_first_days_check,
    DROP CONSTRAINT IF EXISTS zero_seed_rescues_minimum_hours_check,
    DROP COLUMN minimum_hours,
    DROP COLUMN first_days,
    DROP COLUMN top_days;

UPDATE economy.reseed_bounty_settings
SET document = document - 'rescue_minimum_hours' - 'rescue_first_days' - 'rescue_top_days'
WHERE singleton;

-- 0 种救援每月认领额度覆盖：可按角色（保种组）或按单个用户放宽，
-- 查不到覆盖时回退到策略文档的 rescue_monthly_limit。
CREATE TABLE economy.reseed_rescue_quota_overrides (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid REFERENCES identity.users (id) ON DELETE CASCADE,
    role_id text REFERENCES authz.roles (id) ON DELETE CASCADE,
    monthly_limit integer NOT NULL CHECK (monthly_limit BETWEEN 1 AND 1000),
    note text,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((user_id IS NULL) <> (role_id IS NULL)),
    UNIQUE (user_id),
    UNIQUE (role_id)
);

CREATE INDEX reseed_rescue_quota_overrides_role_idx
    ON economy.reseed_rescue_quota_overrides (role_id)
    WHERE role_id IS NOT NULL;

-- 保种组：一个可分配的角色 + 一条每月 10 个的默认覆盖。
INSERT INTO authz.roles (id, name, description, assignable)
VALUES ('seeding_keeper', '保种组', '0 种救援每月认领额度可单独放宽（默认 10 个）', true)
ON CONFLICT (id) DO NOTHING;

INSERT INTO economy.reseed_rescue_quota_overrides (role_id, monthly_limit, note)
VALUES ('seeding_keeper', 10, '保种组每月 0 种救援认领额度')
ON CONFLICT (role_id) DO NOTHING;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM economy.reseed_rescue_quota_overrides) THEN
        RAISE EXCEPTION 'rescue quota overrides exist; roll forward';
    END IF;
END
$$;
-- +goose StatementEnd

DROP INDEX IF EXISTS economy.reseed_rescue_quota_overrides_role_idx;
DROP TABLE IF EXISTS economy.reseed_rescue_quota_overrides;
-- seeding_keeper 角色定义保留不删：一旦有成员被授予该角色，
-- authz.grants 的外键是 ON DELETE RESTRICT，回滚时不该连带破坏授权链。
-- 角色本身是纯元数据，留着不影响旧版代码。

ALTER TABLE economy.zero_seed_rescues
    ADD COLUMN minimum_hours integer NOT NULL DEFAULT 280 CHECK (minimum_hours > 0),
    ADD COLUMN first_days integer NOT NULL DEFAULT 14 CHECK (first_days > 0),
    ADD COLUMN top_days integer NOT NULL DEFAULT 21;
ALTER TABLE economy.zero_seed_rescues
    ALTER COLUMN minimum_hours DROP DEFAULT,
    ALTER COLUMN first_days DROP DEFAULT,
    ALTER COLUMN top_days DROP DEFAULT,
    ADD CONSTRAINT zero_seed_rescues_check CHECK (top_days > first_days);
