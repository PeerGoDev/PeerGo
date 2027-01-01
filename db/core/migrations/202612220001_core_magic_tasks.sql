-- +goose Up

-- Growth tasks (成长任务): per-member acceptance and claim state. Task
-- definitions live in economy.magic_store_settings.document.tasks and are
-- edited from the staff magic-store settings page; this table only records
-- when a member accepted a task and when its reward was credited. The reward
-- itself is a balanced ledger transaction (type magic_task_reward) whose
-- idempotency key magic-task:<user>:<code>[:<period>] is the source of truth.
-- Monthly tasks use the site-local YYYY-MM period. A one-time task always
-- uses the empty period, so later months cannot revive its reward.
CREATE TABLE economy.magic_task_progress (
    user_id uuid NOT NULL REFERENCES identity.users (id) ON DELETE CASCADE,
    task_code text NOT NULL,
    period text NOT NULL DEFAULT '' CHECK (period = '' OR period ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
    accepted_at timestamptz NOT NULL,
    claimed_at timestamptz,
    reward_transaction_id uuid UNIQUE,
    CHECK ((claimed_at IS NULL) = (reward_transaction_id IS NULL)),
    FOREIGN KEY (reward_transaction_id, user_id)
        REFERENCES economy.magic_ledger_entries (transaction_id, user_id) ON DELETE RESTRICT,
    PRIMARY KEY (user_id, task_code, period)
);

-- +goose Down

DROP TABLE economy.magic_task_progress;

-- A staff edit can have persisted tasks in the settings document. Remove the
-- field on downgrade because older services reject unknown settings fields.
WITH reverted AS (
    UPDATE economy.magic_store_settings
    SET document = document - 'tasks', version = version + 1, updated_at = clock_timestamp()
    WHERE singleton AND document ? 'tasks'
    RETURNING version, document, updated_at
)
INSERT INTO economy.magic_store_settings_revisions (version, document, reason, occurred_at)
SELECT version, document, '回退小游戏任务配置，已领取奖励的魔力流水保留。', updated_at FROM reverted;
