package notifications

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

type SupportFeedback struct {
	ID              uuid.UUID
	SenderNumericID int64
	SenderUsername  string
	Title           string
	Content         string
	Status          string
	CreatedAt       time.Time
}

type SupportFeedbackPage struct {
	Items  []SupportFeedback
	Total  int64
	Limit  int
	Offset int
}

func (service *Service) ListSupportFeedback(ctx context.Context, actor authz.StaffActor, limit, offset int) (SupportFeedbackPage, error) {
	if limit < 1 || limit > MaximumLimit || offset < 0 || offset > MaximumOffset {
		return SupportFeedbackPage{}, ErrInput
	}
	if _, err := authz.AuthorizeStaffAction(ctx, service.authorizer, actor, authz.ActionNotificationFeedbackRead, authz.SiteScope(), service.now().UTC(), "support-feedback-inbox"); err != nil {
		return SupportFeedbackPage{}, err
	}
	return service.repository.ListSupportFeedback(ctx, limit, offset)
}

func (repository *PostgresRepository) ListSupportFeedback(ctx context.Context, limit, offset int) (SupportFeedbackPage, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return SupportFeedbackPage{}, fmt.Errorf("begin support inbox read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	page := SupportFeedbackPage{Items: make([]SupportFeedback, 0, limit), Limit: limit, Offset: offset}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM community.support_feedbacks`).Scan(&page.Total); err != nil {
		return SupportFeedbackPage{}, fmt.Errorf("count support feedback: %w", err)
	}
	rows, err := tx.Query(ctx, `
SELECT feedback.id, sender.numeric_id, sender.username, feedback.title, feedback.content, feedback.status, feedback.created_at
FROM community.support_feedbacks AS feedback
JOIN identity.users AS sender ON sender.id = feedback.sender_user_id
ORDER BY feedback.created_at DESC, feedback.id DESC
LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return SupportFeedbackPage{}, fmt.Errorf("list support feedback: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var item SupportFeedback
		if err := rows.Scan(&item.ID, &item.SenderNumericID, &item.SenderUsername, &item.Title, &item.Content, &item.Status, &item.CreatedAt); err != nil {
			return SupportFeedbackPage{}, fmt.Errorf("read support feedback: %w", err)
		}
		page.Items = append(page.Items, item)
	}
	if err := rows.Err(); err != nil {
		return SupportFeedbackPage{}, fmt.Errorf("read support inbox: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SupportFeedbackPage{}, fmt.Errorf("commit support inbox read: %w", err)
	}
	return page, nil
}
