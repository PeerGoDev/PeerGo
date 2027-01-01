-- +goose Up

-- Sicbo (three dice, big/small) is a real magic game: every stake and payout
-- is a balanced economy ledger transaction. The existing game house account
-- is the counterparty, so no new system account is needed. Rounds last a
-- fixed number of seconds; the seed digest is published when a round opens
-- and the seed itself is revealed only after the draw so anyone can recompute
-- the three dice and confirm the seed was fixed before the first bet.

-- Settle one round: add the sicbo configuration to the versioned settings
-- document and leave an immutable revision explaining the change.
UPDATE economy.magic_store_settings
SET document = jsonb_set(
        document,
        '{sicbo}',
        '{
          "enabled": true,
          "round_seconds": 60,
          "lock_seconds": 3,
          "minimum_bet": 1,
          "maximum_bet": 1000000,
          "daily_bet_limit": 200,
          "rebate_bps": 3000,
          "rebate_workgroup_only": true,
          "title_medals": {
            "daily_god": 0,
            "daily_charity": 0,
            "monthly_god": 0,
            "monthly_charity": 0
          },
          "odds": {
            "big_small_bps": 19500,
            "triple_any_bps": 50000,
            "straight_any_bps": 40000,
            "number_triple_bps": 100000,
            "number_straight_bps": 70000,
            "number_other_bps": 60000
          }
        }'::jsonb,
        true
    ),
    version = version + 1,
    updated_at = clock_timestamp()
WHERE singleton;

INSERT INTO economy.magic_store_settings_revisions (version, document, reason, occurred_at)
SELECT version, document, '新增骰宝游戏：三骰大小、豹子通杀、服务端可验证开奖。', updated_at
FROM economy.magic_store_settings;

-- One open round at a time. The draw instant is fixed when the round opens;
-- the lock instant is draw_at minus the configured lock seconds, after which
-- no new bets are accepted.
CREATE TABLE economy.sicbo_rounds (
    id uuid PRIMARY KEY,
    round_number bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
    status text NOT NULL CHECK (status IN ('open', 'drawn')),
    seed_sha256 bytea NOT NULL CHECK (octet_length(seed_sha256) = 32),
    seed bytea NOT NULL CHECK (octet_length(seed) = 32),
    odds jsonb NOT NULL CHECK (jsonb_typeof(odds) = 'object'),
    opens_at timestamptz NOT NULL,
    lock_at timestamptz NOT NULL,
    draw_at timestamptz NOT NULL,
    dice_small integer CHECK (dice_small BETWEEN 1 AND 6),
    dice_middle integer CHECK (dice_middle BETWEEN 1 AND 6),
    dice_large integer CHECK (dice_large BETWEEN 1 AND 6),
    total_stake bigint NOT NULL DEFAULT 0 CHECK (total_stake >= 0),
    total_payout bigint NOT NULL DEFAULT 0 CHECK (total_payout >= 0),
    bet_count integer NOT NULL DEFAULT 0 CHECK (bet_count >= 0),
    drawn_at timestamptz,
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (lock_at > opens_at AND lock_at <= draw_at),
    CHECK (
        (status = 'open' AND drawn_at IS NULL
            AND dice_small IS NULL AND dice_middle IS NULL AND dice_large IS NULL)
        OR
        (status = 'drawn' AND drawn_at IS NOT NULL
            AND dice_small IS NOT NULL AND dice_middle IS NOT NULL AND dice_large IS NOT NULL)
    )
);

CREATE UNIQUE INDEX sicbo_rounds_single_open_idx
    ON economy.sicbo_rounds ((true)) WHERE status = 'open';

CREATE INDEX sicbo_rounds_recent_idx
    ON economy.sicbo_rounds (round_number DESC) WHERE status = 'drawn' AND bet_count > 0;

-- A bet is the immutable receipt of one stake. odds_bps freezes the payout
-- multiplier agreed at placement so a later settings change never rewrites
-- history. Payout fields are filled by the draw transaction.
CREATE TABLE economy.sicbo_bets (
    id uuid PRIMARY KEY,
    request_id uuid NOT NULL,
    round_id uuid NOT NULL REFERENCES economy.sicbo_rounds (id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES identity.users (id) ON DELETE RESTRICT,
    bet_type text NOT NULL CHECK (bet_type IN ('big', 'small', 'triple', 'straight', 'number')),
    bet_number text CHECK (bet_number IS NULL OR bet_number ~ '^[1-6]{3}$'),
    amount bigint NOT NULL CHECK (amount > 0),
    odds_bps integer NOT NULL CHECK (odds_bps > 0),
    payout bigint CHECK (payout >= 0),
    is_win boolean,
    stake_transaction_id uuid NOT NULL UNIQUE
        REFERENCES economy.magic_transactions (id) ON DELETE RESTRICT,
    payout_transaction_id uuid UNIQUE
        REFERENCES economy.magic_transactions (id) ON DELETE RESTRICT,
    placed_at timestamptz NOT NULL,
    UNIQUE (user_id, request_id),
    UNIQUE (round_id, user_id),
    CHECK ((bet_type = 'number') = (bet_number IS NOT NULL)),
    CHECK (
        (payout IS NULL AND payout_transaction_id IS NULL AND is_win IS NULL)
        OR (payout IS NOT NULL AND payout = 0 AND payout_transaction_id IS NULL AND is_win IS FALSE)
        OR (payout IS NOT NULL AND payout > 0 AND payout_transaction_id IS NOT NULL AND is_win IS TRUE)
    )
);

CREATE INDEX sicbo_bets_time_idx ON economy.sicbo_bets (placed_at DESC);
CREATE INDEX sicbo_bets_user_time_idx ON economy.sicbo_bets (user_id, placed_at DESC);

-- Round state (status, dice, totals) is mutable through the draw, so the round
-- table is intentionally NOT append-only. Bets are immutable receipts except
-- for the single settlement write that fills payout / is_win /
-- payout_transaction_id once the round draws. The guard below forbids deletes
-- and any change to the stake fields, and allows the settlement fields to be
-- populated only once (from NULL to a value).
-- +goose StatementBegin
CREATE FUNCTION migration.sicbo_bets_settle_guard()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.id IS DISTINCT FROM OLD.id
        OR NEW.request_id IS DISTINCT FROM OLD.request_id
        OR NEW.round_id IS DISTINCT FROM OLD.round_id
        OR NEW.user_id IS DISTINCT FROM OLD.user_id
        OR NEW.bet_type IS DISTINCT FROM OLD.bet_type
        OR NEW.bet_number IS DISTINCT FROM OLD.bet_number
        OR NEW.amount IS DISTINCT FROM OLD.amount
        OR NEW.odds_bps IS DISTINCT FROM OLD.odds_bps
        OR NEW.stake_transaction_id IS DISTINCT FROM OLD.stake_transaction_id
        OR NEW.placed_at IS DISTINCT FROM OLD.placed_at
        OR OLD.payout IS NOT NULL
        OR OLD.is_win IS NOT NULL
        OR OLD.payout_transaction_id IS NOT NULL
    THEN
        RAISE EXCEPTION 'sicbo_bets stake fields are immutable and settlement is one-time';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER sicbo_bets_settle_guard
BEFORE UPDATE ON economy.sicbo_bets
FOR EACH ROW EXECUTE FUNCTION migration.sicbo_bets_settle_guard();

CREATE TRIGGER sicbo_bets_no_delete
BEFORE DELETE ON economy.sicbo_bets
FOR EACH ROW EXECUTE FUNCTION migration.reject_append_only_mutation();

REVOKE ALL ON economy.sicbo_rounds FROM PUBLIC;
REVOKE ALL ON economy.sicbo_bets FROM PUBLIC;

-- +goose Down

-- Do not discard a paid stake if a downgrade races a draw. Disable betting
-- and let the runner settle the last round before rolling back.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM economy.sicbo_bets WHERE payout IS NULL) THEN
        RAISE EXCEPTION 'Settle pending sicbo bets before downgrading';
    END IF;
END;
$$;
-- +goose StatementEnd

REVOKE ALL ON economy.sicbo_bets FROM PUBLIC;
REVOKE ALL ON economy.sicbo_rounds FROM PUBLIC;

DROP TRIGGER IF EXISTS sicbo_bets_no_delete ON economy.sicbo_bets;
DROP TRIGGER IF EXISTS sicbo_bets_settle_guard ON economy.sicbo_bets;
DROP FUNCTION IF EXISTS migration.sicbo_bets_settle_guard();
DROP TABLE economy.sicbo_bets;
DROP TABLE economy.sicbo_rounds;

UPDATE economy.magic_store_settings
SET document = document - 'sicbo',
    version = version + 1,
    updated_at = clock_timestamp()
WHERE singleton;

INSERT INTO economy.magic_store_settings_revisions (version, document, reason, occurred_at)
SELECT version, document, '回退骰宝游戏配置，已结算的魔力流水保留。', updated_at
FROM economy.magic_store_settings;
