package medals

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SyncWorkgroupMedal keeps a member's workgroup medal in step with their
// membership in the caller's transaction.  Joining grants a wearable holding;
// leaving, suspending or ending the membership marks it commemorative.  A
// commemorative holding never contributes to reward benefits and cannot be
// worn, but it remains for sentiment with its acquisition date.
//
// Memberships without a mapped medal definition are a no-op so existing
// workgroups are unaffected.
func SyncWorkgroupMedal(ctx context.Context, tx pgx.Tx, userID uuid.UUID, groupKind string, active bool, now time.Time) error {
	if userID == uuid.Nil || groupKind == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"member-medal:"+userID.String()); err != nil {
		return fmt.Errorf("lock member medal holdings: %w", err)
	}
	var medalID, priority int64
	var isWorkgroup bool
	err := tx.QueryRow(ctx, `
SELECT id, priority, is_workgroup
FROM economy.medal_definitions
WHERE workgroup_kind = $1`, groupKind).Scan(&medalID, &priority, &isWorkgroup)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read workgroup medal definition: %w", err)
	}
	if !isWorkgroup {
		return nil
	}
	if active {
		userMedalID, err := acquireMedalHolding(ctx, tx, userID, medalID, priority, nil, now, nil)
		if errors.Is(err, ErrAlreadyOwned) {
			// Re-activation must restore a previously commemorative holding.
			err = tx.QueryRow(ctx, `
UPDATE economy.user_medals
SET state = 'owned', priority = $3, updated_at = $4, version = version + 1
WHERE user_id = $1 AND medal_id = $2 AND state = 'commemorative'
RETURNING id`, userID, medalID, priority, now).Scan(&userMedalID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("restore workgroup medal holding: %w", err)
			}
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO economy.medal_lifecycle_events (
    event_id, user_id, medal_id, user_medal_id, event_kind, actor_id, reason, occurred_at
) VALUES ($1, $2, $3, $4, 'workgroup_join', NULL, $5, $6)`,
			uuid.New(), userID, medalID, userMedalID, "加入工作组，自动发放勋章", now); err != nil {
			return fmt.Errorf("record workgroup join event: %w", err)
		}
		return appendWorkgroupBenefitRevision(ctx, tx, userID, medalID, now)
	}

	// Leaving the group: mark the holding commemorative and clear its wear slot.
	var userMedalID int64
	err = tx.QueryRow(ctx, `
UPDATE economy.user_medals
SET state = 'commemorative', priority = 0, updated_at = $3, version = version + 1
WHERE user_id = $1 AND medal_id = $2 AND state <> 'commemorative'
RETURNING id`, userID, medalID, now).Scan(&userMedalID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("commemorate workgroup medal holding: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO economy.medal_lifecycle_events (
    event_id, user_id, medal_id, user_medal_id, event_kind, actor_id, reason, occurred_at
) VALUES ($1, $2, $3, $4, 'workgroup_leave', NULL, $5, $6)`,
		uuid.New(), userID, medalID, userMedalID, "退出工作组，勋章转为纪念态", now); err != nil {
		return fmt.Errorf("record workgroup leave event: %w", err)
	}
	return appendWorkgroupBenefitRevision(ctx, tx, userID, medalID, now)
}

// appendWorkgroupBenefitRevision recomputes the member's medal bonus after a
// workgroup transition, reusing the wear-revision calculation but with a
// workgroup-specific source reference.
func appendWorkgroupBenefitRevision(ctx context.Context, tx pgx.Tx, userID uuid.UUID, medalID int64, now time.Time) error {
	sourceReference := fmt.Sprintf("medal-workgroup:%d:%s", medalID, now.UTC().Format(time.RFC3339Nano))
	_, err := tx.Exec(ctx, `
WITH latest AS MATERIALIZED (
    SELECT revision, effective_from, vip_enabled, vip_until, medal_bonus_bps
    FROM identity.user_reward_benefit_revisions
    WHERE user_id = $1
    ORDER BY revision DESC
    LIMIT 1
), recalculated AS MATERIALIZED (
    SELECT LEAST(
        settings.maximum_magic_bonus_bps,
        COALESCE(sum(definition.magic_bonus_bps) FILTER (
            WHERE holding.id IS NOT NULL
              AND holding.state <> 'commemorative'
              AND (holding.expires_at IS NULL OR holding.expires_at > $3)
              AND (definition.is_workgroup OR holding.state = 'wearing')
        ), 0)
    )::bigint AS next_bonus
    FROM economy.medal_settings AS settings
    LEFT JOIN economy.user_medals AS holding ON holding.user_id = $1
    LEFT JOIN economy.medal_definitions AS definition ON definition.id = holding.medal_id
    WHERE settings.singleton
    GROUP BY settings.maximum_magic_bonus_bps
)
INSERT INTO identity.user_reward_benefit_revisions (
    user_id, revision, effective_from, vip_enabled, vip_until,
    medal_bonus_bps, source_kind, source_reference, created_at
)
SELECT $1, latest.revision + 1,
       GREATEST($3::timestamptz, latest.effective_from + interval '1 microsecond'),
       latest.vip_enabled, latest.vip_until, recalculated.next_bonus,
       'runtime', $2, $3
FROM latest CROSS JOIN recalculated
WHERE recalculated.next_bonus <> latest.medal_bonus_bps`, userID, sourceReference, now)
	if err != nil {
		return fmt.Errorf("append workgroup medal benefit revision: %w", err)
	}
	return nil
}
