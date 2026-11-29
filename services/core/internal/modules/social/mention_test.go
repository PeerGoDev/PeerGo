package social

import (
	"crypto/sha256"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMentionTokensIgnoreEmailsAndURLs(t *testing.T) {
	body := "你好@Sky-Blue，@sky-blue。邮箱 me+test@domain.invalid，链接 https://example.test/@not_a_user，" +
		"@second_user，@" + strings.Repeat("x", 65) + ` @["旧站 用户"] @["\u0000"]`
	want := map[string]struct{}{"sky-blue": {}, "second_user": {}, "旧站 用户": {}}
	if got := mentionedUsernames(body); !reflect.DeepEqual(got, want) {
		t.Fatalf("mentions = %v, want %v", got, want)
	}
}

func TestPostgresSocialMentionsKeepOneNotificationPerSource(t *testing.T) {
	databaseURL := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	now := time.Now().UTC().Truncate(time.Microsecond)
	author := insertCommentIntegrationUser(t, ctx, pool, "mention-author", now)
	first := insertCommentIntegrationUser(t, ctx, pool, "mention-first", now)
	second := insertCommentIntegrationUser(t, ctx, pool, "mention-second", now)
	inactive := insertCommentIntegrationUser(t, ctx, pool, "mention-inactive", now)
	if _, err := pool.Exec(ctx, "UPDATE identity.users SET status = 'disabled' WHERE id = $1", inactive); err != nil {
		t.Fatal(err)
	}
	username := func(id uuid.UUID) string {
		t.Helper()
		var name string
		if err := pool.QueryRow(ctx, "SELECT username FROM identity.users WHERE id = $1", id).Scan(&name); err != nil {
			t.Fatal(err)
		}
		return name
	}
	authorName, firstName, secondName, inactiveName := username(author), username(first), username(second), username(inactive)
	postRepository, err := NewPostgresPostRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	matches, err := postRepository.SearchMentionUsers(ctx, strings.ToUpper(firstName), now)
	if err != nil || len(matches) != 1 || matches[0].Username != firstName {
		t.Fatalf("mention search = %v, %v", matches, err)
	}
	matches, err = postRepository.SearchMentionUsers(ctx, inactiveName, now)
	if err != nil || len(matches) != 0 {
		t.Fatalf("inactive mention search = %v, %v", matches, err)
	}

	body := fmt.Sprintf("欢迎@%s，同时 @%s。测试邮件 test@%s.invalid 和 @%s。", firstName, strings.ToUpper(firstName), secondName, inactiveName)
	postID := uuid.New()
	command := createPostCommand{
		PublicID: postID, RequestID: uuid.New(), AuthorID: author, BoardID: "general", Body: body, CreatedAt: now,
		CreateBodySHA256: createPostInputSHA256(body, "general", nil, nil, nil, nil),
	}
	for range 2 {
		if _, err := postRepository.Create(ctx, command); err != nil {
			t.Fatal(err)
		}
	}
	load := func(recipient uuid.UUID) SocialNotificationPage {
		t.Helper()
		page, err := postRepository.ListNotifications(ctx, recipient, SocialNotificationQuery{Category: SocialNotificationReplies, Limit: 20}, now.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	page := load(first)
	if len(page.Items) != 1 || page.UnreadCount != 1 || page.Items[0].Kind != SocialNotificationMention ||
		page.Items[0].PostID == nil || *page.Items[0].PostID != postID || page.Items[0].CommentID != nil {
		t.Fatalf("post mention = %+v", page)
	}
	if load(second).Total != 0 || load(inactive).Total != 0 {
		t.Fatal("email address or inactive user created a mention")
	}
	if _, err := postRepository.MarkNotificationRead(ctx, first, page.Items[0].ID, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := postRepository.Update(ctx, updatePostCommand{
		PostID: postID, AuthorID: author, ExpectedVersion: 1,
		Body: body + " 新提及 @" + secondName, UpdatedAt: now.Add(2 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if page := load(first); page.Total != 1 || page.UnreadCount != 0 {
		t.Fatalf("editing re-notified an existing mention: %+v", page)
	}
	if page := load(second); page.Total != 1 || page.Items[0].Kind != SocialNotificationMention {
		t.Fatalf("edited post mention = %+v", page)
	}

	commentRepository, err := NewPostgresCommentRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	commentID := uuid.New()
	commentBody := fmt.Sprintf("@%s 和 @%s 可以来看看。", authorName, firstName)
	if _, err := commentRepository.Create(ctx, createCommentCommand{
		PublicID: commentID, RequestID: uuid.New(), AuthorID: second, Target: PostCommentTarget(postID),
		Body: commentBody, CreateBodySHA256: sha256.Sum256([]byte(commentBody)), CreatedAt: now.Add(3 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if page := load(author); page.Total != 1 || page.Items[0].Kind != SocialNotificationPostComment {
		t.Fatalf("mention duplicated the regular comment notification: %+v", page)
	}
	if page := load(first); page.Total != 2 || page.Items[0].Kind != SocialNotificationMention ||
		page.Items[0].CommentID == nil || *page.Items[0].CommentID != commentID {
		t.Fatalf("comment mention = %+v", page)
	}
	legacyName := "旧站 用户 " + inactive.String()[:8]
	if _, err := pool.Exec(ctx, "UPDATE identity.users SET status = 'active', username = $2 WHERE id = $1", inactive, legacyName); err != nil {
		t.Fatal(err)
	}
	matches, err = postRepository.SearchMentionUsers(ctx, legacyName, now)
	if err != nil || len(matches) != 1 || matches[0].Username != legacyName {
		t.Fatalf("legacy mention search = %v, %v", matches, err)
	}
	if _, err := commentRepository.Update(ctx, updateCommentCommand{
		CommentID: commentID, AuthorID: second, ExpectedVersion: 1,
		Body: fmt.Sprintf("%s 新提及 @[%q]", commentBody, legacyName), UpdatedAt: now.Add(4 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if page := load(inactive); page.Total != 1 || page.Items[0].Kind != SocialNotificationMention ||
		page.Items[0].CommentID == nil || *page.Items[0].CommentID != commentID {
		t.Fatalf("edited comment mention = %+v", page)
	}
}
