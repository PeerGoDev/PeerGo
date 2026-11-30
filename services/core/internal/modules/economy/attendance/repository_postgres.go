package attendance

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
	"github.com/peergo/peergo/services/core/internal/modules/progression"
)

const policyColumns = `
    revision, effective_from, enabled, day_boundary_timezone,
    fixed_enabled, fixed_reward, random_enabled, random_min, random_max,
    streak_enabled, experience_reward, snapshot_json, snapshot_sha256,
    issued_by, authorization_decision_id, reason, created_at`

var (
	recordNamespace      = uuid.MustParse("4c876ae6-cb05-5a30-9051-5123a2659841")
	transactionNamespace = uuid.MustParse("8d871ac4-e57e-5f08-b858-af70e5e588e6")
	experienceNamespace  = uuid.MustParse("ef0a56ac-4003-58ca-8ace-d8a5059026af")
)

type PostgresRepository struct {
	pool        *pgxpool.Pool
	economy     *economy.PostgresRepository
	progression *progression.PostgresRepository
	randomInt   func(int64, int64) (int64, error)
}

func NewPostgresRepository(pool *pgxpool.Pool) (*PostgresRepository, error) {
	if pool == nil {
		return nil, ErrInput
	}
	economyRepository, err := economy.NewPostgresRepository(pool)
	if err != nil {
		return nil, err
	}
	progressionRepository, err := progression.NewPostgresRepository(pool)
	if err != nil {
		return nil, err
	}
	return &PostgresRepository{
		pool: pool, economy: economyRepository, progression: progressionRepository,
		randomInt: secureRandomInt,
	}, nil
}

func (repository *PostgresRepository) Overview(ctx context.Context, userID uuid.UUID, now time.Time, limit int) (Overview, error) {
	now = canonicalTime(now)
	if userID == uuid.Nil || now.IsZero() || limit < 1 || limit > 100 {
		return Overview{}, ErrInput
	}
	result, err := repository.overview(ctx, userID, now, limit)
	if err != nil || result.Policy == nil {
		return result, err
	}
	if result.MakeupCards, err = makeupCardBalance(ctx, repository.pool, userID); err != nil {
		return Overview{}, err
	}
	window, err := makeupWindowDays(ctx, repository.pool)
	if err != nil {
		return Overview{}, err
	}
	result.MakeupWindowDays = window
	if !result.ClaimedToday {
		target, found, err := makeupTarget(ctx, repository.pool, userID, result.Today, window)
		if err != nil {
			return Overview{}, err
		}
		if found {
			result.MakeupDate = &target
		}
	}
	return result, nil
}

func (repository *PostgresRepository) overview(ctx context.Context, userID uuid.UUID, now time.Time, limit int) (Overview, error) {
	policy, found, err := resolvePolicy(ctx, repository.pool, now)
	if err != nil {
		return Overview{}, err
	}
	result := Overview{History: make([]Record, 0, limit)}
	if !found {
		return result, nil
	}
	result.Policy = &policy
	location, err := time.LoadLocation(policy.Policy.DayBoundaryTimezone)
	if err != nil {
		return Overview{}, ErrInvariant
	}
	today := now.In(location).Format(time.DateOnly)
	result.Today = today
	rows, err := repository.pool.Query(ctx, `
SELECT
    id, request_id, user_id, attendance_date::text, day_boundary_timezone,
    mode, base_reward, streak_reward, total_reward, experience_reward,
    current_streak, total_days, longest_streak, policy_revision,
    payload_sha256, magic_transaction_id, experience_entry_id,
    occurred_at, recorded_at, makeup
FROM economy.attendance_records
WHERE user_id = $1
ORDER BY attendance_date DESC, recorded_at DESC
LIMIT $2`, userID, limit)
	if err != nil {
		return Overview{}, fmt.Errorf("list attendance history: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return Overview{}, err
		}
		result.History = append(result.History, record)
	}
	if err := rows.Err(); err != nil {
		return Overview{}, fmt.Errorf("finish attendance history: %w", err)
	}
	rows.Close()
	var last attendanceOpening
	if len(result.History) == 0 {
		last, _, err = readAttendanceOpening(ctx, repository.pool, userID)
		if err != nil {
			return Overview{}, err
		}
	} else {
		latest := result.History[0]
		last = attendanceOpening{
			CurrentStreak: latest.CurrentStreak, TotalDays: latest.TotalDays,
			LongestStreak: latest.LongestStreak, LastAttendanceDate: latest.AttendanceDate,
		}
		if latest.AttendanceDate == today {
			result.TodayRecord = &latest
		}
	}
	grant, err := readAttendanceStreakGrant(ctx, repository.pool, userID, today)
	if err != nil {
		return Overview{}, err
	}
	projected, err := applyStreakGrant(last, grant)
	if err != nil {
		return Overview{}, err
	}
	if err := applyAttendanceOpening(&result, projected, today); err != nil {
		return Overview{}, err
	}
	result.ClaimedToday = last.LastAttendanceDate == today
	result.StreakGrantDays = grant.Days
	return result, nil
}

func (repository *PostgresRepository) Claim(ctx context.Context, command ClaimCommand) (Record, error) {
	command.Now = canonicalTime(command.Now)
	if command.RequestID == uuid.Nil || command.UserID == uuid.Nil || command.Now.IsZero() ||
		(command.Mode != ModeFixed && command.Mode != ModeRandom) {
		return Record{}, ErrInput
	}
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Record{}, fmt.Errorf("begin attendance claim: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// A per-member lock keeps the replay check, local-day uniqueness check and
	// streak calculation in one critical section. Read committed takes the
	// snapshot after waiting for this lock and lets the ledger lock its shared
	// accounts independently of other members' claims.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "peergo-attendance:"+command.UserID.String()); err != nil {
		return Record{}, fmt.Errorf("lock attendance member: %w", err)
	}
	if replay, found, err := readRecord(ctx, tx, "WHERE request_id = $1", command.RequestID); found || err != nil {
		if err != nil {
			return Record{}, err
		}
		if replay.UserID != command.UserID || replay.Mode != command.Mode || replay.Makeup {
			return Record{}, ErrIdempotencyConflict
		}
		replay.Replayed = true
		if err := tx.Commit(ctx); err != nil {
			return Record{}, classifyDatabaseError("commit attendance replay", err)
		}
		return replay, nil
	}

	policy, found, err := resolvePolicy(ctx, tx, command.Now)
	if err != nil {
		return Record{}, err
	}
	if !found {
		return Record{}, ErrPolicyNotFound
	}
	if !policy.Policy.Enabled {
		return Record{}, ErrDisabled
	}
	if (command.Mode == ModeFixed && !policy.Policy.FixedEnabled) ||
		(command.Mode == ModeRandom && !policy.Policy.RandomEnabled) {
		return Record{}, ErrModeDisabled
	}
	location, err := time.LoadLocation(policy.Policy.DayBoundaryTimezone)
	if err != nil {
		return Record{}, ErrInvariant
	}
	attendanceDate := command.Now.In(location).Format(time.DateOnly)
	if _, found, err := readRecord(ctx, tx, "WHERE user_id = $1 AND attendance_date = $2::date", command.UserID, attendanceDate); err != nil {
		return Record{}, err
	} else if found {
		return Record{}, ErrAlreadyClaimed
	}
	// A same-day claim made on PtYes is already included in the migrated magic
	// and experience opening.  It must block a second PeerGo reward even though
	// no synthetic live-ledger receipt is created for the historical claim.
	if opening, found, err := readAttendanceOpening(ctx, tx, command.UserID); err != nil {
		return Record{}, err
	} else if found && opening.LastAttendanceDate == attendanceDate {
		return Record{}, ErrAlreadyClaimed
	}
	result, err := repository.settle(ctx, tx, command, policy, attendanceDate, false)
	if err != nil {
		return Record{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Record{}, classifyDatabaseError("commit attendance claim", err)
	}
	return result, nil
}

// Makeup spends one make-up card to fill the single missing day right after
// the member's latest attendance, which keeps every record's streak derivable
// from its predecessor.
func (repository *PostgresRepository) Makeup(ctx context.Context, command ClaimCommand) (Record, error) {
	command.Now = canonicalTime(command.Now)
	if command.RequestID == uuid.Nil || command.UserID == uuid.Nil || command.Now.IsZero() {
		return Record{}, ErrInput
	}
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Record{}, fmt.Errorf("begin attendance makeup: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "peergo-attendance:"+command.UserID.String()); err != nil {
		return Record{}, fmt.Errorf("lock attendance member: %w", err)
	}
	if replay, found, err := readRecord(ctx, tx, "WHERE request_id = $1", command.RequestID); found || err != nil {
		if err != nil {
			return Record{}, err
		}
		if replay.UserID != command.UserID || !replay.Makeup {
			return Record{}, ErrIdempotencyConflict
		}
		replay.Replayed = true
		if err := tx.Commit(ctx); err != nil {
			return Record{}, classifyDatabaseError("commit attendance makeup replay", err)
		}
		return replay, nil
	}
	policy, found, err := resolvePolicy(ctx, tx, command.Now)
	if err != nil {
		return Record{}, err
	}
	if !found {
		return Record{}, ErrPolicyNotFound
	}
	if !policy.Policy.Enabled {
		return Record{}, ErrDisabled
	}
	command.Mode = ModeFixed
	if !policy.Policy.FixedEnabled {
		command.Mode = ModeRandom
	}
	location, err := time.LoadLocation(policy.Policy.DayBoundaryTimezone)
	if err != nil {
		return Record{}, ErrInvariant
	}
	today := command.Now.In(location).Format(time.DateOnly)
	window, err := makeupWindowDays(ctx, tx)
	if err != nil {
		return Record{}, err
	}
	target, found, err := makeupTarget(ctx, tx, command.UserID, today, window)
	if err != nil {
		return Record{}, err
	}
	if !found {
		return Record{}, ErrMakeupUnavailable
	}
	cards, err := makeupCardBalance(ctx, tx, command.UserID)
	if err != nil {
		return Record{}, err
	}
	if cards == 0 {
		return Record{}, ErrNoMakeupCard
	}
	// Keep the ledger lock ahead of the inventory write, as in shop purchases.
	result, err := repository.settle(ctx, tx, command, policy, target, true)
	if err != nil {
		return Record{}, err
	}
	var balance int32
	err = tx.QueryRow(ctx, `
UPDATE economy.member_item_balances
SET quantity = quantity - 1, version = version + 1, updated_at = $2
WHERE user_id = $1 AND item_key = 'makeup_card' AND quantity > 0
RETURNING quantity`, command.UserID, command.Now).Scan(&balance)
	if errors.Is(err, pgx.ErrNoRows) {
		return Record{}, ErrNoMakeupCard
	}
	if err != nil {
		return Record{}, fmt.Errorf("consume makeup card: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO economy.member_item_events (id, user_id, item_key, delta, balance_after, source_reference, occurred_at)
VALUES ($1, $2, 'makeup_card', -1, $3, $4, $5)`,
		uuid.NewSHA1(recordNamespace, []byte("makeup:"+command.RequestID.String())), command.UserID, balance,
		"attendance-makeup:"+result.ID.String(), command.Now); err != nil {
		return Record{}, classifyDatabaseError("record makeup card use", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Record{}, classifyDatabaseError("commit attendance makeup", err)
	}
	return result, nil
}

func makeupCardBalance(ctx context.Context, querier queryRower, userID uuid.UUID) (int32, error) {
	var quantity int32
	err := querier.QueryRow(ctx, `
SELECT quantity FROM economy.member_item_balances
WHERE user_id = $1 AND item_key = 'makeup_card'`, userID).Scan(&quantity)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read makeup cards: %w", err)
	}
	return quantity, nil
}

func makeupWindowDays(ctx context.Context, querier queryRower) (int, error) {
	var window int
	err := querier.QueryRow(ctx, `
SELECT COALESCE((document->'makeup_card'->>'window_days')::integer, 0)
FROM economy.magic_store_settings WHERE singleton`).Scan(&window)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read makeup window: %w", err)
	}
	return window, nil
}

// makeupTarget returns the day after the latest attendance when that day is
// before today and inside the window. A member who never attended has no gap.
func makeupTarget(ctx context.Context, querier queryRower, userID uuid.UUID, today string, window int) (string, bool, error) {
	if window < 1 {
		return "", false, nil
	}
	var latest string
	err := querier.QueryRow(ctx, `
SELECT attendance_date::text FROM economy.attendance_records
WHERE user_id = $1 ORDER BY attendance_date DESC LIMIT 1`, userID).Scan(&latest)
	if errors.Is(err, pgx.ErrNoRows) {
		opening, _, err := readAttendanceOpening(ctx, querier, userID)
		if err != nil {
			return "", false, err
		}
		latest = opening.LastAttendanceDate
	} else if err != nil {
		return "", false, fmt.Errorf("read latest attendance: %w", err)
	}
	grant, err := readAttendanceStreakGrant(ctx, querier, userID, today)
	if err != nil {
		return "", false, err
	}
	latest = max(latest, grant.EffectiveOn)
	if latest == "" {
		return "", false, nil
	}
	latestDay, err := time.Parse(time.DateOnly, latest)
	if err != nil {
		return "", false, ErrInvariant
	}
	todayDay, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return "", false, ErrInvariant
	}
	target := latestDay.AddDate(0, 0, 1)
	if !target.Before(todayDay) || target.Before(todayDay.AddDate(0, 0, -window)) {
		return "", false, nil
	}
	return target.Format(time.DateOnly), true, nil
}

func (repository *PostgresRepository) settle(ctx context.Context, tx pgx.Tx, command ClaimCommand, policy PublishedPolicy, attendanceDate string, makeup bool) (Record, error) {
	currentStreak, totalDays, longestStreak, err := nextStatistics(ctx, tx, command.UserID, attendanceDate)
	if err != nil {
		return Record{}, err
	}
	baseReward := policy.Policy.FixedReward
	if command.Mode == ModeRandom {
		baseReward, err = repository.randomInt(policy.Policy.RandomMin, policy.Policy.RandomMax)
		if err != nil {
			return Record{}, fmt.Errorf("draw attendance reward: %w", err)
		}
	}
	streakReward := int64(0)
	if policy.Policy.StreakEnabled {
		for _, milestone := range policy.Policy.StreakMilestones {
			if milestone.Days == currentStreak {
				streakReward = milestone.Reward
				break
			}
		}
	}
	totalReward := baseReward + streakReward
	recordID := uuid.NewSHA1(recordNamespace, []byte(command.RequestID.String()))
	transactionID := uuid.NewSHA1(transactionNamespace, []byte(command.RequestID.String()))
	experienceEntryID := uuid.NewSHA1(experienceNamespace, []byte(command.RequestID.String()))
	sourceReference := "attendance:" + command.UserID.String() + ":" + attendanceDate
	payload := recordPayload{
		RecordID: recordID.String(), RequestID: command.RequestID.String(), UserID: command.UserID.String(),
		AttendanceDate: attendanceDate, DayBoundaryTimezone: policy.Policy.DayBoundaryTimezone,
		Mode: string(command.Mode), BaseReward: baseReward, StreakReward: streakReward,
		TotalReward: totalReward, ExperienceReward: policy.Policy.ExperienceReward,
		CurrentStreak: currentStreak, TotalDays: totalDays, LongestStreak: longestStreak,
		PolicyRevision: policy.Policy.Revision, OccurredAt: command.Now.Format(time.RFC3339Nano),
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return Record{}, ErrInvariant
	}
	payloadSHA256 := sha256.Sum256(encoded)
	magicTransaction, err := repository.economy.RecordInTransaction(ctx, tx, economy.RecordCommand{
		TransactionID: transactionID, TransactionType: economy.TransactionActivityReward,
		IdempotencyKey: "attendance:" + command.RequestID.String(), SourceReference: sourceReference,
		PolicyRevision: policy.Policy.Revision, PayloadSHA256: payloadSHA256,
		OccurredAt: command.Now, RecordedAt: command.Now,
		Postings: []economy.PostingInput{
			{AccountID: command.UserID, Amount: totalReward},
			{AccountID: economy.ActivityMintAccountID(), Amount: -totalReward},
		},
	})
	if err != nil {
		return Record{}, fmt.Errorf("record attendance magic: %w", err)
	}
	var experienceID *uuid.UUID
	if policy.Policy.ExperienceReward > 0 {
		amount, err := progression.ParseAmount(strconv.FormatInt(policy.Policy.ExperienceReward, 10))
		if err != nil {
			return Record{}, ErrInvariant
		}
		levelPolicyVersion, err := currentLevelPolicy(ctx, tx, command.UserID)
		if err != nil {
			return Record{}, err
		}
		entry, err := repository.progression.RecordInTransaction(ctx, tx, progression.RecordCommand{
			EntryID: experienceEntryID, IdempotencyKey: "attendance:" + command.RequestID.String(),
			UserID: command.UserID, EntryType: progression.EntryEarn, Amount: amount,
			SourceReference: sourceReference, SourceKind: progression.SourceActivity,
			PolicyRevision: policy.Policy.Revision, LevelPolicyVersion: levelPolicyVersion,
			PayloadSHA256: payloadSHA256, MagicTransactionID: magicTransaction.ID,
			OccurredAt: command.Now, RecordedAt: command.Now,
		})
		if err != nil {
			return Record{}, fmt.Errorf("record attendance experience: %w", err)
		}
		experienceID = &entry.ID
	}
	result := Record{
		ID: recordID, RequestID: command.RequestID, UserID: command.UserID,
		AttendanceDate: attendanceDate, DayBoundaryTimezone: policy.Policy.DayBoundaryTimezone,
		Mode: command.Mode, BaseReward: baseReward, StreakReward: streakReward,
		TotalReward: totalReward, ExperienceReward: policy.Policy.ExperienceReward,
		CurrentStreak: currentStreak, TotalDays: totalDays, LongestStreak: longestStreak,
		PolicyRevision: policy.Policy.Revision, PayloadSHA256: payloadSHA256,
		MagicTransactionID: magicTransaction.ID, ExperienceEntryID: experienceID,
		OccurredAt: command.Now, RecordedAt: command.Now, Makeup: makeup,
	}
	_, err = tx.Exec(ctx, `
INSERT INTO economy.attendance_records (
    id, request_id, user_id, attendance_date, day_boundary_timezone,
    mode, base_reward, streak_reward, total_reward, experience_reward,
    current_streak, total_days, longest_streak, policy_revision,
    payload_sha256, magic_transaction_id, experience_entry_id,
    occurred_at, recorded_at, makeup
) VALUES (
    $1, $2, $3, $4::date, $5, $6, $7, $8, $9, $10,
    $11, $12, $13, $14, $15, $16, $17, $18, $19, $20
)`, result.ID, result.RequestID, result.UserID, result.AttendanceDate, result.DayBoundaryTimezone,
		string(result.Mode), result.BaseReward, result.StreakReward, result.TotalReward, result.ExperienceReward,
		result.CurrentStreak, result.TotalDays, result.LongestStreak, result.PolicyRevision,
		result.PayloadSHA256[:], result.MagicTransactionID, result.ExperienceEntryID,
		result.OccurredAt, result.RecordedAt, result.Makeup)
	if err != nil {
		return Record{}, classifyDatabaseError("insert attendance receipt", err)
	}
	return result, nil
}

type recordPayload struct {
	RecordID            string `json:"record_id"`
	RequestID           string `json:"request_id"`
	UserID              string `json:"user_id"`
	AttendanceDate      string `json:"attendance_date"`
	DayBoundaryTimezone string `json:"day_boundary_timezone"`
	Mode                string `json:"mode"`
	BaseReward          int64  `json:"base_reward"`
	StreakReward        int64  `json:"streak_reward"`
	TotalReward         int64  `json:"total_reward"`
	ExperienceReward    int64  `json:"experience_reward"`
	CurrentStreak       int32  `json:"current_streak"`
	TotalDays           int32  `json:"total_days"`
	LongestStreak       int32  `json:"longest_streak"`
	PolicyRevision      string `json:"policy_revision"`
	OccurredAt          string `json:"occurred_at"`
}

func nextStatistics(ctx context.Context, tx pgx.Tx, userID uuid.UUID, attendanceDate string) (int32, int32, int32, error) {
	var previous attendanceOpening
	err := tx.QueryRow(ctx, `
SELECT attendance_date::text, current_streak, total_days, longest_streak
FROM economy.attendance_records
WHERE user_id = $1
ORDER BY attendance_date DESC
LIMIT 1`, userID).Scan(&previous.LastAttendanceDate, &previous.CurrentStreak, &previous.TotalDays, &previous.LongestStreak)
	if errors.Is(err, pgx.ErrNoRows) {
		previous, _, err = readAttendanceOpening(ctx, tx, userID)
		if err != nil {
			return 0, 0, 0, err
		}
	} else if err != nil {
		return 0, 0, 0, fmt.Errorf("read previous attendance: %w", err)
	}
	grant, err := readAttendanceStreakGrant(ctx, tx, userID, attendanceDate)
	if err != nil {
		return 0, 0, 0, err
	}
	if grant.EffectiveOn == attendanceDate {
		current, total, longest, err := statisticsAfterOpening(previous, attendanceDate)
		return max(current, grant.Days), total, max(longest, grant.Days), err
	}
	projected, err := applyStreakGrant(previous, grant)
	if err != nil {
		return 0, 0, 0, err
	}
	return statisticsAfterOpening(projected, attendanceDate)
}

type attendanceOpening struct {
	CurrentStreak      int32
	TotalDays          int32
	LongestStreak      int32
	LastAttendanceDate string
}

type attendanceStreakGrant struct {
	EffectiveOn string
	Days        int32
}

func readAttendanceStreakGrant(ctx context.Context, querier queryRower, userID uuid.UUID, through string) (attendanceStreakGrant, error) {
	var grant attendanceStreakGrant
	err := querier.QueryRow(ctx, `
SELECT effective_on::text, streak_days
FROM economy.attendance_streak_grants
WHERE user_id = $1 AND effective_on <= $2::date
ORDER BY effective_on DESC
LIMIT 1`, userID, through).Scan(&grant.EffectiveOn, &grant.Days)
	if errors.Is(err, pgx.ErrNoRows) {
		return attendanceStreakGrant{}, nil
	}
	if err != nil {
		return attendanceStreakGrant{}, fmt.Errorf("read attendance streak grant: %w", err)
	}
	return grant, nil
}

// A grant supplies a streak baseline and an anchor for the next claim while
// the recorded claim date and total still come from real attendance.
func applyStreakGrant(previous attendanceOpening, grant attendanceStreakGrant) (attendanceOpening, error) {
	previous.LongestStreak = max(previous.LongestStreak, grant.Days)
	if previous.LastAttendanceDate > grant.EffectiveOn || grant.Days == 0 {
		return previous, nil
	}
	effective, err := time.Parse(time.DateOnly, grant.EffectiveOn)
	if err != nil {
		return attendanceOpening{}, ErrInvariant
	}
	if previous.LastAttendanceDate < effective.AddDate(0, 0, -1).Format(time.DateOnly) {
		previous.CurrentStreak = 0
	}
	previous.CurrentStreak = max(previous.CurrentStreak, grant.Days)
	previous.LastAttendanceDate = grant.EffectiveOn
	return previous, nil
}

func readAttendanceOpening(
	ctx context.Context,
	querier queryRower,
	userID uuid.UUID,
) (attendanceOpening, bool, error) {
	var result attendanceOpening
	var lastDate pgtype.Text
	err := querier.QueryRow(ctx, `
SELECT
    source_current_streak,
    source_total_days,
    source_longest_streak,
    source_last_attendance_date::text
FROM migration.user_attendance_openings
WHERE user_id = $1`, userID).Scan(
		&result.CurrentStreak,
		&result.TotalDays,
		&result.LongestStreak,
		&lastDate,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return attendanceOpening{}, false, nil
	}
	if err != nil {
		return attendanceOpening{}, false, fmt.Errorf("read legacy attendance opening: %w", err)
	}
	if lastDate.Valid {
		result.LastAttendanceDate = lastDate.String
	}
	return result, true, nil
}

func applyAttendanceOpening(
	overview *Overview,
	opening attendanceOpening,
	today string,
) error {
	if overview == nil {
		return ErrInvariant
	}
	overview.TotalDays = opening.TotalDays
	overview.LongestStreak = opening.LongestStreak
	if opening.LastAttendanceDate == "" {
		return nil
	}
	date, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return ErrInvariant
	}
	if opening.LastAttendanceDate == today {
		overview.ClaimedToday = true
		overview.CurrentStreak = opening.CurrentStreak
		return nil
	}
	if opening.LastAttendanceDate == date.AddDate(0, 0, -1).Format(time.DateOnly) {
		overview.CurrentStreak = opening.CurrentStreak
	}
	return nil
}

func statisticsAfterOpening(
	opening attendanceOpening,
	attendanceDate string,
) (int32, int32, int32, error) {
	date, err := time.Parse(time.DateOnly, attendanceDate)
	if err != nil {
		return 0, 0, 0, ErrInvariant
	}
	currentStreak := int32(1)
	if opening.LastAttendanceDate != "" {
		previous, err := time.Parse(time.DateOnly, opening.LastAttendanceDate)
		if err != nil {
			return 0, 0, 0, ErrInvariant
		}
		if previous.Equal(date.AddDate(0, 0, -1)) {
			currentStreak = opening.CurrentStreak + 1
		}
	}
	totalDays := opening.TotalDays + 1
	longestStreak := opening.LongestStreak
	if currentStreak > longestStreak {
		longestStreak = currentStreak
	}
	return currentStreak, totalDays, longestStreak, nil
}

func currentLevelPolicy(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (string, error) {
	var policyVersion string
	err := tx.QueryRow(ctx, `SELECT policy_version FROM progression.user_progress WHERE user_id = $1`, userID).Scan(&policyVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return "rousi-v1", nil
	}
	if err != nil {
		return "", fmt.Errorf("read attendance level policy: %w", err)
	}
	return policyVersion, nil
}

func (repository *PostgresRepository) ListPolicies(ctx context.Context, limit, offset int) ([]PublishedPolicy, int64, error) {
	if limit < 1 || limit > MaximumPolicyLimit || offset < 0 || offset > 1_000_000 {
		return nil, 0, ErrInput
	}
	rows, err := repository.pool.Query(ctx, `
SELECT `+policyColumns+`
FROM economy.attendance_policy_revisions
ORDER BY effective_from DESC, created_at DESC, revision DESC
LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list attendance policies: %w", err)
	}
	defer rows.Close()
	items := make([]PublishedPolicy, 0, limit)
	for rows.Next() {
		policy, err := scanPublishedPolicy(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, policy)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("finish attendance policies: %w", err)
	}
	rows.Close()
	for index := range items {
		milestones, err := readMilestones(ctx, repository.pool, items[index].Policy.Revision)
		if err != nil {
			return nil, 0, err
		}
		items[index].Policy.StreakMilestones = milestones
	}
	var total int64
	if err := repository.pool.QueryRow(ctx, `SELECT count(*) FROM economy.attendance_policy_revisions`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count attendance policies: %w", err)
	}
	return items, total, nil
}

func (repository *PostgresRepository) LatestPolicy(ctx context.Context) (PublishedPolicy, error) {
	policy, found, err := readPolicy(ctx, repository.pool, `ORDER BY effective_from DESC, created_at DESC, revision DESC LIMIT 1`)
	if err != nil {
		return PublishedPolicy{}, err
	}
	if !found {
		return PublishedPolicy{}, ErrPolicyNotFound
	}
	policy.Policy.StreakMilestones, err = readMilestones(ctx, repository.pool, policy.Policy.Revision)
	return policy, err
}

func (repository *PostgresRepository) PublishPolicy(ctx context.Context, command PublishCommand) (PublishedPolicy, error) {
	normalized, snapshot, err := NormalizePolicy(command.Policy)
	if err != nil || command.IssuedBy == uuid.Nil || command.AuthorizationDecisionID == uuid.Nil ||
		strings.TrimSpace(command.Reason) != command.Reason || !bytes.Equal(snapshot, command.SnapshotJSON) {
		return PublishedPolicy{}, ErrInput
	}
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return PublishedPolicy{}, fmt.Errorf("begin attendance policy publish: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('peergo-attendance-policy-v1', 0))`); err != nil {
		return PublishedPolicy{}, fmt.Errorf("lock attendance policy timeline: %w", err)
	}
	if existing, found, err := readPolicy(ctx, tx, `WHERE revision = $1`, normalized.Revision); found || err != nil {
		if err != nil {
			return PublishedPolicy{}, err
		}
		existing.Policy.StreakMilestones, err = readMilestones(ctx, tx, existing.Policy.Revision)
		if err != nil {
			return PublishedPolicy{}, err
		}
		if !samePublishedPolicy(existing, command) {
			return PublishedPolicy{}, ErrPolicyConflict
		}
		existing.Replayed = true
		if err := tx.Commit(ctx); err != nil {
			return PublishedPolicy{}, classifyDatabaseError("commit attendance policy replay", err)
		}
		return existing, nil
	}
	var latest time.Time
	err = tx.QueryRow(ctx, `SELECT effective_from FROM economy.attendance_policy_revisions ORDER BY effective_from DESC, created_at DESC, revision DESC LIMIT 1`).Scan(&latest)
	if err == nil && normalized.EffectiveFrom.Before(latest) {
		return PublishedPolicy{}, ErrPolicyConflict
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return PublishedPolicy{}, fmt.Errorf("read latest attendance policy: %w", err)
	}
	_, err = tx.Exec(ctx, `
INSERT INTO economy.attendance_policy_revisions (`+policyColumns+`)
VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9,
    $10, $11, $12, $13, $14, $15, $16, $17
)`, normalized.Revision, normalized.EffectiveFrom, normalized.Enabled, normalized.DayBoundaryTimezone,
		normalized.FixedEnabled, normalized.FixedReward, normalized.RandomEnabled, normalized.RandomMin, normalized.RandomMax,
		normalized.StreakEnabled, normalized.ExperienceReward, string(snapshot), normalized.SnapshotSHA256[:],
		command.IssuedBy, command.AuthorizationDecisionID, command.Reason, normalized.CreatedAt)
	if err != nil {
		return PublishedPolicy{}, classifyDatabaseError("insert attendance policy", err)
	}
	for index, milestone := range normalized.StreakMilestones {
		if _, err := tx.Exec(ctx, `
INSERT INTO economy.attendance_policy_streak_milestones (
    policy_revision, position, days, reward
) VALUES ($1, $2, $3, $4)`, normalized.Revision, int16(index), milestone.Days, milestone.Reward); err != nil {
			return PublishedPolicy{}, classifyDatabaseError("insert attendance streak milestone", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return PublishedPolicy{}, classifyDatabaseError("commit attendance policy", err)
	}
	issuer, decision := command.IssuedBy, command.AuthorizationDecisionID
	return PublishedPolicy{Policy: normalized, IssuedBy: &issuer, AuthorizationDecisionID: &decision, Reason: command.Reason}, nil
}

type queryRower interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

type rowQuerier interface {
	queryRower
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func resolvePolicy(ctx context.Context, querier rowQuerier, effectiveAt time.Time) (PublishedPolicy, bool, error) {
	policy, found, err := readPolicy(ctx, querier, `WHERE effective_from <= $1 ORDER BY effective_from DESC, created_at DESC, revision DESC LIMIT 1`, effectiveAt)
	if err != nil || !found {
		return PublishedPolicy{}, found, err
	}
	policy.Policy.StreakMilestones, err = readMilestones(ctx, querier, policy.Policy.Revision)
	return policy, true, err
}

func readPolicy(ctx context.Context, querier queryRower, suffix string, arguments ...any) (PublishedPolicy, bool, error) {
	result, err := scanPublishedPolicy(querier.QueryRow(ctx, `SELECT `+policyColumns+` FROM economy.attendance_policy_revisions `+suffix, arguments...))
	if errors.Is(err, pgx.ErrNoRows) {
		return PublishedPolicy{}, false, nil
	}
	if err != nil {
		return PublishedPolicy{}, false, err
	}
	return result, true, nil
}

type rowScanner interface{ Scan(...any) error }

func scanPublishedPolicy(scanner rowScanner) (PublishedPolicy, error) {
	var result PublishedPolicy
	var snapshotJSON string
	var snapshotSHA256 []byte
	var issuer, decision pgtype.UUID
	err := scanner.Scan(
		&result.Policy.Revision, &result.Policy.EffectiveFrom, &result.Policy.Enabled, &result.Policy.DayBoundaryTimezone,
		&result.Policy.FixedEnabled, &result.Policy.FixedReward, &result.Policy.RandomEnabled,
		&result.Policy.RandomMin, &result.Policy.RandomMax, &result.Policy.StreakEnabled,
		&result.Policy.ExperienceReward, &snapshotJSON, &snapshotSHA256,
		&issuer, &decision, &result.Reason, &result.Policy.CreatedAt,
	)
	if err != nil {
		return PublishedPolicy{}, err
	}
	if len(snapshotSHA256) != sha256.Size {
		return PublishedPolicy{}, ErrInvariant
	}
	copy(result.Policy.SnapshotSHA256[:], snapshotSHA256)
	if issuer.Valid {
		value := uuid.UUID(issuer.Bytes)
		result.IssuedBy = &value
	}
	if decision.Valid {
		value := uuid.UUID(decision.Bytes)
		result.AuthorizationDecisionID = &value
	}
	result.Policy.EffectiveFrom = canonicalTime(result.Policy.EffectiveFrom)
	result.Policy.CreatedAt = canonicalTime(result.Policy.CreatedAt)
	return result, nil
}

func readMilestones(ctx context.Context, querier rowQuerier, revision string) ([]StreakMilestone, error) {
	rows, err := querier.Query(ctx, `
SELECT days, reward
FROM economy.attendance_policy_streak_milestones
WHERE policy_revision = $1
ORDER BY position`, revision)
	if err != nil {
		return nil, fmt.Errorf("list attendance streak milestones: %w", err)
	}
	defer rows.Close()
	result := make([]StreakMilestone, 0, 8)
	for rows.Next() {
		var milestone StreakMilestone
		if err := rows.Scan(&milestone.Days, &milestone.Reward); err != nil {
			return nil, fmt.Errorf("scan attendance streak milestone: %w", err)
		}
		result = append(result, milestone)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("finish attendance streak milestones: %w", err)
	}
	return result, nil
}

func readRecord(ctx context.Context, querier queryRower, suffix string, arguments ...any) (Record, bool, error) {
	result, err := scanRecord(querier.QueryRow(ctx, `
SELECT
    id, request_id, user_id, attendance_date::text, day_boundary_timezone,
    mode, base_reward, streak_reward, total_reward, experience_reward,
    current_streak, total_days, longest_streak, policy_revision,
    payload_sha256, magic_transaction_id, experience_entry_id,
    occurred_at, recorded_at, makeup
FROM economy.attendance_records `+suffix, arguments...))
	if errors.Is(err, pgx.ErrNoRows) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	return result, true, nil
}

func scanRecord(scanner rowScanner) (Record, error) {
	var result Record
	var mode string
	var payload []byte
	var experienceID pgtype.UUID
	err := scanner.Scan(
		&result.ID, &result.RequestID, &result.UserID, &result.AttendanceDate, &result.DayBoundaryTimezone,
		&mode, &result.BaseReward, &result.StreakReward, &result.TotalReward, &result.ExperienceReward,
		&result.CurrentStreak, &result.TotalDays, &result.LongestStreak, &result.PolicyRevision,
		&payload, &result.MagicTransactionID, &experienceID, &result.OccurredAt, &result.RecordedAt,
		&result.Makeup,
	)
	if err != nil {
		return Record{}, err
	}
	result.Mode = Mode(mode)
	if len(payload) != sha256.Size {
		return Record{}, ErrInvariant
	}
	copy(result.PayloadSHA256[:], payload)
	if experienceID.Valid {
		value := uuid.UUID(experienceID.Bytes)
		result.ExperienceEntryID = &value
	}
	result.OccurredAt = canonicalTime(result.OccurredAt)
	result.RecordedAt = canonicalTime(result.RecordedAt)
	return result, nil
}

func samePublishedPolicy(existing PublishedPolicy, command PublishCommand) bool {
	if existing.IssuedBy == nil || existing.AuthorizationDecisionID == nil {
		return false
	}
	// Effective time is assigned by the service. An identical retry must
	// return the saved schedule even if midnight passed in the meantime.
	policy := command.Policy
	policy.EffectiveFrom = existing.Policy.EffectiveFrom
	policy.CreatedAt = existing.Policy.CreatedAt
	policy.SnapshotSHA256 = [32]byte{}
	normalized, _, err := NormalizePolicy(policy)
	return err == nil && normalized.SnapshotSHA256 == existing.Policy.SnapshotSHA256 &&
		*existing.IssuedBy == command.IssuedBy && existing.Reason == command.Reason
}

func secureRandomInt(minimum, maximum int64) (int64, error) {
	if minimum < 1 || maximum < minimum {
		return 0, ErrInput
	}
	width := new(big.Int).SetInt64(maximum - minimum + 1)
	value, err := cryptorand.Int(cryptorand.Reader, width)
	if err != nil {
		return 0, err
	}
	return value.Int64() + minimum, nil
}

func classifyDatabaseError(operation string, err error) error {
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		switch postgresError.Code {
		case "23505", "P0001":
			return fmt.Errorf("%w: %s: %v", ErrPolicyConflict, operation, err)
		case "23514", "23503", "40001":
			return fmt.Errorf("%w: %s: %v", ErrInvariant, operation, err)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

var _ Repository = (*PostgresRepository)(nil)
