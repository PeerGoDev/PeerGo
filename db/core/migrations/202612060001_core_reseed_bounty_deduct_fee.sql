-- +goose Up
-- 补种悬赏：手续费从悬赏额内扣 + 默认连续做种 15 天。
--
-- fee_mode 记录发布时锁定的费率模式，保证历史悬赏按发布时的规则结算：
--   extra  = 历史规则，发布方在悬赏额外承担手续费，接单人全额到账
--   deduct = 新规则，手续费从悬赏额内扣，接单人拿扣除手续费后的金额
-- 存量行默认 extra，新发布的悬赏写入 deduct。
ALTER TABLE economy.reseed_bounties
    ADD COLUMN fee_mode text NOT NULL DEFAULT 'extra'
    CHECK (fee_mode IN ('extra', 'deduct'));

-- 默认达标要求由 3 天 + 7 天续保（10 天）改为 3 天 + 12 天续保（15 天）。
-- 只迁移仍是历史默认值的配置，不覆盖管理员自定义过的设置。
UPDATE economy.reseed_bounty_settings
SET document = jsonb_set(document, '{continuation_days}', '12'::jsonb)
WHERE singleton AND document->>'continuation_days' = '7';

-- +goose Down
UPDATE economy.reseed_bounty_settings
SET document = jsonb_set(document, '{continuation_days}', '7'::jsonb)
WHERE singleton AND document->>'continuation_days' = '12';

ALTER TABLE economy.reseed_bounties DROP COLUMN fee_mode;
