package social

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type MentionUser struct {
	Username    string
	DisplayName string
}

const mentionUsernameLimit = 64

var mentionToken = regexp.MustCompile(`(?i:https?://[^\s，。！？；、]+)|@(?:\[("(?:[^"\\\r\n]|\\.)*")\]|([A-Za-z0-9][A-Za-z0-9_-]*))`)

func mentionedUsernames(body string) map[string]struct{} {
	usernames := make(map[string]struct{})
	for _, match := range mentionToken.FindAllStringSubmatchIndex(body, -1) {
		if start := match[0]; start > 0 && strings.ContainsRune(
			"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.+%/@-", rune(body[start-1]),
		) {
			continue
		}
		var username string
		switch {
		case match[2] >= 0:
			if err := json.Unmarshal([]byte(body[match[2]:match[3]]), &username); err != nil {
				continue
			}
		case match[4] >= 0:
			username = strings.ToLower(body[match[4]:match[5]])
		default:
			continue
		}
		if username != "" && !strings.ContainsRune(username, 0) && utf8.RuneCountInString(username) <= mentionUsernameLimit {
			usernames[username] = struct{}{}
		}
	}
	return usernames
}

func (service *PostService) SearchMentionUsers(ctx context.Context, cookieToken, query string) ([]MentionUser, error) {
	if _, err := service.authorizeRead(ctx, cookieToken); err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	if query == "" || !utf8.ValidString(query) || strings.ContainsRune(query, 0) || utf8.RuneCountInString(query) > mentionUsernameLimit {
		return nil, ErrPostInput
	}
	repository, ok := service.repository.(interface {
		SearchMentionUsers(context.Context, string, time.Time) ([]MentionUser, error)
	})
	if !ok {
		return nil, errors.New("social mention user repository is unavailable")
	}
	return repository.SearchMentionUsers(ctx, query, service.now().UTC())
}

func (repository *PostgresPostRepository) SearchMentionUsers(ctx context.Context, query string, now time.Time) ([]MentionUser, error) {
	rows, err := repository.pool.Query(ctx, `
SELECT member.username, member.display_name
FROM identity.users AS member
WHERE member.status = 'active'
  AND (starts_with(lower(member.username), lower($1)) OR starts_with(lower(member.display_name), lower($1)))
  AND NOT EXISTS (
      SELECT 1 FROM identity.account_restrictions AS restriction
      WHERE restriction.user_id = member.id AND restriction.kind = 'account_access'
        AND restriction.revoked_at IS NULL AND restriction.starts_at <= $2 AND restriction.expires_at > $2
  )
ORDER BY CASE WHEN lower(member.username) = lower($1) THEN 0
              WHEN starts_with(lower(member.username), lower($1)) THEN 1 ELSE 2 END,
         lower(member.username), member.id
LIMIT 8`, query, now)
	if err != nil {
		return nil, fmt.Errorf("search social mention users: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[MentionUser])
}

func projectSocialMentions(ctx context.Context, tx pgx.Tx, actorID uuid.UUID, postID int64, commentID *int64, previousBody, body string, now time.Time) error {
	previous := mentionedUsernames(previousBody)
	usernames := make([]string, 0)
	for name := range mentionedUsernames(body) {
		if _, existed := previous[name]; !existed {
			usernames = append(usernames, name)
		}
	}
	if len(usernames) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `
INSERT INTO social.interaction_notifications (
    id, recipient_user_id, actor_user_id, kind, post_id, comment_id, created_at
)
SELECT gen_random_uuid(), member.id, $1, 'mention', $2, $3, $4
FROM identity.users AS member
WHERE lower(member.username) IN (SELECT lower(name) FROM unnest($5::text[]) AS mentioned(name))
  AND member.status = 'active' AND member.id <> $1
  AND NOT EXISTS (
      SELECT 1 FROM identity.account_restrictions AS restriction
      WHERE restriction.user_id = member.id AND restriction.kind = 'account_access'
        AND restriction.revoked_at IS NULL AND restriction.starts_at <= $4 AND restriction.expires_at > $4
  )
  AND NOT EXISTS (
      SELECT 1 FROM social.interaction_notifications AS earlier
      WHERE earlier.recipient_user_id = member.id AND earlier.actor_user_id = $1
        AND earlier.post_id = $2 AND earlier.comment_id = $3
        AND earlier.kind IN ('post_comment', 'comment_reply')
  )
ON CONFLICT DO NOTHING`, actorID, postID, commentID, now, usernames)
	if err != nil {
		return fmt.Errorf("project social mentions: %w", err)
	}
	return nil
}
