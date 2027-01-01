package medals

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

// SicboTitleGranter rechecks the configured grantor at settlement time. A
// disabled account, expired grant or unmet MFA requirement blocks new awards.
type SicboTitleGranter struct {
	repository *PostgresRepository
	authorizer authz.Authorizer
}

// SicboTitleGrantError identifies one unavailable medal. The entire batch
// rolled back, so the remaining titles can be retried in a single transaction.
type SicboTitleGrantError struct {
	MedalID int64
	Err     error
}

func (e *SicboTitleGrantError) Error() string {
	return fmt.Sprintf("grant sicbo title medal %d: %v", e.MedalID, e.Err)
}

func (e *SicboTitleGrantError) Unwrap() error { return e.Err }

func sicboGrantError(medalID int64, err error) error {
	if errors.Is(err, ErrIdempotencyConflict) || errors.Is(err, ErrNotFound) ||
		errors.Is(err, ErrNotGrantable) || errors.Is(err, ErrAlreadyOwned) || errors.Is(err, ErrOutOfStock) {
		return &SicboTitleGrantError{MedalID: medalID, Err: err}
	}
	return err
}

func NewSicboTitleGranter(repository *PostgresRepository, authorizer authz.Authorizer) (*SicboTitleGranter, error) {
	if repository == nil || authorizer == nil {
		return nil, errors.New("sicbo medal repository and authorizer are required")
	}
	return &SicboTitleGranter{repository: repository, authorizer: authorizer}, nil
}

func validSicboGrant(command GrantCommand) bool {
	return command.ActorID != uuid.Nil && command.RequestID != uuid.Nil && command.UserID != uuid.Nil &&
		command.MedalID > 0 && (command.SicboSlot == "daily" || command.SicboSlot == "monthly") &&
		!command.OccurredAt.IsZero() && command.ExpiresAt != nil && command.ExpiresAt.After(command.OccurredAt) &&
		utf8.ValidString(command.Reason) && utf8.RuneCountInString(command.Reason) >= minimumReasonRunes &&
		utf8.RuneCountInString(command.Reason) <= maximumReasonRunes
}

func validSicboBatch(commands []GrantCommand) bool {
	if len(commands) == 0 || len(commands) > 4 {
		return false
	}
	first := commands[0]
	slots := make(map[string]int)
	for i, command := range commands {
		if !validSicboGrant(command) || command.UserID != first.UserID || command.ActorID != first.ActorID ||
			!command.OccurredAt.Equal(first.OccurredAt) {
			return false
		}
		slots[command.SicboSlot]++
		if slots[command.SicboSlot] > 2 {
			return false
		}
		for _, previous := range commands[:i] {
			if previous.MedalID == command.MedalID || previous.RequestID == command.RequestID {
				return false
			}
		}
	}
	return true
}

// GrantSicboTitles grants one member's daily and/or monthly awards at a single
// boundary. Publishing a revision per award would shift the second bonus past
// the start of the first settlement hour on the append-only timeline. If a
// member wins both titles for a slot, the last one in the input is worn.
func (granter *SicboTitleGranter) GrantSicboTitles(ctx context.Context, commands []GrantCommand) error {
	if !validSicboBatch(commands) {
		return ErrInput
	}
	actor := authz.StaffActor{Subject: authz.Subject{ID: commands[0].ActorID}}
	err := granter.repository.pool.QueryRow(ctx, `
SELECT status FROM identity.users WHERE id = $1`, actor.Subject.ID).Scan(&actor.Subject.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return authz.ErrForbidden
	}
	if err != nil {
		return fmt.Errorf("read sicbo grantor: %w", err)
	}
	commands = slices.Clone(commands)
	for i := range commands {
		decision, err := authz.AuthorizeStaffAction(ctx, granter.authorizer, actor, authz.ActionEconomyMedalGrant,
			authz.SiteScope(), time.Now().UTC(), "sicbo-title-medal")
		if err != nil {
			return err
		}
		commands[i].Authorization = decision
	}
	// Lock requests before the member and then definitions, in stable order
	// even when another worker received the titles in the opposite order.
	ordered := slices.Clone(commands)
	slices.SortFunc(ordered, func(a, b GrantCommand) int {
		return bytes.Compare(a.RequestID[:], b.RequestID[:])
	})
	return pgx.BeginFunc(ctx, granter.repository.pool, func(tx pgx.Tx) error {
		var pending []GrantCommand
		for _, command := range ordered {
			_, found, err := lockGrantRequest(ctx, tx, command)
			if err != nil {
				return sicboGrantError(command.MedalID, err)
			}
			if !found {
				pending = append(pending, command)
			}
		}
		if len(pending) == 0 {
			return nil
		}
		slices.SortFunc(pending, func(a, b GrantCommand) int {
			return cmp.Compare(a.MedalID, b.MedalID)
		})
		holdings := make(map[int64]int64, len(pending))
		for _, command := range pending {
			receipt, err := grantInTransaction(ctx, tx, command)
			if err != nil {
				return sicboGrantError(command.MedalID, err)
			}
			holdings[command.MedalID] = receipt.UserMedalID
		}
		for _, command := range commands {
			if holdingID, issued := holdings[command.MedalID]; issued {
				if err := wearSicboTitle(ctx, tx, command, holdingID); err != nil {
					return err
				}
			}
		}
		source := "sicbo-title:" + pending[0].RequestID.String()
		return appendBenefitRevisionAt(ctx, tx, pending[0].UserID, source, pending[0].OccurredAt)
	})
}

// The grant transaction already holds the member's medal lock. A title can
// displace only its own slot, leaving the other slot and ordinary medals alone.
func wearSicboTitle(ctx context.Context, tx pgx.Tx, command GrantCommand, holdingID int64) error {
	if _, err := tx.Exec(ctx, `
UPDATE economy.user_medals
SET state = 'owned', version = version + 1, updated_at = $3
WHERE user_id = $1 AND sicbo_slot = $2 AND state = 'wearing'`, command.UserID, command.SicboSlot, command.OccurredAt); err != nil {
		return fmt.Errorf("clear sicbo title slot: %w", err)
	}
	if _, err := tx.Exec(ctx, `
UPDATE economy.user_medals
SET state = 'wearing', sicbo_slot = $2, version = version + 1
WHERE id = $1`, holdingID, command.SicboSlot); err != nil {
		return fmt.Errorf("wear sicbo title: %w", err)
	}
	return nil
}
