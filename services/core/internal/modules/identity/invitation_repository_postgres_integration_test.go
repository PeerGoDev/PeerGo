package identity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/peergo/peergo/services/core/internal/generated/identitydb"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
	platformpostgres "github.com/peergo/peergo/services/core/internal/platform/postgres"
)

func TestPostgresInvitationResend(t *testing.T) {
	databaseURL := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := platformpostgres.RequireCurrentMigration(ctx, pool); err != nil {
		t.Fatal(err)
	}
	repository, err := NewPostgresInvitationRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	queries := identitydb.New(pool)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var enabled bool
	var maxInvites, minAge, minLevel int
	if err := pool.QueryRow(ctx, `
SELECT member_invites_enabled, max_invites_per_member, minimum_invite_account_age_days, minimum_invite_level
FROM identity.registration_policy WHERE singleton`).Scan(&enabled, &maxInvites, &minAge, &minLevel); err != nil {
		t.Fatal(err)
	}
	const setPolicy = `
UPDATE identity.registration_policy
SET member_invites_enabled = $1, max_invites_per_member = $2,
    minimum_invite_account_age_days = $3, minimum_invite_level = $4
WHERE singleton`
	exec(setPolicy, true, 1, 0, 1)
	defer func() {
		if _, err := pool.Exec(context.Background(), setPolicy, enabled, maxInvites, minAge, minLevel); err != nil {
			t.Errorf("restore invitation policy: %v", err)
		}
	}()

	now := time.Now().UTC().Truncate(time.Microsecond)
	decision := func() authz.Decision { return authz.Decision{ID: uuid.New(), Allow: true} }
	digest := func() []byte {
		sum := sha256.Sum256([]byte(uuid.NewString()))
		return sum[:]
	}
	issue := func(delivery []byte) (IssueInvitationCommand, MemberInvitation) {
		t.Helper()
		cmd := IssueInvitationCommand{
			ID: uuid.New(), UserID: uuid.New(), Authorization: decision(), OccurredAt: now,
			TokenSHA256: digest(), EmailBindingHMAC: digest(), Delivery: delivery,
		}
		exec(`
INSERT INTO identity.users (id, credential_ref, username, display_name, status, created_at, updated_at, email_verified_at)
VALUES ($1, $2, $3, '邀请重发测试', 'active', $4, $4, $4)`,
			cmd.UserID, uuid.New(), "resend-"+cmd.UserID.String()[:8], now.Add(-time.Hour))
		exec(`INSERT INTO identity.invitation_accounts (user_id, remaining_invites, updated_at) VALUES ($1, 1, $2)`, cmd.UserID, now)
		item, err := repository.Issue(ctx, cmd)
		if err != nil || item.ResendReady != (delivery != nil) || item.ResendAfter == nil || !item.ResendAfter.Equal(now.Add(120*time.Second)) {
			t.Fatalf("issue: %+v, %v", item, err)
		}
		return cmd, item
	}
	reject := func(cmd ResendInvitationCommand, want error) {
		t.Helper()
		if _, delivery, err := repository.Resend(ctx, cmd); !errors.Is(err, want) || delivery != nil {
			t.Fatalf("resend: got error %v, want %v and no delivery", err, want)
		}
	}
	checkLink := func(id uuid.UUID, token, binding []byte, valid bool) {
		t.Helper()
		got, err := queries.GetAvailableRegistrationInvitationForUpdate(ctx, identitydb.GetAvailableRegistrationInvitationForUpdateParams{
			TokenSha256: token, EmailBindingHmac: binding, AsOf: invitationTimestamp(now.Add(5 * time.Minute)),
		})
		if valid && (err != nil || got != id) || !valid && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("registration link valid=%t, got id %s, error %v", valid, got, err)
		}
	}
	checkAudit := func(issue IssueInvitationCommand, resend ResendInvitationCommand, hasDelivery bool, balance, events int) {
		t.Helper()
		var ok bool
		if err := pool.QueryRow(ctx, `
SELECT (invitation_delivery IS NOT NULL) = $2 AND last_email_attempt_at = $3
   AND issued_authorization_decision_id = $4 AND last_resend_authorization_decision_id = $5
   AND (SELECT remaining_invites FROM identity.invitation_accounts WHERE user_id = issuer_user_id) = $6
   AND (SELECT count(*) FROM identity.invitation_balance_events WHERE invitation_id = invitation.id) = $7
FROM identity.registration_invitations AS invitation WHERE id = $1`,
			issue.ID, hasDelivery, resend.OccurredAt, issue.Authorization.ID, resend.Authorization.ID, balance, events,
		).Scan(&ok); err != nil || !ok {
			t.Fatalf("unexpected delivery metadata, audit evidence or invitation quota: %v", err)
		}
	}

	issued, item := issue([]byte("sealed-by-vault"))
	historical, old := issue(nil)
	cmd := ResendInvitationCommand{
		InvitationID: item.ID, UserID: issued.UserID, OccurredAt: *item.ResendAfter, Authorization: decision(),
	}
	early := cmd
	early.OccurredAt = early.OccurredAt.Add(-time.Microsecond)
	reject(early, ErrInvitationResendCooldown)
	foreign := cmd
	foreign.UserID = historical.UserID
	reject(foreign, ErrInvitationUnavailable)
	exec(setPolicy, false, 1, 0, 1)
	reject(cmd, ErrInvitationDisabled)
	exec(setPolicy, true, 1, 30, 1)
	reject(cmd, ErrInvitationIneligible)
	exec(setPolicy, true, 1, 0, 1)

	// The issuing account has no slots left and is already at its cap.
	results := make(chan error, 4)
	for range cap(results) {
		go func() {
			got, envelope, err := repository.Resend(ctx, cmd)
			if err == nil && (got.ID != item.ID || !got.ExpiresAt.Equal(item.ExpiresAt) ||
				!bytes.Equal(envelope, issued.Delivery) || !got.ResendReady) {
				t.Error("resend changed the invitation, expiry or delivery")
			}
			results <- err
		}()
	}
	var accepted int
	for range cap(results) {
		if err := <-results; err == nil {
			accepted++
		} else if !errors.Is(err, ErrInvitationResendCooldown) {
			t.Fatalf("unexpected concurrent resend error: %v", err)
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted %d simultaneous resends", accepted)
	}
	checkAudit(issued, cmd, true, 0, 1)
	checkLink(item.ID, issued.TokenSHA256, issued.EmailBindingHMAC, true)
	_, history, total, _, err := repository.Overview(ctx, cmd.UserID, cmd.OccurredAt, 20, 0)
	if err != nil || total != 1 || len(history) != 1 || history[0].ResendAfter == nil ||
		!history[0].ResendReady || !history[0].ResendAfter.Equal(now.Add(240*time.Second)) {
		t.Fatalf("history after resend: %+v, %v", history, err)
	}
	expired := cmd
	expired.OccurredAt = item.ExpiresAt
	reject(expired, ErrInvitationUnavailable)
	revoked, err := repository.Revoke(ctx, RevokeInvitationCommand{
		InvitationID: item.ID, UserID: cmd.UserID, OccurredAt: now.Add(3 * time.Minute), Authorization: decision(),
	})
	if err != nil || revoked.ResendReady || revoked.ResendAfter != nil {
		t.Fatalf("revoke: %+v, %v", revoked, err)
	}
	checkAudit(issued, cmd, false, 1, 2)
	reject(cmd, ErrInvitationUnavailable)

	// The first resend of a historical invitation must prove the original
	// token and email. A failed check must not reserve a delivery attempt.
	verify := ResendInvitationCommand{
		InvitationID: old.ID, UserID: historical.UserID, OccurredAt: *old.ResendAfter, Authorization: decision(),
		Delivery: []byte("sealed-original"), TokenSHA256: historical.TokenSHA256, EmailBindingHMAC: historical.EmailBindingHMAC,
	}
	bad := verify
	bad.Delivery = nil
	reject(bad, ErrInvitationResendChanged)
	bad = verify
	bad.TokenSHA256 = nil
	reject(bad, ErrInvitationResendChanged)
	bad = verify
	bad.EmailBindingHMAC = nil
	reject(bad, ErrInvitationResendChanged)
	bad = verify
	bad.TokenSHA256 = digest()
	reject(bad, ErrInvitationResendMismatch)
	bad = verify
	bad.EmailBindingHMAC = digest()
	reject(bad, ErrInvitationResendMismatch)
	checkLink(old.ID, historical.TokenSHA256, historical.EmailBindingHMAC, true)
	var untouched bool
	if err := pool.QueryRow(ctx, `
SELECT invitation_delivery IS NULL AND last_email_attempt_at IS NULL
       AND last_resend_authorization_decision_id IS NULL AND expires_at = $2
FROM identity.registration_invitations WHERE id = $1`, old.ID, old.ExpiresAt).Scan(&untouched); err != nil || !untouched {
		t.Fatalf("failed verification modified invitation: %v", err)
	}
	updated, envelope, err := repository.Resend(ctx, verify)
	if err != nil || !bytes.Equal(envelope, verify.Delivery) || !updated.ResendReady ||
		updated.ID != old.ID || !updated.ExpiresAt.Equal(old.ExpiresAt) {
		t.Fatalf("historical resend: %+v, %v", updated, err)
	}
	checkAudit(historical, verify, true, 0, 1)
	checkLink(old.ID, historical.TokenSHA256, historical.EmailBindingHMAC, true)
	checkLink(old.ID, historical.TokenSHA256, bad.EmailBindingHMAC, false)
	reject(verify, ErrInvitationResendChanged)
	unbound := verify
	unbound.InvitationID, unbound.TokenSHA256 = uuid.New(), digest()
	exec(`
INSERT INTO identity.registration_invitations
    (id, token_sha256, source_kind, issuer_user_id, expires_at, issued_authorization_decision_id, created_at)
VALUES ($1, $2, 'member', $3, $4, $5, $6)`, unbound.InvitationID, unbound.TokenSHA256, unbound.UserID, old.ExpiresAt, uuid.New(), now)
	reject(unbound, ErrInvitationResendMismatch)
	legacy := verify
	legacy.InvitationID = uuid.New()
	exec(`
INSERT INTO identity.registration_invitations (id, token_sha256, source_kind, issuer_user_id, expires_at)
VALUES ($1, $2, 'legacy', $3, $4)`, legacy.InvitationID, digest(), legacy.UserID, old.ExpiresAt)
	reject(legacy, ErrInvitationUnavailable)

	registrationID := uuid.New()
	exec(`
INSERT INTO identity.registrations (id, user_id, username, display_name, admission_mode, invitation_id, created_at, updated_at)
VALUES ($1, $2, $3, '受邀者', 'invite', $4, $5, $5)`,
		registrationID, uuid.New(), "invitee-"+registrationID.String()[:8], old.ID, verify.OccurredAt)
	if n, err := queries.ClaimRegistrationInvitation(ctx, identitydb.ClaimRegistrationInvitationParams{
		InvitationID: old.ID, RegistrationID: invitationUUID(registrationID), ClaimedAt: invitationTimestamp(verify.OccurredAt),
	}); err != nil || n != 1 {
		t.Fatalf("claim invitation: %v", err)
	}
	reject(verify, ErrInvitationUnavailable)
	checkAudit(historical, verify, true, 0, 1)
	if n, err := queries.ConsumeRegistrationInvitation(ctx, identitydb.ConsumeRegistrationInvitationParams{
		InvitationID: old.ID, RegistrationID: invitationUUID(registrationID), ConsumedAt: invitationTimestamp(verify.OccurredAt),
	}); err != nil || n != 1 {
		t.Fatalf("consume invitation: %v", err)
	}
	reject(verify, ErrInvitationUnavailable)
	checkAudit(historical, verify, false, 0, 1)

	// Exercise the existing recovery batch in a transaction so cleanup cannot
	// affect unrelated registration fixtures in a shared test database.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	batch := identitydb.New(tx)
	lapsed, err := batch.InsertMemberInvitation(ctx, identitydb.InsertMemberInvitationParams{
		ID: uuid.New(), TokenSha256: digest(), EmailBindingHmac: digest(), InvitationDelivery: issued.Delivery,
		UserID: invitationUUID(issued.UserID), AuthorizationDecisionID: invitationUUID(uuid.New()),
		CreatedAt: invitationTimestamp(now.Add(-2 * time.Hour)), ExpiresAt: invitationTimestamp(now.Add(-time.Hour)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := batch.ReleaseStaleRegistrationReservations(ctx, identitydb.ReleaseStaleRegistrationReservationsParams{
		CreatedBefore: invitationTimestamp(now.Add(-time.Hour)), ResultLimit: 100,
	}); err != nil {
		t.Fatal(err)
	}
	var purged bool
	if err := tx.QueryRow(ctx, `
SELECT invitation_delivery IS NULL AND last_email_attempt_at = created_at
FROM identity.registration_invitations WHERE id = $1`, lapsed.ID).Scan(&purged); err != nil || !purged {
		t.Fatalf("expired delivery cleanup: purged=%t, err=%v", purged, err)
	}
}

func TestReadLiveHaremRewardQueryExecutes(t *testing.T) {
	databaseURL := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("pgxpool.New() error = %v", err)
	}
	t.Cleanup(pool.Close)
	if err := platformpostgres.RequireCurrentMigration(ctx, pool); err != nil {
		t.Fatalf("RequireCurrentMigration() error = %v", err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rollback-only integration transaction: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })

	network := InvitationNetwork{}
	if err := readLiveHaremReward(ctx, tx, uuid.New(), time.Now().UTC(), &network); err != nil {
		t.Fatalf("readLiveHaremReward() error = %v", err)
	}
	if network.LiveHaremReward.Policy.Revision == "" {
		t.Fatal("readLiveHaremReward() returned an empty policy revision")
	}
}
