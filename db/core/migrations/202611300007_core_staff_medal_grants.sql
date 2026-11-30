-- +goose Up

INSERT INTO authz.permissions (
    action, description, risk_level, relationship, credential_audience, grantable, discoverable
) VALUES ('economy.medal.grant', '向指定用户手动颁发勋章', 'high', 'none', 'staff-session', true, true);

INSERT INTO authz.role_permissions (role_id, action)
VALUES ('site_admin', 'economy.medal.grant');

CREATE TABLE economy.medal_grants (
    request_id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES identity.users (id) ON DELETE RESTRICT,
    medal_id bigint NOT NULL REFERENCES economy.medal_definitions (id) ON DELETE RESTRICT,
    definition_version bigint NOT NULL CHECK (definition_version > 0),
    user_medal_id bigint NOT NULL REFERENCES economy.user_medals (id) ON DELETE RESTRICT,
    granted_by uuid NOT NULL REFERENCES identity.users (id) ON DELETE RESTRICT,
    authorization_decision_id uuid NOT NULL,
    reason text NOT NULL CHECK (char_length(btrim(reason)) BETWEEN 10 AND 500),
    granted_at timestamptz NOT NULL,
    expires_at timestamptz CHECK (expires_at > granted_at)
);

CREATE INDEX medal_grants_user_recent_idx
    ON economy.medal_grants (user_id, granted_at DESC, request_id);

CREATE TRIGGER medal_grants_immutable
BEFORE UPDATE OR DELETE ON economy.medal_grants
FOR EACH ROW EXECUTE FUNCTION migration.reject_append_only_mutation();

REVOKE ALL ON economy.medal_grants FROM PUBLIC;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM economy.medal_grants) THEN
        RAISE EXCEPTION 'staff medal grant receipts must be preserved';
    END IF;
END;
$$;
-- +goose StatementEnd

DROP TABLE economy.medal_grants;
DELETE FROM authz.role_permissions WHERE action = 'economy.medal.grant';
DELETE FROM authz.permissions WHERE action = 'economy.medal.grant';
