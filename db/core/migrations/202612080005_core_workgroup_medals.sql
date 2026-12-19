-- +goose Up

-- Workgroup medals move from entitlement-only to a real holding lifecycle:
-- joining grants a holding, leaving marks it commemorative.  A commemorative
-- holding is kept for sentiment but grants no benefit and cannot be worn.
ALTER TABLE economy.user_medals
    DROP CONSTRAINT user_medals_state_check;
ALTER TABLE economy.user_medals
    ADD CONSTRAINT user_medals_state_check
    CHECK (state IN ('owned', 'wearing', 'commemorative'));

-- Links a medal definition to the workgroup kind that grants it.  A definition
-- whose acquisition_method is 'workgroup' but has no mapping stays visible but
-- is not auto-granted, so existing definitions are unaffected.
ALTER TABLE economy.medal_definitions
    ADD COLUMN workgroup_kind text CHECK (
        workgroup_kind IS NULL OR workgroup_kind ~ '^[a-z][a-z0-9_-]{0,19}$'
    );

CREATE UNIQUE INDEX medal_definitions_workgroup_kind_idx
    ON economy.medal_definitions (workgroup_kind)
    WHERE workgroup_kind IS NOT NULL;

-- Append-only lifecycle audit: grants on join, commemorations on leave and
-- staff revocations all leave an immutable record.
CREATE TABLE economy.medal_lifecycle_events (
    event_id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES identity.users (id) ON DELETE RESTRICT,
    medal_id bigint NOT NULL REFERENCES economy.medal_definitions (id) ON DELETE RESTRICT,
    user_medal_id bigint NOT NULL REFERENCES economy.user_medals (id) ON DELETE RESTRICT,
    event_kind text NOT NULL CHECK (
        event_kind IN ('workgroup_join', 'workgroup_leave', 'staff_revoke')
    ),
    actor_id uuid REFERENCES identity.users (id) ON DELETE RESTRICT,
    reason text NOT NULL CHECK (char_length(btrim(reason)) BETWEEN 1 AND 500),
    occurred_at timestamptz NOT NULL
);

CREATE INDEX medal_lifecycle_events_user_recent_idx
    ON economy.medal_lifecycle_events (user_id, occurred_at DESC, event_id);

CREATE TRIGGER medal_lifecycle_events_immutable
BEFORE UPDATE OR DELETE ON economy.medal_lifecycle_events
FOR EACH ROW EXECUTE FUNCTION migration.reject_append_only_mutation();

REVOKE ALL ON economy.medal_lifecycle_events FROM PUBLIC;

-- Staff look up a user's holdings and revoke a medal from the user sheet.
INSERT INTO authz.permissions (
    action, description, risk_level, relationship, credential_audience, grantable, discoverable
) VALUES
    ('economy.medal.revoke', '收回指定用户的勋章并转为纪念态', 'high', 'none', 'staff-session', true, true);

INSERT INTO authz.role_permissions (role_id, action)
VALUES ('site_admin', 'economy.medal.revoke');

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM economy.medal_lifecycle_events) THEN
        RAISE EXCEPTION 'medal lifecycle events must be preserved';
    END IF;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER medal_lifecycle_events_immutable ON economy.medal_lifecycle_events;
DROP TABLE economy.medal_lifecycle_events;
DROP INDEX economy.medal_definitions_workgroup_kind_idx;
ALTER TABLE economy.medal_definitions DROP COLUMN workgroup_kind;
DELETE FROM authz.role_permissions WHERE action = 'economy.medal.revoke';
DELETE FROM authz.permissions WHERE action = 'economy.medal.revoke';
ALTER TABLE economy.user_medals
    DROP CONSTRAINT user_medals_state_check;
ALTER TABLE economy.user_medals
    ADD CONSTRAINT user_medals_state_check
    CHECK (state IN ('owned', 'wearing'));
