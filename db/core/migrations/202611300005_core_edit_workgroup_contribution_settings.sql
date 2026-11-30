-- +goose Up

ALTER TABLE workgroups.contribution_policy_revisions
    DROP CONSTRAINT contribution_policy_replacement_scope,
    ADD CONSTRAINT contribution_policy_replacement_scope CHECK (
        replaces_revision IS NULL OR (source_kind = 'staff' AND replaces_revision < revision)
    );
DROP INDEX workgroups.contribution_policy_single_replacement;
CREATE UNIQUE INDEX contribution_policy_single_replacement
    ON workgroups.contribution_policy_revisions (group_kind, replaces_revision, effective_from)
    WHERE replaces_revision IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION workgroups.require_contribution_policy_append()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    last_revision bigint;
    last_month timestamptz;
    based_on bigint;
    actual_time timestamptz;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended(
        'peergo-workgroup-contribution-policy:' || NEW.group_kind, 0
    ));
    SELECT max(revision), max(effective_from)
    INTO last_revision, last_month
    FROM workgroups.contribution_policy_revisions
    WHERE group_kind = NEW.group_kind;

    IF last_revision IS NOT NULL AND NEW.revision <> last_revision + 1 THEN
        RAISE EXCEPTION 'workgroup contribution policy must append in order';
    END IF;

    actual_time := clock_timestamp();
    IF NEW.replaces_revision IS NULL THEN
        IF NEW.effective_from <= last_month THEN
            RAISE EXCEPTION 'workgroup contribution policy must append in order';
        END IF;
        RETURN NEW;
    END IF;

    IF NEW.effective_from = date_trunc('month', NEW.created_at, 'UTC')
        AND NEW.effective_from = date_trunc('month', actual_time, 'UTC') THEN
        SELECT revision INTO based_on
        FROM workgroups.contribution_policy_revisions
        WHERE group_kind = NEW.group_kind AND effective_from <= actual_time
        ORDER BY effective_from DESC, revision DESC
        LIMIT 1;
    ELSIF NEW.effective_from > actual_time AND NEW.effective_from > NEW.created_at THEN
        SELECT revision INTO based_on
        FROM workgroups.contribution_policy_revisions
        WHERE group_kind = NEW.group_kind AND effective_from = NEW.effective_from
        ORDER BY revision DESC
        LIMIT 1;
    END IF;

    IF NEW.replaces_revision IS DISTINCT FROM based_on THEN
        RAISE EXCEPTION 'workgroup contribution policy is no longer editable';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM workgroups.contribution_policy_revisions
        WHERE replaces_revision IS NOT NULL
          AND (group_kind <> 'review' OR effective_from <= created_at)
    ) THEN
        RAISE EXCEPTION 'workgroup contribution settings changes must be preserved';
    END IF;
END;
$$;
-- +goose StatementEnd

ALTER TABLE workgroups.contribution_policy_revisions
    DROP CONSTRAINT contribution_policy_replacement_scope,
    ADD CONSTRAINT contribution_policy_replacement_scope CHECK (
        replaces_revision IS NULL OR
        (group_kind = 'review' AND source_kind = 'staff' AND replaces_revision < revision)
    );
DROP INDEX workgroups.contribution_policy_single_replacement;
CREATE UNIQUE INDEX contribution_policy_single_replacement
    ON workgroups.contribution_policy_revisions (group_kind, replaces_revision)
    WHERE replaces_revision IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION workgroups.require_contribution_policy_append()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    last_revision bigint;
    last_month timestamptz;
    scheduled_revision bigint;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended(
        'peergo-workgroup-contribution-policy:' || NEW.group_kind, 0
    ));
    SELECT max(revision), max(effective_from)
    INTO last_revision, last_month
    FROM workgroups.contribution_policy_revisions
    WHERE group_kind = NEW.group_kind;

    IF last_revision IS NOT NULL AND NEW.revision <> last_revision + 1 THEN
        RAISE EXCEPTION 'workgroup contribution policy must append in order';
    END IF;
    IF NEW.replaces_revision IS NULL THEN
        IF NEW.effective_from <= last_month THEN
            RAISE EXCEPTION 'workgroup contribution policy must append in order';
        END IF;
    ELSE
        SELECT revision INTO scheduled_revision
        FROM workgroups.contribution_policy_revisions
        WHERE group_kind = NEW.group_kind AND effective_from = NEW.effective_from
        ORDER BY revision DESC
        LIMIT 1;
        IF NEW.effective_from <= clock_timestamp()
            OR NEW.effective_from <= NEW.created_at
            OR NEW.replaces_revision IS DISTINCT FROM scheduled_revision THEN
            RAISE EXCEPTION 'workgroup contribution policy is no longer editable';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
