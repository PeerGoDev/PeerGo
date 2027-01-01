-- +goose Up

-- Denormalize drawn_at onto sicbo_bets so month-board / user-rank / honor /
-- stat / rebate queries can range-scan bets directly by their settlement
-- instant instead of full-table-scanning sicbo_bets and hash-joining
-- sicbo_rounds on every page load. drawn_at is written together with payout /
-- is_win / payout_transaction_id in the single settlement transaction, so it
-- is NULL for pending (open-round) bets and non-NULL once the round draws.

ALTER TABLE economy.sicbo_bets
    ADD COLUMN drawn_at timestamptz;

-- Backfill settled bets from their round's drawn_at. The settle guard forbids
-- updating already-settled rows, so disable it for this one-time backfill and
-- re-enable immediately after. (goose runs each migration in one transaction,
-- so any failure rolls back the disable along with everything else.)
ALTER TABLE economy.sicbo_bets DISABLE TRIGGER sicbo_bets_settle_guard;

UPDATE economy.sicbo_bets AS bet
SET drawn_at = round.drawn_at
FROM economy.sicbo_rounds AS round
WHERE round.id = bet.round_id
  AND round.status = 'drawn'
  AND bet.drawn_at IS NULL;

ALTER TABLE economy.sicbo_bets ENABLE TRIGGER sicbo_bets_settle_guard;

-- drawn_at is populated iff the bet is settled (is_win is set), mirroring the
-- existing payout/is_win/payout_transaction_id guard.
ALTER TABLE economy.sicbo_bets
    ADD CONSTRAINT sicbo_bets_drawn_at_settlement_chk
    CHECK ((drawn_at IS NOT NULL) = (is_win IS NOT NULL));

-- Partial index for time-window scans over settled bets. Queries with
-- "bet.drawn_at >= $2" imply drawn_at IS NOT NULL, so the planner uses it.
CREATE INDEX sicbo_bets_drawn_at_idx
    ON economy.sicbo_bets (drawn_at)
    WHERE drawn_at IS NOT NULL;

-- Extend the settlement guard so drawn_at, like payout/is_win, is written once
-- and can never be mutated after settlement.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION migration.sicbo_bets_settle_guard()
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
        OR OLD.drawn_at IS NOT NULL
    THEN
        RAISE EXCEPTION 'sicbo_bets stake fields are immutable and settlement is one-time';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION migration.sicbo_bets_settle_guard()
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

DROP INDEX IF EXISTS economy.sicbo_bets_drawn_at_idx;
ALTER TABLE economy.sicbo_bets DROP CONSTRAINT IF EXISTS sicbo_bets_drawn_at_settlement_chk;
ALTER TABLE economy.sicbo_bets DROP COLUMN IF EXISTS drawn_at;
