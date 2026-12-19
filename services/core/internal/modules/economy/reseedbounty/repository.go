package reseedbounty

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

const (
	// FeeModeExtra 是历史规则：发布方在悬赏额之外额外承担手续费，接单人全额到账。
	FeeModeExtra = "extra"
	// FeeModeDeduct 是新规则：手续费从悬赏额内扣，接单人拿扣除手续费后的金额。
	FeeModeDeduct = "deduct"
)

var (
	ErrInput            = errors.New("invalid reseed bounty input")
	ErrClosed           = errors.New("bounty unavailable")
	ErrOfficialDisabled = errors.New("official reseed bounty is disabled")
	ErrLimit            = errors.New("reseed bounty limit reached")
	ErrConflict         = errors.New("an open bounty already exists for this torrent")
	ErrRelated          = errors.New("related parties cannot claim this bounty")
	ErrSelfClaim        = errors.New("publisher cannot claim their own bounty")
	ErrUploader         = errors.New("uploader cannot claim this official bounty")
	ErrPool             = errors.New("official bounty pool has insufficient funds")
	ErrRescueConflict   = errors.New("torrent already has an active zero-seed rescue")
	poolAccount         = uuid.MustParse("00000000-0000-7000-8000-000000000018")
	escrowAccount       = uuid.MustParse("00000000-0000-7000-8000-000000000019")
	ledgerNamespace     = uuid.MustParse("62b96c6d-f276-4a7e-9dfa-e5d91b8c7c3e")
)

// amountsForMode 按悬赏发布时锁定的费率模式计算冻结额与接单人到账额。
// 两种模式下手续费都进入官方奖金池，差额由发布方或接单人承担，取决于模式。
func amountsForMode(amount, fee int64, mode string) (reserved, payout int64) {
	if mode == FeeModeDeduct {
		return amount, amount - fee
	}
	return amount + fee, amount
}

type Repository struct {
	pool   *pgxpool.Pool
	ledger *economy.PostgresRepository
}

func NewRepository(pool *pgxpool.Pool) (*Repository, error) {
	ledger, err := economy.NewPostgresRepository(pool)
	if err != nil {
		return nil, err
	}
	return &Repository{pool: pool, ledger: ledger}, nil
}

func (r *Repository) beginWrite(ctx context.Context) (pgx.Tx, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	// All treasury operations, rate-limit checks and transitions share this
	// lock. The feature has small quotas and does not lock unrelated wallets.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('reseed-bounty',0))"); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

type Offer struct {
	ID               uuid.UUID
	TorrentID        int64
	Title            string
	Channel          string
	State            string
	Amount           int64
	Payout           int64
	SeedingHours     int
	ContinuationDays int
	AcceptUntil      time.Time
	Claims           int
	PublishedByMe    bool
	MyClaim          string
	MyHours          int
	SelfClaim        bool
}

func (r *Repository) List(ctx context.Context, userID uuid.UUID, torrentIDs []int64) ([]Offer, error) {
	rows, err := r.pool.Query(ctx, `
SELECT bounty.id,bounty.torrent_id,torrent.title,bounty.channel,bounty.state,bounty.amount,
       CASE WHEN bounty.fee_mode='deduct' THEN bounty.amount-bounty.fee ELSE bounty.amount END,
       bounty.seeding_hours,bounty.continuation_days,bounty.accept_until,
       (SELECT count(*)::int FROM economy.reseed_bounty_claims WHERE bounty_id=bounty.id),
       bounty.publisher_id=$1,
       CASE WHEN claim.user_id IS NULL THEN '' WHEN bounty.winner_id=$1 THEN 'won'
            WHEN claim.failed_at IS NOT NULL THEN 'failed' WHEN bounty.state<>'open' THEN 'ended'
            ELSE 'accepted' END,
       coalesce(claim.consecutive_hours,0),coalesce(claim.is_self_claim,false)
FROM economy.reseed_bounties bounty
JOIN torrents.torrents torrent ON torrent.id=bounty.torrent_id
LEFT JOIN economy.reseed_bounty_claims claim ON claim.bounty_id=bounty.id AND claim.user_id=$1
WHERE (cardinality($2::bigint[])>0 AND bounty.torrent_id=ANY($2) AND bounty.state='open' AND torrent.state='published')
   OR (coalesce(cardinality($2::bigint[]),0)=0 AND (bounty.publisher_id=$1 OR claim.user_id IS NOT NULL))
ORDER BY bounty.created_at DESC, bounty.id LIMIT 100`, userID, torrentIDs)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Offer])
}

type Publish struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	DecisionID uuid.UUID
	TorrentID  int64
	Amount     int64
	Official   bool
}

func (r *Repository) Publish(ctx context.Context, input Publish, now time.Time) error {
	if input.ID == uuid.Nil || input.UserID == uuid.Nil || input.TorrentID < 1 || input.Amount < 1 {
		return ErrInput
	}
	tx, err := r.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	channel := "member"
	if input.Official {
		channel = "official"
	}
	var replay bool
	err = tx.QueryRow(ctx, `SELECT publisher_id=$2 AND torrent_id=$3 AND amount=$4 AND channel=$5
FROM economy.reseed_bounties WHERE id=$1`, input.ID, input.UserID, input.TorrentID, input.Amount, channel).Scan(&replay)
	if err == nil {
		if replay {
			return tx.Commit(ctx)
		}
		return ErrConflict
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	policy, err := readPolicy(ctx, tx)
	if err != nil {
		return err
	}
	if !policy.Enabled {
		return ErrClosed
	}
	if input.Official && !policy.OfficialBountyEnabled {
		return ErrOfficialDisabled
	}
	if input.Amount > policy.MaximumMagic {
		return ErrInput
	}

	var uploader uuid.UUID
	var size int64
	var category string
	var zeroSince *time.Time
	err = tx.QueryRow(ctx, `
SELECT torrent.uploader_id,torrent.total_size_bytes,torrent.category_id,
       CASE WHEN swarm.seeders=0 AND swarm.observed_at>=$2::timestamptz-interval '5 minutes'
                 AND swarm.observed_at>=torrent.state_changed_at
            THEN coalesce(swarm.zero_seed_since,swarm.observed_at) END
FROM torrents.torrents torrent LEFT JOIN catalog.torrent_swarm_stats swarm ON swarm.torrent_id=torrent.id
WHERE torrent.id=$1 AND torrent.state='published' FOR SHARE OF torrent`, input.TorrentID, now).Scan(&uploader, &size, &category, &zeroSince)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrClosed
	}
	if err != nil {
		return err
	}
	if input.Official && zeroSince == nil {
		return ErrClosed
	}
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM economy.reseed_bounties WHERE torrent_id=$1 AND state='open')", input.TorrentID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrConflict
	}
	// 同一份做种只能拿一份奖励：进行中的救援认领与悬赏互斥。
	var rescueActive bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM economy.zero_seed_rescues
WHERE torrent_id=$1 AND settled_at IS NULL AND cancelled_at IS NULL)`, input.TorrentID).Scan(&rescueActive); err != nil {
		return err
	}
	if rescueActive {
		return ErrRescueConflict
	}
	var published int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM economy.reseed_bounties
WHERE publisher_id=$1 AND created_at>=$2`, input.UserID, weekStart(now)).Scan(&published); err != nil {
		return err
	}
	if published >= policy.PublishPerWeek {
		return ErrLimit
	}

	fee := input.Amount * int64(policy.FeePercent) / 100
	reserved, _ := amountsForMode(input.Amount, fee, FeeModeDeduct)
	source := input.UserID
	if input.Official {
		source = poolAccount
		var balance int64
		if err := tx.QueryRow(ctx, "SELECT balance FROM economy.magic_accounts WHERE id=$1", poolAccount).Scan(&balance); err != nil {
			return err
		}
		if balance < reserved {
			return ErrPool
		}
	}
	funded, err := r.transfer(ctx, tx, input.ID, "fund", economy.TransactionReseedBountyFund, now,
		economy.PostingInput{AccountID: source, Amount: -reserved}, economy.PostingInput{AccountID: escrowAccount, Amount: reserved})
	if err != nil {
		return err
	}
	seedingHours, continuationDays := policy.SeedingHours, policy.ContinuationDays
	if channel == "official" {
		seedingHours, continuationDays = policy.OfficialSeedingHours, policy.OfficialContinuationDays
	}
	_, err = tx.Exec(ctx, `
INSERT INTO economy.reseed_bounties
(id,torrent_id,publisher_id,channel,amount,fee,fee_mode,seeding_hours,continuation_days,acceptance_days,survival_days,created_at,accept_until,next_window,
 uploader_id,size_bytes,category_id,zero_since,excluded_from_trial,decision_id,funding_transaction_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)`,
		input.ID, input.TorrentID, input.UserID, channel, input.Amount, fee, FeeModeDeduct,
		seedingHours, continuationDays, policy.AcceptanceDays, policy.SurvivalDays, now, now.AddDate(0, 0, policy.AcceptanceDays), nextFullHour(now),
		uploader, size, category, zeroSince, zeroSince == nil, input.DecisionID, funded)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) Accept(ctx context.Context, id, userID, decisionID uuid.UUID, now time.Time) error {
	tx, err := r.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var existing bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM economy.reseed_bounty_claims WHERE bounty_id=$1 AND user_id=$2)", id, userID).Scan(&existing); err != nil {
		return err
	}
	if existing {
		return tx.Commit(ctx)
	}
	var publisher, uploader uuid.UUID
	var official bool
	var days int
	err = tx.QueryRow(ctx, `
SELECT bounty.publisher_id,bounty.uploader_id,bounty.channel='official',bounty.acceptance_days
FROM economy.reseed_bounties bounty JOIN torrents.torrents torrent ON torrent.id=bounty.torrent_id
WHERE bounty.id=$1 AND bounty.state='open' AND bounty.accept_until>$2 AND torrent.state='published'`, id, now).Scan(&publisher, &uploader, &official, &days)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrClosed
	}
	if err != nil {
		return err
	}
	// Official bounties keep the original restrictions: the publisher and
	// the original uploader must never claim them. Member bounties allow the
	// same account to publish and accept (self-claim); the fee is still
	// charged on publish, and the claim is flagged so trial evaluation can
	// exclude it as an automation sample.
	if official && publisher == userID {
		return ErrSelfClaim
	}
	if official && uploader == userID {
		return ErrUploader
	}
	selfClaim := publisher == userID
	// relatedMembers would match an account to itself via the shared-IP
	// observation, so a self-claim must skip that check entirely.
	if !selfClaim {
		related, err := relatedMembers(ctx, tx, publisher, userID)
		if err != nil {
			return err
		}
		if related {
			return ErrRelated
		}
	}
	policy, err := readPolicy(ctx, tx)
	if err != nil {
		return err
	}
	if !policy.Enabled {
		return ErrClosed
	}
	var count int
	year, month, _ := now.UTC().Date()
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM economy.reseed_bounty_claims WHERE user_id=$1 AND accepted_at>=$2`, userID, time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)).Scan(&count); err != nil {
		return err
	}
	if count >= policy.AcceptPerMonth {
		return ErrLimit
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO economy.reseed_bounty_claims (bounty_id,user_id,accepted_at,starts_at,start_by,is_self_claim,decision_id)
VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, userID, now, nextFullHour(now), now.AddDate(0, 0, days), selfClaim, decisionID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE economy.reseed_bounties SET
next_window=CASE WHEN NOT EXISTS (SELECT 1 FROM economy.reseed_bounty_claims WHERE bounty_id=$1 AND user_id<>$2 AND failed_at IS NULL)
                 THEN $3 ELSE next_window END WHERE id=$1`, id, userID, nextFullHour(now)); err != nil {
		return err
	}
	// 通知发布者有人接单：悬赏进入核实阶段，避免发布者只能靠刷新页面猜进度。
	// 按接单人去重，同一悬赏多人接单时每条都能送达。
	if _, err := tx.Exec(ctx, `
INSERT INTO community.reseed_bounty_notifications (bounty_id,recipient_user_id,actor_user_id,kind,created_at)
VALUES ($1,$2,$3,'reseed_bounty_accepted',$4)
ON CONFLICT (bounty_id,recipient_user_id,actor_user_id,kind) DO NOTHING`, id, publisher, userID, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func relatedMembers(ctx context.Context, tx pgx.Tx, left, right uuid.UUID) (bool, error) {
	var related bool
	err := tx.QueryRow(ctx, `
WITH RECURSIVE ancestors(origin,member) AS (
    SELECT person,person FROM unnest(ARRAY[$1::uuid,$2::uuid]) AS person
    UNION
    SELECT ancestors.origin,edge.inviter_user_id FROM ancestors
    JOIN identity.invitation_relationships edge ON edge.invitee_user_id=ancestors.member
)
SELECT EXISTS(SELECT 1 FROM ancestors WHERE origin<>member AND member IN ($1,$2))
    OR EXISTS(SELECT 1 FROM identity.user_network_observations a
              JOIN identity.user_network_observations b ON a.ip_address=b.ip_address
              WHERE a.user_id=$1 AND b.user_id=$2)`, left, right).Scan(&related)
	return related, err
}

func (r *Repository) transfer(ctx context.Context, tx pgx.Tx, id uuid.UUID, action string, kind economy.TransactionType, now time.Time, postings ...economy.PostingInput) (uuid.UUID, error) {
	key := fmt.Sprintf("reseed-bounty:%s:%s", action, id)
	result, err := r.ledger.RecordInTransaction(ctx, tx, economy.RecordCommand{
		TransactionID: uuid.NewSHA1(ledgerNamespace, []byte(key)), TransactionType: kind, IdempotencyKey: key,
		SourceReference: "reseed-bounty:" + id.String(), PayloadSHA256: sha256.Sum256(fmt.Appendf(nil, "%s:%v", key, postings)),
		OccurredAt: now, RecordedAt: now, Postings: postings,
	})
	return result.ID, err
}

func weekStart(now time.Time) time.Time {
	now = now.UTC().Truncate(24 * time.Hour)
	return now.AddDate(0, 0, -(int(now.Weekday())+6)%7)
}

func nextFullHour(now time.Time) time.Time {
	floor := now.Truncate(time.Hour)
	if floor.Equal(now) {
		return floor
	}
	return floor.Add(time.Hour)
}
