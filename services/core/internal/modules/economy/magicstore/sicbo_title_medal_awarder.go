package magicstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/peergo/peergo/services/core/internal/modules/authz"
	"github.com/peergo/peergo/services/core/internal/modules/economy/medals"
)

// TitleMedalGrantConfig names the staff account used by the worker. The live
// magic store settings supply the medal IDs, never a hard-coded mapping.
type TitleMedalGrantConfig struct {
	GrantorID uuid.UUID
	Logger    *slog.Logger
}

// TitleMedalGrantAwarder is the production TitleMedalAwarder. Every time the
// site's natural day (or natural month) closes it settles the completed period's
// title holders and grants each of them the bound time-limited medal, already
// worn, carrying an exact calendar expiry. Grants are idempotent per
// (kind, period, user): re-running after a restart or crash returns the stored
// receipt instead of issuing a second medal.
type TitleMedalGrantAwarder struct {
	pool    *pgxpool.Pool
	medals  *medals.SicboTitleGranter
	grantor uuid.UUID
	logger  *slog.Logger

	mu      sync.Mutex
	settled map[SicboTitleKind]string
}

// NewTitleMedalGrantAwarder validates the wiring and returns a ready awarder.
func NewTitleMedalGrantAwarder(pool *pgxpool.Pool, medalRepository *medals.SicboTitleGranter, config TitleMedalGrantConfig) (*TitleMedalGrantAwarder, error) {
	if pool == nil || medalRepository == nil || config.GrantorID == uuid.Nil {
		return nil, errors.New("sicbo title medal awarder configuration is invalid")
	}
	logger := config.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &TitleMedalGrantAwarder{
		pool:    pool,
		medals:  medalRepository,
		grantor: config.GrantorID,
		settled: make(map[SicboTitleKind]string, 4),
		logger:  logger,
	}, nil
}

// SettleSicboTitleMedals checks whether a completed natural day or month has
// not been settled by this process yet and, if so, grants the bound medals for
// its title holders. Periods are remembered in memory; a restart simply
// re-settles the latest completed day and month, which the deterministic
// grant request IDs turn into no-ops for already issued medals.
func (awarder *TitleMedalGrantAwarder) SettleSicboTitleMedals(ctx context.Context, now time.Time) error {
	now = now.UTC().Truncate(time.Microsecond)
	tx, err := awarder.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin sicbo title medal settle: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	settings, _, _, err := readSettings(ctx, tx, false)
	if err != nil {
		return err
	}
	if !settings.GamesEnabled || !settings.Sicbo.Enabled {
		return nil
	}
	location := settings.location()
	timezone := settings.Timezone
	windows := sicboSettledWindows(now, location)

	awarder.mu.Lock()
	bindings := settings.Sicbo.TitleMedals.bindings()
	needDay, needMonth := false, false
	for kind, id := range bindings {
		if id == 0 || awarder.settled[kind] == titlePeriod(kind, windows) {
			delete(bindings, kind)
			continue
		}
		needDay = needDay || IsDailySicboTitleKind(kind)
		needMonth = needMonth || IsMonthlySicboTitleKind(kind)
	}
	awarder.mu.Unlock()
	if !needDay && !needMonth {
		return nil
	}

	var daily, monthly SicboLeaderboards
	if needDay {
		// Read the day board as of its own midnight so "today" is exactly the
		// completed local day, not the day that is currently running.
		// excludeLiveDay=false: every settled day of the completed period counts.
		if daily, err = readSicboLeaderboards(ctx, tx, windows.DayStart, location, timezone, false); err != nil {
			return fmt.Errorf("read settled day leaderboard: %w", err)
		}
	}
	if needMonth {
		if monthly, err = readSicboLeaderboards(ctx, tx, windows.MonthStart, location, timezone, false); err != nil {
			return fmt.Errorf("read settled month leaderboard: %w", err)
		}
	}
	pending := make([]SicboTitleAward, 0, 4)
	for _, award := range ResolveSicboSettledTitleAwards(daily, monthly, windows) {
		if _, bound := bindings[award.Kind]; !bound {
			continue
		}
		if err := tx.QueryRow(ctx, `SELECT id FROM identity.users WHERE username = $1`, award.Username).Scan(&award.UserID); err != nil {
			return fmt.Errorf("resolve user id for title medal %s: %w", award.Username, err)
		}
		pending = append(pending, award)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit sicbo title medal settle read: %w", err)
	}

	for _, awards := range groupSicboAwards(pending) {
		awarder.grantAwards(ctx, awards, bindings, now)
	}

	awarder.mu.Lock()
	for kind := range bindings {
		awarder.settled[kind] = titlePeriod(kind, windows)
	}
	awarder.mu.Unlock()
	return nil
}

func titlePeriod(kind SicboTitleKind, windows SicboSettledWindows) string {
	if IsDailySicboTitleKind(kind) {
		return windows.DayPeriod
	}
	return windows.MonthPeriod
}

// Both slots can change at the same midnight. Combine those changes into one
// entitlement revision so the first reward hour includes the full bonus.
func groupSicboAwards(pending []SicboTitleAward) [][]SicboTitleAward {
	slices.SortStableFunc(pending, func(a, b SicboTitleAward) int {
		return a.OccurredAt.Compare(b.OccurredAt)
	})
	var groups [][]SicboTitleAward
	for _, award := range pending {
		index := slices.IndexFunc(groups, func(group []SicboTitleAward) bool {
			return group[0].UserID == award.UserID && group[0].OccurredAt.Equal(award.OccurredAt)
		})
		if index < 0 {
			groups = append(groups, []SicboTitleAward{award})
		} else {
			groups[index] = append(groups[index], award)
		}
	}
	return groups
}

func (awarder *TitleMedalGrantAwarder) grantAwards(ctx context.Context, awards []SicboTitleAward, bindings map[SicboTitleKind]int64, now time.Time) {
	awards = slices.DeleteFunc(awards, func(award SicboTitleAward) bool { return !award.ExpiresAt.After(now) })
	commands := make([]medals.GrantCommand, 0, len(awards))
	for _, award := range awards {
		slot := "daily"
		if IsMonthlySicboTitleKind(award.Kind) {
			slot = "monthly"
		}
		commands = append(commands, medals.GrantCommand{
			RequestID: sicboTitleMedalRequestID(award), UserID: award.UserID,
			MedalID: bindings[award.Kind], Reason: sicboTitleMedalReason(award),
			ActorID: awarder.grantor, OccurredAt: award.OccurredAt,
			ExpiresAt: &award.ExpiresAt, SicboSlot: slot,
		})
	}
	for len(commands) > 0 {
		err := awarder.medals.GrantSicboTitles(ctx, commands)
		if err == nil {
			break
		}
		if isSkippableTitleMedalError(err) {
			// The failed batch rolled back. Keep the other titles together
			// so that even the retry writes only one benefit revision.
			var failed *medals.SicboTitleGrantError
			if errors.As(err, &failed) {
				idx := slices.IndexFunc(commands, func(c medals.GrantCommand) bool { return c.MedalID == failed.MedalID })
				if idx >= 0 {
					awarder.logger.Warn("sicbo title medal skipped", "kind", awards[idx].Kind, "error", err)
					commands = slices.Delete(commands, idx, idx+1)
					awards = slices.Delete(awards, idx, idx+1)
					continue
				}
			}
			awarder.logger.Warn("sicbo title medals skipped", "user_id", awards[0].UserID, "error", err)
			return
		}
		awarder.logger.Error("sicbo title medal grant failed", "user_id", awards[0].UserID, "error", err)
		for _, award := range awards {
			delete(bindings, award.Kind)
		}
		return
	}
	for _, award := range awards {
		if err := awarder.insertTitleNotification(ctx, award, bindings[award.Kind]); err != nil {
			awarder.logger.Error("sicbo title medal notification failed", "kind", award.Kind, "error", err)
			// The grant and notification are both idempotent. Retry next tick.
			delete(bindings, award.Kind)
		}
	}
}

// insertTitleNotification writes one inbox row for a settled title. The magic
// bonus is snapshotted from the medal definition at settlement time so later
// staff edits never rewrite history, and the unique (recipient, kind, period)
// key makes re-settlement a no-op.
func (awarder *TitleMedalGrantAwarder) insertTitleNotification(ctx context.Context, award SicboTitleAward, medalID int64) error {
	_, err := awarder.pool.Exec(ctx, `
INSERT INTO community.sicbo_title_notifications (
    recipient_user_id, title_kind, period, medal_id, net_pnl, magic_bonus_bps,
    expires_at, created_at
)
SELECT $1, $2, $3, definition.id, $4, definition.magic_bonus_bps, $5, $6
FROM economy.medal_definitions AS definition
WHERE definition.id = $7
ON CONFLICT (recipient_user_id, title_kind, period) DO NOTHING`,
		award.UserID, string(award.Kind), award.Period, award.NetPnL,
		award.ExpiresAt, time.Now().UTC().Truncate(time.Microsecond), medalID)
	if err != nil {
		return fmt.Errorf("insert sicbo title notification: %w", err)
	}
	return nil
}

// isSkippableTitleMedalError marks grant failures that will not resolve by
// retrying the same award: the holding is already active, the medal definition
// is not grantable or out of stock, the medal system is switched off, or the
// idempotency key was already used for a different grant.
func isSkippableTitleMedalError(err error) bool {
	for _, target := range []error{
		medals.ErrAlreadyOwned, medals.ErrNotGrantable, medals.ErrOutOfStock,
		medals.ErrNotFound, medals.ErrRecipientNotFound, medals.ErrIdempotencyConflict,
		medals.ErrInput, medals.ErrDisabled, authz.ErrForbidden,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// sicboTitleMedalNamespace keeps the deterministic request IDs for
// title medals in their own UUID v5 namespace.
var sicboTitleMedalNamespace = uuid.MustParse("2c9b6a64-6d5e-4f0e-9a37-8c1f5e6b7a10")

func sicboTitleMedalKey(award SicboTitleAward) string {
	return fmt.Sprintf("sicbo-title-medal/%s/%s/%s", award.Kind, award.Period, award.UserID)
}

func sicboTitleMedalRequestID(award SicboTitleAward) uuid.UUID {
	return uuid.NewSHA1(sicboTitleMedalNamespace, []byte("request/"+sicboTitleMedalKey(award)))
}

func sicboTitleMedalReason(award SicboTitleAward) string {
	reason := fmt.Sprintf("骰宝%s自动授予：周期 %s，净盈亏 %+d，称号天数 %d",
		SicboTitleDisplayName(award.Kind), award.Period, award.NetPnL, award.TitleDays)
	if runes := []rune(reason); len(runes) > 400 {
		reason = string(runes[:400])
	}
	return reason
}
