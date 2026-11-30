-- +goose Up

ALTER TABLE workgroups.payroll_policies
    ADD COLUMN retention_hours integer NOT NULL DEFAULT 0 CHECK (retention_hours BETWEEN 0 AND 744),
    ADD COLUMN retention_slots integer NOT NULL DEFAULT 0 CHECK (retention_slots BETWEEN 0 AND 20),
    ADD COLUMN retention_first_id bigint NOT NULL DEFAULT 0 CHECK (retention_first_id >= 0),
    ADD COLUMN retention_last_id bigint NOT NULL DEFAULT 0 CHECK (retention_last_id >= 0),
    ADD CONSTRAINT retention_policy_range CHECK (retention_last_id = 0 OR retention_last_id >= retention_first_id),
    ADD CONSTRAINT retention_policy_fields CHECK (
        (retention_hours = 0 AND retention_slots = 0 AND retention_first_id = 0 AND retention_last_id = 0)
        OR (group_kind = 'retention' AND retention_hours > 0 AND retention_slots > 0)
    );

CREATE TABLE workgroups.retention_selection_opening (
    singleton boolean PRIMARY KEY CHECK (singleton),
    opened_at timestamptz NOT NULL
);
INSERT INTO workgroups.retention_selection_opening VALUES (true, clock_timestamp());

CREATE TABLE workgroups.retention_selections (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    membership_id uuid NOT NULL REFERENCES workgroups.memberships(id),
    torrent_id bigint NOT NULL REFERENCES torrents.torrents(id),
    selected_at timestamptz NOT NULL,
    authorization_decision_id uuid NOT NULL,
    released_at timestamptz,
    release_decision_id uuid,
    keep_release_month boolean,
    release_qualified_hours integer CHECK (release_qualified_hours BETWEEN 1 AND 744),
    CHECK (released_at IS NULL OR released_at >= selected_at),
    CHECK ((released_at IS NULL) = (release_decision_id IS NULL)),
    CHECK ((released_at IS NULL) = (keep_release_month IS NULL)),
    CHECK ((keep_release_month IS TRUE) = (release_qualified_hours IS NOT NULL))
);
CREATE INDEX retention_selections_by_torrent ON workgroups.retention_selections (torrent_id, selected_at);
CREATE INDEX retention_selections_by_member ON workgroups.retention_selections (membership_id, torrent_id, selected_at);

-- A departure or a final removal ends credited intervals, while protecting the
-- seat and earned work for its last month. A voluntary early release can free
-- the seat immediately by giving up credit for that month.
CREATE VIEW workgroups.retention_selection_intervals AS
SELECT selection.id, selection.membership_id, selection.torrent_id, selection.selected_at,
       boundary.ends_at,
       CASE WHEN selection.released_at = boundary.ends_at THEN selection.release_qualified_hours END AS release_hours,
       CASE
         WHEN boundary.ends_at IS NULL THEN NULL
         WHEN boundary.ends_at = (date_trunc('month', boundary.ends_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')
           THEN boundary.ends_at
         WHEN selection.released_at = boundary.ends_at AND NOT selection.keep_release_month
           THEN date_trunc('month', boundary.ends_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
         ELSE (date_trunc('month', boundary.ends_at AT TIME ZONE 'UTC') + interval '1 month') AT TIME ZONE 'UTC'
       END AS held_until
FROM workgroups.retention_selections selection
JOIN torrents.torrents torrent ON torrent.id = selection.torrent_id
LEFT JOIN LATERAL (
    SELECT change.occurred_at
    FROM workgroups.membership_transitions change
    WHERE change.membership_id=selection.membership_id AND change.occurred_at > selection.selected_at
      AND change.to_status <> 'active'
    ORDER BY change.occurred_at, change.state_version, change.id LIMIT 1
) departure ON true
CROSS JOIN LATERAL (
    SELECT least(selection.released_at, departure.occurred_at,
                 CASE WHEN torrent.state='deleted' THEN torrent.state_changed_at END) AS ends_at
) boundary;

REVOKE ALL ON workgroups.retention_selection_opening, workgroups.retention_selections,
    workgroups.retention_selection_intervals FROM PUBLIC;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM workgroups.retention_selections)
       OR EXISTS (SELECT 1 FROM workgroups.payroll_policies WHERE retention_hours <> 0) THEN
        RAISE EXCEPTION 'retention selections and payroll rules must be preserved';
    END IF;
END;
$$;
-- +goose StatementEnd
DROP VIEW workgroups.retention_selection_intervals;
DROP TABLE workgroups.retention_selections, workgroups.retention_selection_opening;
ALTER TABLE workgroups.payroll_policies
    DROP CONSTRAINT retention_policy_fields,
    DROP CONSTRAINT retention_policy_range,
    DROP COLUMN retention_hours,
    DROP COLUMN retention_slots,
    DROP COLUMN retention_first_id,
    DROP COLUMN retention_last_id;
