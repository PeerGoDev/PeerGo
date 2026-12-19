-- +goose Up
INSERT INTO economy.magic_accounts (id, account_kind, account_code, balance, version, updated_at)
VALUES ('00000000-0000-7000-8000-000000000018', 'system', 'system:pool:reseed_bounty', 0, 1, clock_timestamp()),
       ('00000000-0000-7000-8000-000000000019', 'system', 'system:escrow:reseed_bounty', 0, 1, clock_timestamp());

CREATE TABLE economy.reseed_bounty_settings (
    singleton boolean PRIMARY KEY CHECK (singleton),
    document jsonb NOT NULL CHECK (jsonb_typeof(document) = 'object'),
    trial_started_at timestamptz,
    pool_initialized boolean NOT NULL DEFAULT false
);

INSERT INTO economy.reseed_bounty_settings (singleton, document) VALUES (true, '{
  "enabled": true, "official_bounty_enabled": false,
  "seeding_hours": 72, "continuation_days": 7, "acceptance_days": 7, "fee_percent": 8,
  "maximum_magic": 5000, "publish_per_week": 2, "accept_per_month": 5,
  "pool_initial_magic": 30000, "pool_maximum_magic": 90000, "trial_months": 3,
  "survival_days": 30, "target_pool_magic": 20000, "target_completion_percent": 70,
  "target_survival_percent": 60,
  "rescue_enabled": true, "rescue_monthly_limit": 5, "rescue_minimum_hours": 168,
  "rescue_first_days": 14, "rescue_first_magic": 2000,
  "rescue_top_days": 21, "rescue_top_magic": 5000,
  "suggested_amounts": [
    {"upper_gib": 5, "minimum": 200, "maximum": 500},
    {"upper_gib": 20, "minimum": 500, "maximum": 1000},
    {"upper_gib": 50, "minimum": 1000, "maximum": 2000},
    {"upper_gib": 0, "minimum": 2000, "maximum": 3000}
  ]
}');

CREATE TABLE economy.reseed_bounty_settings_log (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_id uuid NOT NULL REFERENCES identity.users(id),
    decision_id uuid NOT NULL,
    before_document jsonb NOT NULL,
    after_document jsonb NOT NULL,
    changed_at timestamptz NOT NULL
);

CREATE TRIGGER reseed_bounty_settings_log_immutable
BEFORE UPDATE OR DELETE ON economy.reseed_bounty_settings_log
FOR EACH ROW EXECUTE FUNCTION migration.reject_append_only_mutation();

CREATE TABLE economy.reseed_bounties (
    id uuid PRIMARY KEY,
    torrent_id bigint NOT NULL REFERENCES torrents.torrents(id),
    publisher_id uuid NOT NULL REFERENCES identity.users(id),
    channel text NOT NULL CHECK (channel IN ('member','official')),
    amount bigint NOT NULL CHECK (amount>0),
    fee bigint NOT NULL CHECK (fee>=0),
    seeding_hours integer NOT NULL CHECK (seeding_hours>0),
    continuation_days integer NOT NULL CHECK (continuation_days>=0),
    acceptance_days integer NOT NULL CHECK (acceptance_days>0),
    survival_days integer NOT NULL CHECK (survival_days>0),
    created_at timestamptz NOT NULL,
    accept_until timestamptz NOT NULL CHECK (accept_until>created_at),
    state text NOT NULL DEFAULT 'open' CHECK (state IN ('open','paid','refunded')),
    next_window timestamptz NOT NULL,
    uploader_id uuid NOT NULL REFERENCES identity.users(id),
    size_bytes bigint NOT NULL,
    category_id text NOT NULL,
    zero_since timestamptz,
    first_seeded_at timestamptz,
    closed_at timestamptz,
    survived boolean,
    winner_id uuid REFERENCES identity.users(id),
    is_cross_seed boolean NOT NULL DEFAULT false,
    excluded_from_trial boolean NOT NULL DEFAULT false,
    decision_id uuid NOT NULL,
    funding_transaction_id uuid NOT NULL UNIQUE REFERENCES economy.magic_transactions(id),
    closing_transaction_id uuid UNIQUE REFERENCES economy.magic_transactions(id),
    CHECK ((state='paid')=(winner_id IS NOT NULL)),
    CHECK ((state='open')=(closed_at IS NULL)),
    CHECK ((state='open')=(closing_transaction_id IS NULL))
);

CREATE UNIQUE INDEX reseed_bounties_open_torrent ON economy.reseed_bounties(torrent_id) WHERE state='open';
CREATE INDEX reseed_bounties_publisher_time ON economy.reseed_bounties(publisher_id, created_at DESC);
CREATE INDEX reseed_bounties_open_window ON economy.reseed_bounties(next_window, id) WHERE state='open';

CREATE TABLE economy.reseed_bounty_claims (
    bounty_id uuid NOT NULL REFERENCES economy.reseed_bounties(id),
    user_id uuid NOT NULL REFERENCES identity.users(id),
    accepted_at timestamptz NOT NULL,
    starts_at timestamptz NOT NULL,
    start_by timestamptz NOT NULL,
    consecutive_hours integer NOT NULL DEFAULT 0 CHECK (consecutive_hours>=0),
    failed_at timestamptz,
    is_self_claim boolean NOT NULL,
    decision_id uuid NOT NULL,
    PRIMARY KEY (bounty_id,user_id)
);
CREATE INDEX reseed_bounty_claims_user_time ON economy.reseed_bounty_claims(user_id, accepted_at DESC);

CREATE TABLE economy.zero_seed_rescues (
    id uuid PRIMARY KEY,
    torrent_id bigint NOT NULL REFERENCES torrents.torrents(id),
    user_id uuid NOT NULL REFERENCES identity.users(id),
    month_start timestamptz NOT NULL,
    month_end timestamptz NOT NULL,
    claimed_at timestamptz NOT NULL,
    starts_at timestamptz NOT NULL,
    minimum_hours integer NOT NULL CHECK (minimum_hours>0),
    first_days integer NOT NULL CHECK (first_days>0),
    first_magic bigint NOT NULL CHECK (first_magic>0),
    top_days integer NOT NULL CHECK (top_days>first_days),
    top_magic bigint NOT NULL CHECK (top_magic>first_magic),
    decision_id uuid NOT NULL,
    settled_at timestamptz,
    reward bigint NOT NULL DEFAULT 0 CHECK (reward>=0),
    transaction_id uuid UNIQUE REFERENCES economy.magic_transactions(id),
    UNIQUE (month_start,torrent_id),
    CHECK (claimed_at>=month_start AND claimed_at<month_end AND starts_at>=claimed_at),
    CHECK ((reward>0)=(transaction_id IS NOT NULL))
);
CREATE INDEX zero_seed_rescues_user_month ON economy.zero_seed_rescues(user_id,month_start DESC);
CREATE INDEX zero_seed_rescues_unsettled ON economy.zero_seed_rescues(month_end,id) WHERE settled_at IS NULL;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM economy.reseed_bounties)
       OR EXISTS (SELECT 1 FROM economy.zero_seed_rescues)
       OR EXISTS (SELECT 1 FROM economy.reseed_bounty_settings WHERE pool_initialized) THEN
        RAISE EXCEPTION 'reseed bounty ledger activity exists; roll forward';
    END IF;
END $$;
-- +goose StatementEnd
DROP TABLE economy.zero_seed_rescues, economy.reseed_bounty_claims, economy.reseed_bounties,
    economy.reseed_bounty_settings_log, economy.reseed_bounty_settings;
DELETE FROM economy.magic_accounts WHERE id IN ('00000000-0000-7000-8000-000000000018','00000000-0000-7000-8000-000000000019');
