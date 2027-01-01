package magicstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

var (
	sicboNamespace     = uuid.MustParse("6b0f8f51-3c1e-4a8a-9a52-6f1d2a4b9c14")
	sicboRoundLockName = "magic-sicbo-round"
)

func lockSicbo(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, sicboRoundLockName); err != nil {
		return fmt.Errorf("lock sicbo: %w", err)
	}
	return nil
}

const sicboRoundColumns = `id, round_number, status, seed_sha256, seed, odds, opens_at, lock_at, draw_at,
dice_small, dice_middle, dice_large, total_stake, total_payout, bet_count, drawn_at`

func scanSicboRound(row pgx.Row) (SicboRound, error) {
	var round SicboRound
	var digest, oddsJSON []byte
	var small, middle, large pgtype.Int4
	var drawnAt pgtype.Timestamptz
	if err := row.Scan(&round.ID, &round.RoundNumber, &round.Status, &digest, &round.Seed, &oddsJSON,
		&round.OpensAt, &round.LockAt, &round.DrawAt, &small, &middle, &large, &round.TotalStake,
		&round.TotalPayout, &round.BetCount, &drawnAt); err != nil {
		return SicboRound{}, err
	}
	copy(round.SeedSHA256[:], digest)
	if err := json.Unmarshal(oddsJSON, &round.Odds); err != nil {
		return SicboRound{}, fmt.Errorf("decode sicbo odds: %w", err)
	}
	round.OpensAt, round.LockAt, round.DrawAt = round.OpensAt.UTC(), round.LockAt.UTC(), round.DrawAt.UTC()
	if small.Valid && middle.Valid && large.Valid {
		dice := SicboDice{int(small.Int32), int(middle.Int32), int(large.Int32)}
		analysis := AnalyzeSicbo(dice)
		round.Dice, round.Analysis = &dice, &analysis
	}
	if drawnAt.Valid {
		value := drawnAt.Time.UTC()
		round.DrawnAt = &value
	}
	return round, nil
}

// ensureOpenSicboRound returns the open round, creating one when sicbo is
// enabled and none exists. Callers must hold the sicbo advisory lock.
func ensureOpenSicboRound(ctx context.Context, tx pgx.Tx, settings Settings, now time.Time) (*SicboRound, error) {
	round, err := scanSicboRound(tx.QueryRow(ctx, `SELECT `+sicboRoundColumns+`
FROM economy.sicbo_rounds WHERE status = 'open' FOR UPDATE`))
	if err == nil {
		return &round, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read open sicbo round: %w", err)
	}
	if !settings.GamesEnabled || !settings.Sicbo.Enabled {
		return nil, nil
	}
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return nil, fmt.Errorf("generate sicbo seed: %w", err)
	}
	digest := sha256.Sum256(seed)
	oddsJSON, err := json.Marshal(settings.Sicbo.Odds)
	if err != nil {
		return nil, fmt.Errorf("encode sicbo odds: %w", err)
	}
	id := uuid.New()
	drawAt := now.Add(time.Duration(settings.Sicbo.RoundSeconds) * time.Second)
	lockAt := drawAt.Add(-time.Duration(settings.Sicbo.LockSeconds) * time.Second)
	created, err := scanSicboRound(tx.QueryRow(ctx, `
INSERT INTO economy.sicbo_rounds (
    id, status, seed_sha256, seed, odds, opens_at, lock_at, draw_at, created_at, updated_at
) VALUES ($1, 'open', $2, $3, $4, $5, $6, $7, $5, $5)
RETURNING `+sicboRoundColumns,
		id, digest[:], seed, oddsJSON, now, lockAt, drawAt))
	if err != nil {
		return nil, fmt.Errorf("create sicbo round: %w", err)
	}
	return &created, nil
}

// PlaceSicboBet stakes magic on the current open round. It locks the round,
// enforces the one-bet-per-member rule, records a balanced ledger transaction
// (member -> game house), and is fully idempotent on request_id.
func (repository *PostgresRepository) PlaceSicboBet(ctx context.Context, command SicboCommand) (SicboReceipt, error) {
	requestID, userID, now := command.RequestID, command.UserID, command.Now
	if requestID == uuid.Nil || userID == uuid.Nil || command.RoundID == uuid.Nil || now.IsZero() ||
		!validSicboBetType(command.BetType) || command.Amount < 1 {
		return SicboReceipt{}, ErrInput
	}
	if command.BetType == SicboNumber {
		if _, valid := parseSicboNumbers(command.BetNumber); !valid {
			return SicboReceipt{}, ErrInput
		}
	} else if command.BetNumber != "" {
		return SicboReceipt{}, ErrInput
	}

	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return SicboReceipt{}, fmt.Errorf("begin sicbo bet: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockSicbo(ctx, tx); err != nil {
		return SicboReceipt{}, err
	}

	// Idempotent replay.
	var replay SicboBet
	var replayType, replayNumber string
	var replayPayout pgtype.Int8
	var replayWin pgtype.Bool
	var replayNumberNull pgtype.Text
	err = tx.QueryRow(ctx, `
SELECT bet.id, bet.round_id, round.round_number, bet.user_id, account.username,
       bet.bet_type, bet.bet_number, bet.amount, bet.odds_bps, bet.payout, bet.is_win, bet.placed_at
FROM economy.sicbo_bets AS bet
JOIN economy.sicbo_rounds AS round ON round.id = bet.round_id
JOIN identity.users AS account ON account.id = bet.user_id
WHERE bet.user_id = $1 AND bet.request_id = $2`, userID, requestID).Scan(
		&replay.ID, &replay.RoundID, &replay.RoundNumber, &replay.UserID, &replay.Username,
		&replayType, &replayNumberNull, &replay.Amount, &replay.OddsBPS,
		&replayPayout, &replayWin, &replay.PlacedAt)
	if err == nil {
		replay.BetType = SicboBetType(replayType)
		if replayNumberNull.Valid {
			replayNumber = replayNumberNull.String
		}
		if replay.RoundID != command.RoundID || replay.BetType != command.BetType || replayNumber != command.BetNumber || replay.Amount != command.Amount {
			return SicboReceipt{}, ErrIdempotencyConflict
		}
		replay.BetNumber = replayNumber
		applySicboBetResult(&replay, replayPayout, replayWin)
		if replay.BalanceAfter, err = memberBalance(ctx, tx, userID); err != nil {
			return SicboReceipt{}, err
		}
		return SicboReceipt{Bet: replay, BalanceAfter: replay.BalanceAfter, Replayed: true}, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return SicboReceipt{}, fmt.Errorf("read sicbo replay: %w", err)
	}

	settings, version, _, err := readSettings(ctx, tx, false)
	if err != nil {
		return SicboReceipt{}, err
	}
	if !settings.GamesEnabled || !settings.Sicbo.Enabled {
		return SicboReceipt{}, ErrGameDisabled
	}
	if command.Amount < settings.Sicbo.MinimumBet || command.Amount > settings.Sicbo.MaximumBet {
		return SicboReceipt{}, ErrInput
	}
	round, err := scanSicboRound(tx.QueryRow(ctx, `SELECT `+sicboRoundColumns+`
FROM economy.sicbo_rounds WHERE status = 'open' AND id = $1 FOR UPDATE`, command.RoundID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SicboReceipt{}, ErrSicboClosed
	}
	if err != nil {
		return SicboReceipt{}, fmt.Errorf("read requested sicbo round: %w", err)
	}
	if now.Before(round.OpensAt) || !now.Before(round.LockAt) {
		return SicboReceipt{}, ErrSicboClosed
	}
	// One bet per member per round: check before touching the ledger so a
	// duplicate bet returns a clean 409 instead of a constraint violation.
	var existingBet int
	err = tx.QueryRow(ctx, `SELECT 1 FROM economy.sicbo_bets WHERE round_id = $1 AND user_id = $2`,
		round.ID, userID).Scan(&existingBet)
	if err == nil {
		return SicboReceipt{}, ErrSicboBetLimit
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return SicboReceipt{}, fmt.Errorf("check sicbo bet limit: %w", err)
	}
	// Daily bet limit: count today's placed bets in the site-local calendar day.
	todayBets, err := readSicboTodayBets(ctx, tx, userID, now, settings.location())
	if err != nil {
		return SicboReceipt{}, err
	}
	if todayBets >= int64(settings.Sicbo.DailyBetLimit) {
		return SicboReceipt{}, ErrSicboDailyBetLimit
	}

	oddsBPS := sicboOddsFor(command.BetType, command.BetNumber, round.Odds)

	betID := uuid.NewSHA1(sicboNamespace, []byte(userID.String()+":"+requestID.String()))
	transactionID := uuid.NewSHA1(sicboNamespace, append(betID[:], 't'))
	payload, err := payloadDigest(struct {
		BetID     string `json:"bet_id"`
		RoundID   string `json:"round_id"`
		UserID    string `json:"user_id"`
		BetType   string `json:"bet_type"`
		BetNumber string `json:"bet_number"`
		Amount    int64  `json:"amount"`
		Version   int64  `json:"settings_version"`
	}{betID.String(), round.ID.String(), userID.String(), string(command.BetType), command.BetNumber, command.Amount, version})
	if err != nil {
		return SicboReceipt{}, err
	}
	transaction, err := repository.economy.RecordInTransaction(ctx, tx, economy.RecordCommand{
		TransactionID: transactionID, TransactionType: economy.TransactionSicboStake,
		IdempotencyKey:  "sicbo-stake:" + compactUUID(betID),
		SourceReference: "sicbo-bet:" + betID.String(),
		PolicyRevision:  fmt.Sprintf("sicbo-v%d", version),
		PayloadSHA256:   payload, OccurredAt: now, RecordedAt: now,
		Postings: []economy.PostingInput{
			{AccountID: userID, Amount: -command.Amount},
			{AccountID: economy.MagicGameHouseID(), Amount: command.Amount},
		},
	})
	if err != nil {
		return SicboReceipt{}, classifyLedgerError(err)
	}

	_, err = tx.Exec(ctx, `
INSERT INTO economy.sicbo_bets (
    id, request_id, round_id, user_id, bet_type, bet_number, amount, odds_bps,
    stake_transaction_id, placed_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		betID, requestID, round.ID, userID, string(command.BetType), nullableSicboNumber(command.BetNumber),
		command.Amount, oddsBPS, transactionID, now)
	if err != nil {
		return SicboReceipt{}, fmt.Errorf("insert sicbo bet: %w", err)
	}
	if _, err := tx.Exec(ctx, `
UPDATE economy.sicbo_rounds
SET total_stake = total_stake + $2, bet_count = bet_count + 1,
    version = version + 1, updated_at = $3
WHERE id = $1`, round.ID, command.Amount, now); err != nil {
		return SicboReceipt{}, fmt.Errorf("update sicbo round stake: %w", err)
	}
	var username string
	if err := tx.QueryRow(ctx, `SELECT username FROM identity.users WHERE id = $1`, userID).Scan(&username); err != nil {
		return SicboReceipt{}, fmt.Errorf("read sicbo bet username: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SicboReceipt{}, fmt.Errorf("commit sicbo bet: %w", err)
	}

	bet := SicboBet{
		ID: betID, RoundID: round.ID, RoundNumber: round.RoundNumber, UserID: userID,
		Username: username, BetType: command.BetType, BetNumber: command.BetNumber,
		Amount: command.Amount, OddsBPS: oddsBPS, PlacedAt: now,
	}
	return SicboReceipt{Bet: bet, BalanceAfter: balanceOf(transaction, userID)}, nil
}

func sicboOddsFor(betType SicboBetType, betNumber string, odds SicboOdds) int64 {
	switch betType {
	case SicboBig, SicboSmall:
		return odds.BigSmallBPS
	case SicboTriple:
		return odds.TripleAnyBPS
	case SicboStraight:
		return odds.StraightAnyBPS
	case SicboNumber:
		// A winning number must match the pick. Its shape fixes the odds.
		pick, valid := parseSicboNumbers(betNumber)
		if valid {
			return SicboMultiplier(betType, betNumber, AnalyzeSicbo(pick), odds)
		}
	}
	return 0
}

func nullableSicboNumber(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func applySicboBetResult(bet *SicboBet, payout pgtype.Int8, win pgtype.Bool) {
	if payout.Valid {
		value := payout.Int64
		bet.Payout = &value
	}
	if win.Valid {
		value := win.Bool
		bet.IsWin = &value
	}
}

// sicboBetRow is the settlement view of one bet in a drawn round.
type sicboBetRow struct {
	id        uuid.UUID
	userID    uuid.UUID
	betType   SicboBetType
	betNumber string
	amount    int64
}

// NextDrawAt is the server deadline for the open round, or zero when
// there is none. It is returned even on startup when no draw was due.
type SicboDrawResult struct {
	Drawn      bool
	NextDrawAt time.Time
}

// DrawDueSicboRound settles the open round once its draw time has passed and
// opens the next one. It is safe to run from several processes: the round is
// serialized through the advisory lock and a single transaction.
func (repository *PostgresRepository) DrawDueSicboRound(ctx context.Context, now time.Time) (SicboDrawResult, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return SicboDrawResult{}, fmt.Errorf("begin sicbo draw: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockSicbo(ctx, tx); err != nil {
		return SicboDrawResult{}, err
	}
	settings, _, _, err := readSettings(ctx, tx, false)
	if err != nil {
		return SicboDrawResult{}, err
	}
	round, err := ensureOpenSicboRound(ctx, tx, settings, now)
	if err != nil {
		return SicboDrawResult{}, err
	}
	if round == nil {
		return SicboDrawResult{}, tx.Commit(ctx)
	}
	if round.DrawAt.After(now) {
		return SicboDrawResult{NextDrawAt: round.DrawAt}, tx.Commit(ctx)
	}

	dice := DrawSicboDice(round.Seed, round.ID)
	analysis := AnalyzeSicbo(dice)

	rows, err := tx.Query(ctx, `
SELECT id, user_id, bet_type, COALESCE(bet_number, ''), amount
FROM economy.sicbo_bets WHERE round_id = $1 ORDER BY placed_at, id`, round.ID)
	if err != nil {
		return SicboDrawResult{}, fmt.Errorf("list sicbo bets: %w", err)
	}
	bets := make([]sicboBetRow, 0, 64)
	for rows.Next() {
		var bet sicboBetRow
		var betType, betNumber string
		if err := rows.Scan(&bet.id, &bet.userID, &betType, &betNumber, &bet.amount); err != nil {
			rows.Close()
			return SicboDrawResult{}, fmt.Errorf("scan sicbo bet: %w", err)
		}
		bet.betType, bet.betNumber = SicboBetType(betType), betNumber
		bets = append(bets, bet)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return SicboDrawResult{}, fmt.Errorf("finish sicbo bets: %w", err)
	}

	totalPayout := int64(0)
	for index, bet := range bets {
		multiplier := SicboMultiplier(bet.betType, bet.betNumber, analysis, round.Odds)
		payout := int64(0)
		if multiplier > 0 {
			payout = bet.amount * multiplier / 10000
		}
		isWin := payout > 0
		var payoutTxID *uuid.UUID
		if isWin {
			txID := uuid.NewSHA1(sicboNamespace, []byte(fmt.Sprintf("%s:payout:%d", round.ID, index)))
			payload, err := payloadDigest(struct {
				RoundID string    `json:"round_id"`
				BetID   string    `json:"bet_id"`
				Dice    SicboDice `json:"dice"`
				Payout  int64     `json:"payout"`
			}{round.ID.String(), bet.id.String(), dice, payout})
			if err != nil {
				return SicboDrawResult{}, err
			}
			if _, err := repository.economy.RecordInTransaction(ctx, tx, economy.RecordCommand{
				TransactionID: txID, TransactionType: economy.TransactionSicboPayout,
				IdempotencyKey:  fmt.Sprintf("sicbo-payout:%s:%d", compactUUID(round.ID), index),
				SourceReference: fmt.Sprintf("sicbo-round:%s:%d", compactUUID(round.ID), index),
				PolicyRevision:  fmt.Sprintf("sicbo-round-%d", round.RoundNumber),
				PayloadSHA256:   payload, OccurredAt: now, RecordedAt: now,
				Postings: []economy.PostingInput{
					{AccountID: economy.MagicGameHouseID(), Amount: -payout},
					{AccountID: bet.userID, Amount: payout},
				},
			}); err != nil {
				return SicboDrawResult{}, fmt.Errorf("sicbo payout: %w", err)
			}
			payoutTxID = &txID
			totalPayout += payout
		}
		// drawn_at mirrors the round's drawn_at (also `now` below) so the
		// settlement-time index lets month/title/rank/stat queries range-scan
		// bets directly without joining sicbo_rounds.
		if _, err := tx.Exec(ctx, `
UPDATE economy.sicbo_bets
SET payout = $2, is_win = $3, payout_transaction_id = $4, drawn_at = $5
WHERE id = $1`, bet.id, payout, isWin, payoutTxID, now); err != nil {
			return SicboDrawResult{}, fmt.Errorf("update sicbo bet result: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `
UPDATE economy.sicbo_rounds
SET status = 'drawn', dice_small = $2, dice_middle = $3, dice_large = $4,
    total_payout = $5, drawn_at = $6, version = version + 1, updated_at = $6
WHERE id = $1`, round.ID, dice[0], dice[1], dice[2], totalPayout, now); err != nil {
		return SicboDrawResult{}, fmt.Errorf("settle sicbo round: %w", err)
	}
	next, err := ensureOpenSicboRound(ctx, tx, settings, now)
	if err != nil {
		return SicboDrawResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SicboDrawResult{}, fmt.Errorf("commit sicbo draw: %w", err)
	}
	result := SicboDrawResult{Drawn: true}
	if next != nil {
		result.NextDrawAt = next.DrawAt
	}
	return result, nil
}

// readSicboOverview loads the current round, recent results and the member's
// recent bets for the games page.
func readSicboOverview(ctx context.Context, tx pgx.Tx, userID uuid.UUID, settings Settings, now time.Time) (*SicboRound, []SicboRound, []SicboBet, error) {
	var current *SicboRound
	open, err := scanSicboRound(tx.QueryRow(ctx, `SELECT `+sicboRoundColumns+`
FROM economy.sicbo_rounds WHERE status = 'open'`))
	switch {
	case err == nil:
		current = &open
		current.Seed = nil
		if current.MyBet, err = readMySicboBet(ctx, tx, current.ID, userID); err != nil {
			return nil, nil, nil, err
		}
	case errors.Is(err, pgx.ErrNoRows):
		if err := lockSicbo(ctx, tx); err != nil {
			return nil, nil, nil, err
		}
		if current, err = ensureOpenSicboRound(ctx, tx, settings, now); err != nil {
			return nil, nil, nil, err
		}
		if current != nil {
			current.Seed = nil
		}
	default:
		return nil, nil, nil, fmt.Errorf("read open sicbo round: %w", err)
	}

	// Empty draws have no participants and are omitted by the history and
	// trend views. The partial index is ordered by round_number.
	rows, err := tx.Query(ctx, `SELECT `+sicboRoundColumns+`
FROM economy.sicbo_rounds WHERE status = 'drawn' AND bet_count > 0
ORDER BY round_number DESC LIMIT 60`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list recent sicbo rounds: %w", err)
	}
	recent := make([]SicboRound, 0, 60)
	for rows.Next() {
		round, err := scanSicboRound(rows)
		if err != nil {
			rows.Close()
			return nil, nil, nil, fmt.Errorf("scan sicbo round: %w", err)
		}
		recent = append(recent, round)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("finish sicbo rounds: %w", err)
	}

	// Always include the member's own bet. Only the latest ten rows render
	// other players, so limit those details in SQL before joining usernames.
	if len(recent) > 0 {
		roundIDs := make([]uuid.UUID, 0, len(recent))
		index := make(map[uuid.UUID]int, len(recent))
		for i := range recent {
			roundIDs = append(roundIDs, recent[i].ID)
			index[recent[i].ID] = i
		}
		rows, err := tx.Query(ctx, `
SELECT bet.id, bet.round_id, round.round_number, bet.user_id, account.username,
       bet.bet_type, COALESCE(bet.bet_number, ''), bet.amount, bet.odds_bps, bet.payout, bet.is_win, bet.placed_at
FROM unnest($1::uuid[]) WITH ORDINALITY AS history(round_id, position)
CROSS JOIN LATERAL (
    SELECT b.* FROM economy.sicbo_bets AS b
    WHERE b.round_id = history.round_id AND (history.position <= 10 OR b.user_id = $2)
    ORDER BY (b.user_id = $2) DESC, b.placed_at, b.id LIMIT 20
) AS bet
JOIN economy.sicbo_rounds AS round ON round.id = bet.round_id
JOIN identity.users AS account ON account.id = bet.user_id
ORDER BY history.position, bet.placed_at, bet.id`, roundIDs, userID)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("list sicbo round bets: %w", err)
		}
		bets, err := scanSicboBets(rows)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, bet := range bets {
			i := index[bet.RoundID]
			if bet.UserID == userID {
				recent[i].MyBet = &bet
			}
			if i < 10 {
				recent[i].Bets = append(recent[i].Bets, bet)
			}
		}
	}

	// Recent bets are site-wide so the leaderboard / P&L board can aggregate
	// real data across all players. Each row carries username so the UI can
	// still highlight the viewer's own bets.
	betRows, err := tx.Query(ctx, `
SELECT bet.id, bet.round_id, round.round_number, bet.user_id, account.username,
       bet.bet_type, COALESCE(bet.bet_number, ''), bet.amount, bet.odds_bps, bet.payout, bet.is_win, bet.placed_at
FROM economy.sicbo_bets AS bet
JOIN economy.sicbo_rounds AS round ON round.id = bet.round_id
JOIN identity.users AS account ON account.id = bet.user_id
ORDER BY bet.placed_at DESC LIMIT 20`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list recent sicbo bets: %w", err)
	}
	recentBets, err := scanSicboBets(betRows)
	if err != nil {
		return nil, nil, nil, err
	}
	return current, recent, recentBets, nil
}

func readMySicboBet(ctx context.Context, tx pgx.Tx, roundID, userID uuid.UUID) (*SicboBet, error) {
	rows, err := tx.Query(ctx, `
SELECT bet.id, bet.round_id, round.round_number, bet.user_id, account.username,
       bet.bet_type, COALESCE(bet.bet_number, ''), bet.amount, bet.odds_bps, bet.payout, bet.is_win, bet.placed_at
FROM economy.sicbo_bets AS bet
JOIN economy.sicbo_rounds AS round ON round.id = bet.round_id
JOIN identity.users AS account ON account.id = bet.user_id
WHERE bet.round_id = $1 AND bet.user_id = $2`, roundID, userID)
	if err != nil {
		return nil, fmt.Errorf("read my sicbo bet: %w", err)
	}
	bets, err := scanSicboBets(rows)
	if err != nil {
		return nil, err
	}
	if len(bets) == 0 {
		return nil, nil
	}
	return &bets[0], nil
}

func scanSicboBets(rows pgx.Rows) ([]SicboBet, error) {
	defer rows.Close()
	result := make([]SicboBet, 0, 20)
	for rows.Next() {
		var bet SicboBet
		var betType, betNumber string
		var payout pgtype.Int8
		var win pgtype.Bool
		if err := rows.Scan(&bet.ID, &bet.RoundID, &bet.RoundNumber, &bet.UserID, &bet.Username,
			&betType, &betNumber, &bet.Amount, &bet.OddsBPS, &payout, &win, &bet.PlacedAt); err != nil {
			return nil, fmt.Errorf("scan sicbo bet: %w", err)
		}
		bet.BetType, bet.BetNumber = SicboBetType(betType), betNumber
		applySicboBetResult(&bet, payout, win)
		bet.PlacedAt = bet.PlacedAt.UTC()
		result = append(result, bet)
	}
	return result, rows.Err()
}
