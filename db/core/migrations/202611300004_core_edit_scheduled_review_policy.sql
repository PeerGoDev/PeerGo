-- +goose Up

ALTER TABLE workgroups.contribution_policy_revisions
    DROP CONSTRAINT contribution_policy_revisions_group_kind_effective_from_key,
    ADD COLUMN replaces_revision bigint,
    ADD CONSTRAINT contribution_policy_replacement_scope CHECK (
        replaces_revision IS NULL OR
        (group_kind = 'review' AND source_kind = 'staff' AND replaces_revision < revision)
    ),
    ADD CONSTRAINT contribution_policy_replacement_parent FOREIGN KEY (group_kind, replaces_revision)
        REFERENCES workgroups.contribution_policy_revisions (group_kind, revision);

CREATE UNIQUE INDEX contribution_policy_first_revision_per_month
    ON workgroups.contribution_policy_revisions (group_kind, effective_from)
    WHERE replaces_revision IS NULL;
CREATE UNIQUE INDEX contribution_policy_single_replacement
    ON workgroups.contribution_policy_revisions (group_kind, replaces_revision)
    WHERE replaces_revision IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION workgroups.require_contribution_policy_append()
RETURNS trigger
LANGUAGE plpgsql
AS $$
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

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM workgroups.contribution_policy_revisions WHERE replaces_revision IS NOT NULL) THEN
        RAISE EXCEPTION 'scheduled workgroup contribution policy edits must be preserved';
    END IF;
END;
$$;
-- +goose StatementEnd

DROP INDEX workgroups.contribution_policy_single_replacement;
DROP INDEX workgroups.contribution_policy_first_revision_per_month;
ALTER TABLE workgroups.contribution_policy_revisions
    DROP CONSTRAINT contribution_policy_replacement_parent,
    DROP CONSTRAINT contribution_policy_replacement_scope,
    DROP COLUMN replaces_revision,
    ADD CONSTRAINT contribution_policy_revisions_group_kind_effective_from_key UNIQUE (group_kind, effective_from);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION workgroups.require_contribution_policy_append()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    latest_revision bigint;
    latest_effective_from timestamptz;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended(
        'peergo-workgroup-contribution-policy:' || NEW.group_kind, 0
    ));
    SELECT revision, effective_from
    INTO latest_revision, latest_effective_from
    FROM workgroups.contribution_policy_revisions
    WHERE group_kind = NEW.group_kind
    ORDER BY revision DESC
    LIMIT 1;
    IF latest_revision IS NOT NULL AND (
        NEW.revision <> latest_revision + 1
        OR NEW.effective_from <= latest_effective_from
    ) THEN
        RAISE EXCEPTION 'workgroup contribution policy must append in order';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
