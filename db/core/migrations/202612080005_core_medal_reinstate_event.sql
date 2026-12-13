-- +goose Up
-- Allow the staff "restore wear" transition to be recorded as its own
-- immutable lifecycle event kind, distinct from staff_revoke.
ALTER TABLE economy.medal_lifecycle_events
    DROP CONSTRAINT medal_lifecycle_events_event_kind_check;

ALTER TABLE economy.medal_lifecycle_events
    ADD CONSTRAINT medal_lifecycle_events_event_kind_check
    CHECK (event_kind = ANY (ARRAY[
        'workgroup_join'::text, 'workgroup_leave'::text,
        'staff_revoke'::text, 'medal_reinstate'::text
    ]));

-- +goose Down
-- NOTE: dropping this migration while medal_reinstate rows still exist will
-- fail the CHECK re-add.  Archive those events before rolling back.
ALTER TABLE economy.medal_lifecycle_events
    DROP CONSTRAINT medal_lifecycle_events_event_kind_check;

ALTER TABLE economy.medal_lifecycle_events
    ADD CONSTRAINT medal_lifecycle_events_event_kind_check
    CHECK (event_kind = ANY (ARRAY[
        'workgroup_join'::text, 'workgroup_leave'::text, 'staff_revoke'::text
    ]));
