-- +goose Up
-- Record restoration and successful no-op revoke requests in the lifecycle audit.
-- A no-op keeps the original revoke receipt time as well as its own request time.
ALTER TABLE economy.medal_lifecycle_events
    DROP CONSTRAINT medal_lifecycle_events_event_kind_check;

ALTER TABLE economy.medal_lifecycle_events
    ADD COLUMN revoke_receipt_at timestamptz,
    ADD CONSTRAINT medal_lifecycle_events_event_kind_check
        CHECK (event_kind IN ('workgroup_join', 'workgroup_leave', 'staff_revoke', 'medal_reinstate', 'staff_revoke_noop')),
    ADD CONSTRAINT medal_lifecycle_events_revoke_receipt_check
        CHECK ((event_kind = 'staff_revoke_noop') = (revoke_receipt_at IS NOT NULL));

-- +goose Down
-- Restores and no-op receipts require a forward migration once recorded.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM economy.medal_lifecycle_events WHERE event_kind IN ('medal_reinstate', 'staff_revoke_noop')) THEN
        RAISE EXCEPTION 'medal lifecycle events must be preserved';
    END IF;
END;
$$;
-- +goose StatementEnd
ALTER TABLE economy.medal_lifecycle_events
    DROP CONSTRAINT medal_lifecycle_events_event_kind_check,
    DROP CONSTRAINT medal_lifecycle_events_revoke_receipt_check,
    DROP COLUMN revoke_receipt_at;

ALTER TABLE economy.medal_lifecycle_events
    ADD CONSTRAINT medal_lifecycle_events_event_kind_check
    CHECK (event_kind = ANY (ARRAY[
        'workgroup_join'::text, 'workgroup_leave'::text, 'staff_revoke'::text
    ]));
