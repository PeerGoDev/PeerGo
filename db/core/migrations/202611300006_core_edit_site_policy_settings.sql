-- +goose Up

ALTER TABLE ratio_watch.policy_revisions
    DROP CONSTRAINT policy_revisions_check,
    ADD CONSTRAINT ratio_policy_effective_after_recording CHECK (effective_at >= created_at);

ALTER TABLE newcomer.policy_revisions
    DROP CONSTRAINT policy_revisions_check2,
    ADD CONSTRAINT newcomer_policy_issuance CHECK (
        (source_kind = 'opening'
            AND request_id IS NULL AND actor_id IS NULL AND authorization_decision_id IS NULL)
        OR
        (source_kind = 'staff'
            AND request_id IS NOT NULL AND actor_id IS NOT NULL AND authorization_decision_id IS NOT NULL
            AND effective_at >= created_at
            AND effective_at <= created_at + interval '365 days')
    );

ALTER TABLE progression.level_policy_revisions
    DROP CONSTRAINT level_policy_revisions_effective_at_key;
ALTER TABLE progression.contribution_experience_policy_revisions
    DROP CONSTRAINT contribution_experience_policy_revisions_effective_from_key,
    ADD COLUMN automatic_activation boolean NOT NULL DEFAULT false;
ALTER TABLE economy.seeding_reward_policy_revisions
    DROP CONSTRAINT seeding_reward_policy_revisions_effective_from_key,
    ADD COLUMN automatic_activation boolean NOT NULL DEFAULT false;
ALTER TABLE economy.attendance_policy_revisions
    DROP CONSTRAINT attendance_policy_revisions_effective_from_key;

-- Already published rows remain immutable. A later edit can use the same
-- upcoming accounting boundary without postponing it to another period.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION economy.require_attendance_policy_append()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    latest_effective_from timestamptz;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('peergo-attendance-policy-v1', 0));
    SELECT max(effective_from) INTO latest_effective_from FROM economy.attendance_policy_revisions;
    IF NEW.effective_from < latest_effective_from OR
        (NEW.effective_from = latest_effective_from AND NEW.effective_from <= clock_timestamp()) THEN
        RAISE EXCEPTION 'attendance policy boundary is no longer editable';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION economy.require_seeding_reward_policy_append()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    latest_effective_from timestamptz;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('peergo-seeding-reward-policy-v1', 0));
    SELECT max(effective_from) INTO latest_effective_from FROM economy.seeding_reward_policy_revisions;
    IF NEW.effective_from <= latest_effective_from
        AND (NOT NEW.automatic_activation OR NEW.effective_from <= clock_timestamp()) THEN
        RAISE EXCEPTION 'seeding reward policy boundary is no longer editable';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION progression.require_contribution_experience_policy_append()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    latest_effective_from timestamptz;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('peergo-contribution-experience-policy-v1', 0));
    SELECT max(effective_from) INTO latest_effective_from FROM progression.contribution_experience_policy_revisions;
    IF NEW.effective_from <= latest_effective_from
        AND (NOT NEW.automatic_activation OR NEW.effective_from <= clock_timestamp()) THEN
        RAISE EXCEPTION 'contribution experience policy boundary is no longer editable';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down

ALTER TABLE economy.attendance_policy_revisions
    ADD CONSTRAINT attendance_policy_revisions_effective_from_key UNIQUE (effective_from);
ALTER TABLE economy.seeding_reward_policy_revisions
    ADD CONSTRAINT seeding_reward_policy_revisions_effective_from_key UNIQUE (effective_from),
    DROP COLUMN automatic_activation;
ALTER TABLE progression.contribution_experience_policy_revisions
    ADD CONSTRAINT contribution_experience_policy_revisions_effective_from_key UNIQUE (effective_from),
    DROP COLUMN automatic_activation;
ALTER TABLE progression.level_policy_revisions
    ADD CONSTRAINT level_policy_revisions_effective_at_key UNIQUE (effective_at);

ALTER TABLE newcomer.policy_revisions
    DROP CONSTRAINT newcomer_policy_issuance,
    ADD CONSTRAINT policy_revisions_check2 CHECK (
        (source_kind = 'opening'
            AND request_id IS NULL AND actor_id IS NULL AND authorization_decision_id IS NULL)
        OR
        (source_kind = 'staff'
            AND request_id IS NOT NULL AND actor_id IS NOT NULL AND authorization_decision_id IS NOT NULL
            AND effective_at >= created_at + interval '5 minutes'
            AND effective_at <= created_at + interval '365 days')
    );

ALTER TABLE ratio_watch.policy_revisions
    DROP CONSTRAINT ratio_policy_effective_after_recording,
    ADD CONSTRAINT policy_revisions_check CHECK (effective_at >= created_at + interval '5 minutes');

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION economy.require_attendance_policy_append()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    latest_effective_from timestamptz;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('peergo-attendance-policy-v1', 0));
    SELECT max(effective_from) INTO latest_effective_from FROM economy.attendance_policy_revisions;
    IF NEW.effective_from <= latest_effective_from THEN
        RAISE EXCEPTION 'attendance policy timeline must append after %', latest_effective_from;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION economy.require_seeding_reward_policy_append()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    latest_effective_from timestamptz;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('peergo-seeding-reward-policy-v1', 0));
    SELECT max(effective_from) INTO latest_effective_from FROM economy.seeding_reward_policy_revisions;
    IF NEW.effective_from <= latest_effective_from THEN
        RAISE EXCEPTION 'seeding reward policy timeline must append after %', latest_effective_from;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION progression.require_contribution_experience_policy_append()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    latest_effective_from timestamptz;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('peergo-contribution-experience-policy-v1', 0));
    SELECT max(effective_from) INTO latest_effective_from FROM progression.contribution_experience_policy_revisions;
    IF NEW.effective_from <= latest_effective_from THEN
        RAISE EXCEPTION 'contribution experience policy timeline must append after %', latest_effective_from;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
