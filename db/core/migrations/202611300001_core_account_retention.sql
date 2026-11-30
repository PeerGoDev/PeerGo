-- +goose Up

INSERT INTO authz.permissions (action, description, risk_level, relationship, credential_audience, grantable, discoverable)
VALUES
    ('account.retention.manage.read', '查看账号保留规则', 'low', 'none', 'staff-session', true, true),
    ('account.retention.protection.purchase.self', '使用自己的魔力值购买账号不活跃保护', 'medium', 'self', 'web-session', true, true),
    ('account.retention.read.self', '查看自己的账号保留与保护状态', 'low', 'self', 'web-session', true, true),
    ('account.retention.update', '配置账号保留、扣费与自动停用规则', 'high', 'none', 'staff-session', true, true);

INSERT INTO authz.role_permissions (role_id, action)
VALUES
    ('site_admin', 'account.retention.manage.read'),
    ('site_admin', 'account.retention.update'),
    ('member', 'account.retention.read.self'),
    ('member', 'account.retention.protection.purchase.self');

INSERT INTO economy.magic_accounts (id, user_id, account_kind, account_code, balance, version, updated_at)
VALUES ('00000000-0000-7000-8000-000000000017', NULL, 'system', 'system:sink:account_retention', 0, 1, now());

CREATE TABLE identity.account_retention_policy (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    version bigint NOT NULL CHECK (version >= 1),
    enabled_since timestamptz,
    reminder_days integer NOT NULL CHECK (reminder_days BETWEEN 1 AND 3649),
    penalty_days integer NOT NULL CHECK (penalty_days BETWEEN 2 AND 3650 AND penalty_days > reminder_days),
    daily_magic integer NOT NULL CHECK (daily_magic BETWEEN 1 AND 1000000000),
    disable_at_zero boolean NOT NULL,
    protection_price integer NOT NULL CHECK (protection_price BETWEEN 0 AND 1000000000),
    protection_days integer NOT NULL CHECK (protection_days BETWEEN 1 AND 3650),
    changed_by uuid REFERENCES identity.users(id),
    authorization_decision_id uuid,
    updated_at timestamptz NOT NULL
);

INSERT INTO identity.account_retention_policy (
    version, reminder_days, penalty_days, daily_magic, disable_at_zero, protection_price, protection_days, updated_at
) VALUES (1, 30, 60, 5000, true, 150000, 60, now());

CREATE TABLE identity.account_retention_state (
    user_id uuid PRIMARY KEY REFERENCES identity.users(id),
    protected_until timestamptz,
    last_penalty_at timestamptz,
    disabled_at timestamptz,
    disabled_version bigint,
    CHECK ((disabled_at IS NULL) = (disabled_version IS NULL))
);

CREATE TABLE identity.account_retention_purchases (
    user_id uuid NOT NULL REFERENCES identity.users(id),
    request_id uuid NOT NULL,
    policy_version bigint NOT NULL,
    protected_until timestamptz NOT NULL,
    magic_transaction_id uuid REFERENCES economy.magic_transactions(id),
    PRIMARY KEY (user_id, request_id)
);

CREATE TABLE identity.account_retention_reminders (
    user_id uuid NOT NULL REFERENCES identity.users(id),
    inactive_since timestamptz NOT NULL,
    next_attempt_at timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    finished_at timestamptz,
    PRIMARY KEY (user_id, inactive_since)
);

CREATE INDEX account_retention_reminders_due_idx ON identity.account_retention_reminders (next_attempt_at)
WHERE finished_at IS NULL;

REVOKE ALL ON identity.account_retention_policy, identity.account_retention_state,
    identity.account_retention_purchases, identity.account_retention_reminders FROM PUBLIC;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM identity.account_retention_state)
       OR EXISTS (SELECT 1 FROM identity.account_retention_purchases)
       OR EXISTS (SELECT 1 FROM identity.account_retention_reminders) THEN
        RAISE EXCEPTION 'account retention history must be preserved';
    END IF;
END;
$$;
-- +goose StatementEnd

DROP TABLE identity.account_retention_reminders, identity.account_retention_purchases,
    identity.account_retention_state, identity.account_retention_policy;
DELETE FROM economy.magic_accounts WHERE id = '00000000-0000-7000-8000-000000000017';
DELETE FROM authz.role_permissions WHERE action IN (
    'account.retention.manage.read', 'account.retention.protection.purchase.self',
    'account.retention.read.self', 'account.retention.update'
);
DELETE FROM authz.permissions WHERE action IN (
    'account.retention.manage.read', 'account.retention.protection.purchase.self',
    'account.retention.read.self', 'account.retention.update'
);
