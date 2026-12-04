-- +goose Up
ALTER TABLE economy.medal_definitions DROP CONSTRAINT scratch_medal_exclusive,
    ADD CONSTRAINT scratch_medal_exclusive CHECK (
        acquisition_method <> 'scratch' OR (
            duration_days = 0 AND price = 0 AND NOT is_workgroup AND NOT pool_eligible AND inventory IS NULL
        )
    );

-- +goose Down
ALTER TABLE economy.medal_definitions DROP CONSTRAINT scratch_medal_exclusive,
    ADD CONSTRAINT scratch_medal_exclusive CHECK (acquisition_method <> 'scratch' OR (
        duration_days = 0 AND price = 0 AND NOT is_workgroup AND NOT pool_eligible AND inventory IS NULL
        AND upload_bonus_bps = 0 AND download_discount_bps = 0 AND magic_bonus_bps = 0
        AND invite_bonus = 0 AND periodic_reward_magic = 0
    ));
