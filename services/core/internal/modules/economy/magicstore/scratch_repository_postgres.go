package magicstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
	"github.com/peergo/peergo/services/core/internal/modules/economy/medals"
	"github.com/peergo/peergo/services/core/internal/modules/identity"
)

func (repository *PostgresRepository) BuyScratchPack(ctx context.Context, requestID, userID uuid.UUID, quantity int, expectedVersion int64, now time.Time) (ScratchPackReceipt, error) {
	gifted, allowed := scratchPackGift(quantity)
	if !allowed || requestID == uuid.Nil || userID == uuid.Nil || expectedVersion < 1 || now.IsZero() {
		return ScratchPackReceipt{}, ErrInput
	}
	tx, err := repository.pool.Begin(ctx)
	if err != nil {
		return ScratchPackReceipt{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockMember(ctx, tx, "magic-game", userID); err != nil {
		return ScratchPackReceipt{}, err
	}
	var receipt ScratchPackReceipt
	var purchaseVersion int64
	err = tx.QueryRow(ctx, `SELECT id, quantity, gifted, unit_price * quantity, settings_version
FROM economy.scratch_packs WHERE user_id=$1 AND request_id=$2`, userID, requestID).Scan(
		&receipt.ID, &receipt.Quantity, &receipt.Gifted, &receipt.Cost, &purchaseVersion)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ScratchPackReceipt{}, err
	}
	if err == nil {
		if receipt.Quantity != quantity || purchaseVersion != expectedVersion {
			return ScratchPackReceipt{}, ErrIdempotencyConflict
		}
		receipt.Replayed = true
		receipt.Stock, err = scratchStock(ctx, tx, userID)
		if err != nil {
			return ScratchPackReceipt{}, err
		}
		receipt.BalanceAfter, err = memberBalance(ctx, tx, userID)
		if err != nil {
			return ScratchPackReceipt{}, err
		}
		return receipt, tx.Commit(ctx)
	}
	settings, version, _, err := readSettings(ctx, tx, false)
	if err != nil {
		return ScratchPackReceipt{}, err
	}
	if !settings.GamesEnabled || !settings.Scratch.Enabled || !settings.Scratch.TicketMode {
		return ScratchPackReceipt{}, ErrGameDisabled
	}
	if version != expectedVersion {
		return ScratchPackReceipt{}, ErrShopPriceChanged
	}
	stock, err := scratchStock(ctx, tx, userID)
	if err != nil {
		return ScratchPackReceipt{}, err
	}
	if stock+quantity+gifted > ScratchStockCap {
		return ScratchPackReceipt{}, ErrHoldingLimit
	}
	packID := uuid.NewSHA1(scratchNamespace, []byte("pack:"+userID.String()+":"+requestID.String()))
	source := "scratch-pack:" + packID.String()
	transactionID := uuid.NewSHA1(packID, []byte("purchase"))
	cost := int64(quantity) * settings.Scratch.Price
	receipt = ScratchPackReceipt{ID: packID, Quantity: quantity, Gifted: gifted, Cost: cost, Stock: stock + quantity + gifted}
	digest, err := payloadDigest(struct {
		ID               uuid.UUID
		Quantity, Gifted int
		Cost, Version    int64
	}{packID, quantity, gifted, cost, version})
	if err != nil {
		return ScratchPackReceipt{}, err
	}
	transaction, err := repository.economy.RecordInTransaction(ctx, tx, economy.RecordCommand{
		TransactionID: transactionID, TransactionType: economy.TransactionScratchCardPurchase,
		IdempotencyKey: "scratch-pack:" + compactUUID(packID), SourceReference: source,
		PolicyRevision: fmt.Sprintf("magic-store-v%d", version), PayloadSHA256: digest, OccurredAt: now, RecordedAt: now,
		Postings: []economy.PostingInput{{AccountID: userID, Amount: -cost}, {AccountID: economy.MagicGameHouseID(), Amount: cost}},
	})
	if err != nil {
		return ScratchPackReceipt{}, classifyLedgerError(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO economy.scratch_packs
(id,user_id,request_id,quantity,gifted,remaining,unit_price,settings_version,purchase_transaction_id,purchased_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, packID, userID, requestID, quantity, gifted, quantity+gifted, settings.Scratch.Price, version, transactionID, now); err != nil {
		return ScratchPackReceipt{}, fmt.Errorf("record scratch pack purchase: %w", err)
	}
	receipt.BalanceAfter = balanceOf(transaction, userID)
	return receipt, tx.Commit(ctx)
}

func scratchStock(ctx context.Context, db querier, userID uuid.UUID) (int, error) {
	var stock int
	err := db.QueryRow(ctx, `SELECT COALESCE(sum(remaining),0)::integer
FROM economy.scratch_packs WHERE user_id=$1 AND remaining>0`, userID).Scan(&stock)
	return stock, err
}

type scratchPack struct {
	id            uuid.UUID
	transactionID uuid.UUID
	version       int64
	game          ScratchGame
}

func oldestScratchPack(ctx context.Context, db querier, userID uuid.UUID) (scratchPack, error) {
	var pack scratchPack
	var document []byte
	err := db.QueryRow(ctx, `SELECT pack.id, pack.purchase_transaction_id, pack.settings_version, revision.document->'scratch'
FROM economy.scratch_packs AS pack
JOIN economy.magic_store_settings_revisions AS revision ON revision.version=pack.settings_version
WHERE pack.user_id=$1 AND pack.remaining>0
ORDER BY pack.purchased_at, pack.id LIMIT 1`, userID).Scan(&pack.id, &pack.transactionID, &pack.version, &document)
	if err != nil {
		return pack, err
	}
	if err := json.Unmarshal(document, &pack.game); err != nil {
		return pack, fmt.Errorf("decode purchased scratch pool: %w", err)
	}
	if !pack.game.TicketMode || !validScratchRewards(pack.game) {
		return pack, fmt.Errorf("purchased scratch pool is invalid")
	}
	return pack, nil
}

func (repository *PostgresRepository) drawScratchTicket(ctx context.Context, tx pgx.Tx, requestID, userID uuid.UUID, now time.Time) (ScratchReceipt, error) {
	pack, err := oldestScratchPack(ctx, tx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ScratchReceipt{}, ErrScratchStockEmpty
	}
	if err != nil {
		return ScratchReceipt{}, err
	}
	index, err := drawScratchPrize(pack.game.Prizes)
	if err != nil {
		return ScratchReceipt{}, err
	}
	card := ScratchCard{ID: uuid.NewSHA1(scratchNamespace, []byte(userID.String()+":"+requestID.String())), Price: pack.game.Price, PurchasedAt: now}
	selected := pack.game.Prizes[index]
	if selected.Kind == ScratchMedal {
		if err := medals.GrantScratchMedal(ctx, tx, userID, now); errors.Is(err, medals.ErrAlreadyOwned) {
			redraw := append([]ScratchPrize(nil), pack.game.Prizes...)
			redraw[index].Weight = 0
			index, err = drawScratchPrize(redraw)
			if err != nil {
				return ScratchReceipt{}, err
			}
			selected = redraw[index]
		} else if err != nil {
			return ScratchReceipt{}, err
		}
	}
	card.PrizeIndex, card.PrizeLabel, card.RewardKind = index, selected.Label, selected.Kind
	if err := applyScratchReward(ctx, tx, userID, &card, selected, now); err != nil {
		return ScratchReceipt{}, err
	}
	var payoutID *uuid.UUID
	var balance int64
	if card.Prize > 0 {
		id := uuid.NewSHA1(card.ID, []byte("ticket-payout"))
		digest, err := payloadDigest(card)
		if err != nil {
			return ScratchReceipt{}, err
		}
		transaction, err := repository.economy.RecordInTransaction(ctx, tx, economy.RecordCommand{
			TransactionID: id, TransactionType: economy.TransactionScratchCardPayout,
			IdempotencyKey: "scratch-payout:" + compactUUID(card.ID), SourceReference: "scratch-card:" + card.ID.String(),
			PolicyRevision: fmt.Sprintf("magic-store-v%d", pack.version), PayloadSHA256: digest, OccurredAt: now, RecordedAt: now,
			Postings: []economy.PostingInput{{AccountID: economy.MagicGameHouseID(), Amount: -card.Prize}, {AccountID: userID, Amount: card.Prize}},
		})
		if err != nil {
			return ScratchReceipt{}, classifyLedgerError(err)
		}
		payoutID, balance = &id, balanceOf(transaction, userID)
	} else {
		balance, err = memberBalance(ctx, tx, userID)
		if err != nil {
			return ScratchReceipt{}, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE economy.scratch_packs SET remaining=remaining-1 WHERE id=$1`, pack.id); err != nil {
		return ScratchReceipt{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO economy.scratch_cards
(id,request_id,user_id,price,prize,prize_index,prize_label,settings_version,purchase_transaction_id,payout_transaction_id,purchased_at,pack_id,reward_kind,reward_days,reward_until)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`, card.ID, requestID, userID, card.Price, card.Prize, card.PrizeIndex, card.PrizeLabel,
		pack.version, pack.transactionID, payoutID, now, pack.id, card.RewardKind, card.RewardDays, card.RewardUntil); err != nil {
		return ScratchReceipt{}, fmt.Errorf("record scratch draw: %w", err)
	}
	return ScratchReceipt{Card: card, BalanceAfter: balance}, tx.Commit(ctx)
}

func applyScratchReward(ctx context.Context, tx pgx.Tx, userID uuid.UUID, card *ScratchCard, prize ScratchPrize, now time.Time) error {
	switch prize.Kind {
	case ScratchMagic:
		card.Prize = prize.Payout
	case ScratchMakeup:
		if err := lockMember(ctx, tx, "magic-shop", userID); err != nil {
			return err
		}
		held, err := itemQuantity(ctx, tx, userID, ItemMakeupCard)
		if err != nil {
			return err
		}
		if held >= 7 {
			card.RewardKind, card.Prize = ScratchMagic, prize.Payout
			return nil
		}
		_, err = adjustItem(ctx, tx, userID, ItemMakeupCard, 1, "scratch-card:"+card.ID.String(), now)
		return err
	case ScratchName:
		if err := lockMember(ctx, tx, "magic-shop", userID); err != nil {
			return err
		}
		style, err := readNameStyle(ctx, tx, userID, now)
		if err != nil {
			return err
		}
		capUntil, base, styleKey := now.AddDate(0, 0, 30), now, "violet"
		if style != nil {
			if style.Tier != NameStyleSolid || !style.ExpiresAt.Before(capUntil) {
				card.RewardKind, card.Prize = ScratchMagic, prize.Payout
				return nil
			}
			base, styleKey = style.ExpiresAt, style.StyleKey
		}
		until := base.AddDate(0, 0, prize.Days)
		if until.After(capUntil) {
			until = capUntil
		}
		card.RewardDays, card.RewardUntil = &prize.Days, &until
		return writeNameStyle(ctx, tx, userID, NameStyleSolid, styleKey, until, now)
	case ScratchVIP:
		if err := lockMember(ctx, tx, "magic-shop", userID); err != nil {
			return err
		}
		until, err := identity.ExtendVIPFromScratch(ctx, tx, userID, card.ID, now)
		if errors.Is(err, identity.ErrVIPPermanent) {
			card.RewardKind, card.Prize = ScratchMagic, prize.Payout
			return nil
		}
		if err != nil {
			return err
		}
		card.RewardDays, card.RewardUntil = &prize.Days, &until
	}
	return nil
}

func readScratchOverview(ctx context.Context, tx pgx.Tx, userID uuid.UUID, result *GamesOverview) error {
	var err error
	result.ScratchStock, err = scratchStock(ctx, tx, userID)
	if err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT
COALESCE((SELECT sum(quantity*unit_price)::bigint FROM economy.scratch_packs WHERE user_id=$1),0) +
COALESCE((SELECT sum(price)::bigint FROM economy.scratch_cards WHERE user_id=$1 AND pack_id IS NULL),0)`, userID).Scan(&result.ScratchTotalSpent); err != nil {
		return err
	}
	pack, err := oldestScratchPack(ctx, tx, userID)
	if err == nil {
		result.ScratchNextPool = &pack.game
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT account.username, card.prize_label, card.reward_kind, card.purchased_at
FROM economy.scratch_cards AS card JOIN identity.users AS account ON account.id=card.user_id
WHERE card.pack_id IS NOT NULL AND card.reward_kind <> 'none'
ORDER BY card.purchased_at DESC, card.id DESC LIMIT 25`)
	if err != nil {
		return err
	}
	result.ScratchWinners, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (ScratchWinner, error) {
		var winner ScratchWinner
		var username string
		err := row.Scan(&username, &winner.PrizeLabel, &winner.RewardKind, &winner.DrawnAt)
		runes := []rune(username)
		winner.Username = "***"
		if len(runes) > 1 {
			winner.Username = string(runes[0]) + winner.Username
		}
		if len(runes) > 2 {
			winner.Username += string(runes[len(runes)-1])
		}
		return winner, err
	})
	return err
}
