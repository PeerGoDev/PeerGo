-- +goose Up

UPDATE authz.permissions
SET description = '配置工作组统一月薪与自动发放规则，或确认旧月份工资'
WHERE action = 'workgroup.payroll.issue';

CREATE TABLE workgroups.payroll_policies (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    group_kind text NOT NULL REFERENCES workgroups.definitions(kind),
    effective_month timestamptz NOT NULL,
    amount bigint NOT NULL CHECK (amount BETWEEN 0 AND 1000000),
    minimum_count bigint NOT NULL CHECK (minimum_count BETWEEN 0 AND 100000),
    minimum_bytes bigint NOT NULL CHECK (minimum_bytes >= 0),
    configured_by uuid NOT NULL REFERENCES identity.users(id),
    authorization_decision_id uuid NOT NULL,
    configured_at timestamptz NOT NULL,
    UNIQUE (id, group_kind),
    CHECK (effective_month = date_trunc('month', configured_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
    CHECK (
        (group_kind = 'retention' AND (amount = 0 OR minimum_count > 0))
        OR (group_kind <> 'retention' AND minimum_count = 0 AND minimum_bytes = 0)
    )
);
CREATE INDEX workgroup_payroll_policy_timeline
    ON workgroups.payroll_policies (group_kind, effective_month DESC, id DESC);
CREATE TRIGGER payroll_policies_immutable BEFORE UPDATE OR DELETE ON workgroups.payroll_policies
FOR EACH ROW EXECUTE FUNCTION economy.reject_seeding_reward_evidence_mutation();

CREATE TABLE workgroups.payroll_cycles (
    group_kind text NOT NULL,
    period_starts_at timestamptz NOT NULL,
    policy_id bigint NOT NULL,
    PRIMARY KEY (group_kind, period_starts_at),
    FOREIGN KEY (policy_id, group_kind) REFERENCES workgroups.payroll_policies (id, group_kind),
    CHECK (period_starts_at = date_trunc('month', period_starts_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')
);
CREATE TRIGGER payroll_cycles_immutable BEFORE UPDATE OR DELETE ON workgroups.payroll_cycles
FOR EACH ROW EXECUTE FUNCTION economy.reject_seeding_reward_evidence_mutation();

CREATE TABLE workgroups.payroll_jobs (
    group_kind text NOT NULL,
    period_starts_at timestamptz NOT NULL,
    membership_id uuid NOT NULL REFERENCES workgroups.memberships(id),
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'pending_evidence', 'paid', 'below_target')),
    check_after timestamptz NOT NULL,
    PRIMARY KEY (group_kind, period_starts_at, membership_id),
    FOREIGN KEY (group_kind, period_starts_at) REFERENCES workgroups.payroll_cycles (group_kind, period_starts_at)
);
CREATE INDEX workgroup_payroll_due_jobs
    ON workgroups.payroll_jobs (check_after, period_starts_at, group_kind, membership_id)
    WHERE state IN ('queued', 'pending_evidence');

ALTER TABLE workgroups.payroll_payments ADD COLUMN payroll_policy_id bigint;
ALTER TABLE workgroups.payroll_payments ADD CONSTRAINT payroll_payment_policy
    FOREIGN KEY (payroll_policy_id, group_kind) REFERENCES workgroups.payroll_policies (id, group_kind);

REVOKE ALL ON workgroups.payroll_policies, workgroups.payroll_cycles, workgroups.payroll_jobs FROM PUBLIC;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM workgroups.payroll_policies) THEN
        RAISE EXCEPTION 'automatic payroll policy history must be preserved';
    END IF;
END;
$$;
-- +goose StatementEnd
ALTER TABLE workgroups.payroll_payments DROP COLUMN payroll_policy_id;
DROP TABLE workgroups.payroll_jobs, workgroups.payroll_cycles, workgroups.payroll_policies;
UPDATE authz.permissions
SET description = '确认工作组月结工资并发放魔力值'
WHERE action = 'workgroup.payroll.issue';
