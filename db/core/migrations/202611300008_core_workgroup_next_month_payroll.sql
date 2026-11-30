-- +goose Up

ALTER TABLE workgroups.payroll_policies
    DROP CONSTRAINT payroll_policies_check,
    ADD CONSTRAINT payroll_policies_check CHECK (
        effective_month IN (
            date_trunc('month', configured_at, 'UTC'),
            (date_trunc('month', configured_at AT TIME ZONE 'UTC') + interval '1 month') AT TIME ZONE 'UTC'
        )
    );

-- +goose Down

ALTER TABLE workgroups.payroll_policies
    DROP CONSTRAINT payroll_policies_check,
    ADD CONSTRAINT payroll_policies_check CHECK (
        effective_month = date_trunc('month', configured_at, 'UTC')
    );
