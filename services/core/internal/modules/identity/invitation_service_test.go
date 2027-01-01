package identity

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

type invitationAuthenticatorStub struct {
	session WebSession
}

func (stub invitationAuthenticatorStub) CurrentSession(context.Context, string) (WebSession, error) {
	return stub.session, nil
}

func (stub invitationAuthenticatorStub) AuthenticateWrite(context.Context, string, string) (WebSession, error) {
	return stub.session, nil
}

type invitationAuthorizerStub struct {
	requests []authz.Request
}

func (stub *invitationAuthorizerStub) Authorize(_ context.Context, request authz.Request) (authz.Decision, error) {
	stub.requests = append(stub.requests, request)
	return authz.Decision{
		ID: uuid.New(), Allow: true, Reason: authz.ReasonAllowed,
		GrantID: uuid.New(), GrantVersion: 1, MandateID: uuid.New(),
		RoleID: "member", PolicyVersion: "test-v1",
		EffectiveUntil: request.Context.Now.Add(time.Hour),
	}, nil
}

type invitationRepositoryStub struct {
	snapshot      invitationIssuerSnapshot
	items         []MemberInvitation
	total         int
	command       IssueInvitationCommand
	issueErr      error
	resendCommand ResendInvitationCommand
	resendErr     error
	resendCount   int
}

type invitationEmailVaultStub struct {
	registered   bool
	recipient    string
	token        string
	expiresAt    time.Time
	sends        int
	sendErr      error
	sealErr      error
	sealedFor    [2]uuid.UUID
	deliveredFor [2]uuid.UUID
	delivery     []byte
}

func (stub *invitationEmailVaultStub) EmailRegistered(context.Context, string) (bool, error) {
	return stub.registered, nil
}

func (stub *invitationEmailVaultStub) SealInvitationEmail(_ context.Context, issuerID, id uuid.UUID, recipient, token string) ([]byte, error) {
	stub.sealedFor = [2]uuid.UUID{issuerID, id}
	stub.recipient, stub.token = recipient, token
	return []byte("sealed"), stub.sealErr
}

func (stub *invitationEmailVaultStub) SendSealedInvitationEmail(_ context.Context, issuerID, id uuid.UUID, delivery []byte, expiresAt time.Time) error {
	stub.sends++
	stub.deliveredFor, stub.delivery, stub.expiresAt = [2]uuid.UUID{issuerID, id}, delivery, expiresAt
	return stub.sendErr
}

func (stub *invitationRepositoryStub) Overview(context.Context, uuid.UUID, time.Time, int, int) (invitationIssuerSnapshot, []MemberInvitation, int, InvitationNetwork, error) {
	return stub.snapshot, stub.items, stub.total, InvitationNetwork{}, nil
}

func (stub *invitationRepositoryStub) Issue(_ context.Context, command IssueInvitationCommand) (MemberInvitation, error) {
	stub.command = command
	if stub.issueErr != nil {
		return MemberInvitation{}, stub.issueErr
	}
	return MemberInvitation{ID: command.ID, Source: InvitationRecordMember, Status: InvitationStatusAvailable, EmailBound: true, CreatedAt: command.OccurredAt, ExpiresAt: command.OccurredAt.Add(7 * 24 * time.Hour)}, nil
}

func (stub *invitationRepositoryStub) Resend(_ context.Context, command ResendInvitationCommand) (MemberInvitation, []byte, error) {
	stub.resendCount++
	stub.resendCommand = command
	if stub.resendErr != nil {
		return MemberInvitation{}, nil, stub.resendErr
	}
	delivery := command.Delivery
	if len(delivery) == 0 {
		delivery = []byte("previous")
	}
	return MemberInvitation{ID: command.InvitationID, Source: InvitationRecordMember, Status: InvitationStatusAvailable, EmailBound: true, ResendReady: true, ExpiresAt: command.OccurredAt.Add(time.Hour)}, delivery, nil
}

func (stub *invitationRepositoryStub) Revoke(context.Context, RevokeInvitationCommand) (MemberInvitation, error) {
	return MemberInvitation{}, nil
}

func TestInvitationOverviewExplainsAccountAgeBlocker(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.August, 17, 8, 0, 0, 0, time.UTC)
	userID := uuid.New()
	repository := &invitationRepositoryStub{snapshot: invitationIssuerSnapshot{
		MemberInvitesEnabled: true, InviteValidDays: 7, MaxInvitesPerMember: 5,
		MinimumInviteAccountAgeDays: 30, MinimumInviteLevel: 2,
		Status: "active", EmailVerified: true, CreatedAt: now.Add(-10 * 24 * time.Hour),
		CurrentLevel: 3, UsedInvites: 1, RemainingInvites: 4,
	}}
	authorizer := &invitationAuthorizerStub{}
	service, err := NewInvitationService(
		invitationAuthenticatorStub{session: WebSession{User: User{ID: userID}}},
		authorizer, repository, &invitationEmailVaultStub{}, func() time.Time { return now },
	)
	if err != nil {
		t.Fatalf("NewInvitationService() error = %v", err)
	}
	overview, err := service.Overview(context.Background(), "cookie", 20, 0)
	if err != nil {
		t.Fatalf("Overview() error = %v", err)
	}
	if overview.Eligibility.Eligible || overview.Eligibility.Blocker != InvitationBlockerAccountAge ||
		overview.Eligibility.CurrentAccountAgeDays != 10 || overview.Eligibility.RemainingInvites != 4 {
		t.Fatalf("eligibility = %+v", overview.Eligibility)
	}
	if len(authorizer.requests) != 1 || authorizer.requests[0].Action != authz.ActionInvitationReadSelf {
		t.Fatalf("authorization requests = %+v", authorizer.requests)
	}
}

func TestInvitationIssueReturnsOneTimeTokenAndPersistsSealedDelivery(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.August, 17, 8, 0, 0, 0, time.UTC)
	userID := uuid.New()
	repository := &invitationRepositoryStub{}
	authorizer := &invitationAuthorizerStub{}
	vault := &invitationEmailVaultStub{}
	service, err := NewInvitationService(
		invitationAuthenticatorStub{session: WebSession{User: User{ID: userID}}},
		authorizer, repository, vault, func() time.Time { return now },
	)
	if err != nil {
		t.Fatalf("NewInvitationService() error = %v", err)
	}
	service.random = func(target []byte) (int, error) {
		for index := range target {
			target[index] = byte(index + 1)
		}
		return len(target), nil
	}
	result, err := service.Issue(context.Background(), "cookie", "csrf", "Member@Example.COM ")
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if len(result.Token) != 43 || repository.command.UserID != userID || repository.command.ID == uuid.Nil {
		t.Fatalf("result=%+v command=%+v", result, repository.command)
	}
	if !result.EmailSent || vault.sends != 1 || vault.recipient != "member@example.com" ||
		string(repository.command.Delivery) != "sealed" || vault.sealedFor != [2]uuid.UUID{userID, result.Invitation.ID} ||
		vault.sealedFor != vault.deliveredFor || string(vault.delivery) != "sealed" ||
		vault.token != result.Token || !vault.expiresAt.Equal(result.Invitation.ExpiresAt) {
		t.Fatal("invitation was not sent exactly once with the bound recipient, issued token and actual expiry")
	}
	wantDigest := sha256.Sum256([]byte(result.Token))
	if string(repository.command.TokenSHA256) != string(wantDigest[:]) || string(repository.command.TokenSHA256) == result.Token {
		t.Fatalf("repository received a non-canonical digest")
	}
	wantBinding := invitationEmailBindingHMAC(result.Token, "member@example.com")
	if string(repository.command.EmailBindingHMAC) != string(wantBinding) ||
		string(repository.command.EmailBindingHMAC) == "member@example.com" || !result.Invitation.EmailBound {
		t.Fatalf("repository received a non-canonical email binding")
	}
	if len(authorizer.requests) != 1 || authorizer.requests[0].Action != authz.ActionInvitationIssueSelf {
		t.Fatalf("authorization requests = %+v", authorizer.requests)
	}
}

func TestResendUsesSavedDeliveryWithoutNewTokenOrIssue(t *testing.T) {
	t.Parallel()
	issuer, id := uuid.New(), uuid.New()
	repo, vault, auth := &invitationRepositoryStub{}, &invitationEmailVaultStub{}, &invitationAuthorizerStub{}
	service, err := NewInvitationService(invitationAuthenticatorStub{session: WebSession{User: User{ID: issuer}}}, auth, repo, vault, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	service.random = func([]byte) (int, error) { t.Fatal("ordinary resend created a token"); return 0, nil }
	resend := func() (InvitationIssueResult, error) {
		return service.Resend(t.Context(), "cookie", "csrf", id, "", "")
	}
	result, err := resend()
	if err != nil || result.Token != "" || !result.EmailSent || result.Invitation.ID != id || repo.command.ID != uuid.Nil ||
		len(repo.resendCommand.Delivery) != 0 || vault.sends != 1 || vault.deliveredFor != [2]uuid.UUID{issuer, id} ||
		string(vault.delivery) != "previous" || vault.sealedFor != [2]uuid.UUID{} || !vault.expiresAt.Equal(result.Invitation.ExpiresAt) {
		t.Fatalf("unexpected resend result, err=%v", err)
	}
	if len(auth.requests) != 1 || auth.requests[0].Action != authz.ActionInvitationIssueSelf || repo.resendCommand.UserID != issuer {
		t.Fatal("resend lacks issuer authorization")
	}
	for _, fail := range []error{ErrInvitationResendCooldown, ErrInvitationUnavailable, ErrInvitationResendChanged, ErrInvitationIneligible} {
		repo.resendErr = fail
		if _, err := resend(); !errors.Is(err, fail) || vault.sends != 1 {
			t.Fatalf("unexpected delivery on reservation failure: %v", err)
		}
	}
	repo.resendErr = nil
	vault.sendErr = ErrInvitationResendCooldown
	if _, err := resend(); !errors.Is(err, ErrInvitationResendCooldown) {
		t.Fatalf("lost vault cooldown: %v", err)
	}
	vault.sendErr = errors.New("unavailable")
	result, err = resend()
	if err != nil || result.EmailSent || result.Token != "" || repo.command.ID != uuid.Nil {
		t.Fatal("failed resend must not reveal a credential or charge another invite")
	}
}

func TestHistoricalResendVerifiesOriginalRecipientAndTokenBeforeDelivery(t *testing.T) {
	t.Parallel()
	issuer, id := uuid.New(), uuid.New()
	repo, vault := &invitationRepositoryStub{}, &invitationEmailVaultStub{}
	service, err := NewInvitationService(invitationAuthenticatorStub{session: WebSession{User: User{ID: issuer}}}, &invitationAuthorizerStub{}, repo, vault, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	service.random = func([]byte) (int, error) {
		t.Fatal("a resend must never create a new token")
		return 0, nil
	}
	resend := func(email, token string) (InvitationIssueResult, error) {
		return service.Resend(t.Context(), "cookie", "csrf", id, email, token)
	}
	const recipient = "member@example.com"
	const original = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	for _, tc := range []struct {
		address, token string
	}{{recipient, ""}, {"", original}, {"invalid", original}, {recipient, "short"}, {recipient, original[:42] + "!"}} {
		if _, err := resend(tc.address, tc.token); !errors.Is(err, ErrInvitationInput) {
			t.Fatalf("invalid resend: %v", err)
		}
	}
	vault.sealErr = errors.New("unavailable")
	if _, err := resend(recipient, original); !errors.Is(err, ErrInvitationEmailDirectoryUnavailable) || repo.resendCount != 0 || vault.sends != 0 {
		t.Fatalf("changed link before seal: %v", err)
	}
	vault.sealErr = nil
	for _, failure := range []error{ErrInvitationResendChanged, ErrInvitationResendMismatch} {
		repo.resendErr = failure
		if result, err := resend(recipient, original); !errors.Is(err, failure) || vault.sends != 0 || result.Token != "" {
			t.Fatal("a failed check must never send mail or expose a token")
		}
	}
	repo.resendErr = nil
	result, err := resend(" Member@Example.com ", original)
	c := repo.resendCommand
	sum := sha256.Sum256([]byte(original))
	if err != nil || !result.EmailSent || result.Token != "" || original != vault.token || vault.recipient != recipient ||
		vault.sends != 1 || string(vault.delivery) != "sealed" || vault.deliveredFor != [2]uuid.UUID{issuer, id} || vault.sealedFor != vault.deliveredFor ||
		c.InvitationID != id || c.UserID != issuer || repo.command.ID != uuid.Nil || string(c.TokenSHA256) != string(sum[:]) ||
		string(c.EmailBindingHMAC) != string(invitationEmailBindingHMAC(original, recipient)) {
		t.Fatalf("incorrect historical resend: %v", err)
	}
}

func TestInvitationIssueRejectsRegisteredEmailBeforeTokenCreation(t *testing.T) {
	t.Parallel()
	repository := &invitationRepositoryStub{}
	vault := &invitationEmailVaultStub{registered: true}
	service, err := NewInvitationService(
		invitationAuthenticatorStub{session: WebSession{User: User{ID: uuid.New()}}},
		&invitationAuthorizerStub{}, repository, vault, time.Now,
	)
	if err != nil {
		t.Fatalf("NewInvitationService() error = %v", err)
	}
	service.random = func([]byte) (int, error) {
		t.Fatal("token generation must not run for an occupied email")
		return 0, nil
	}
	if _, err := service.Issue(context.Background(), "cookie", "csrf", "member@example.com"); !errors.Is(err, ErrInvitationEmailRegistered) {
		t.Fatalf("Issue() error = %v", err)
	}
	if repository.command.ID != uuid.Nil || vault.sends != 0 {
		t.Fatal("invitation was issued or sent for an occupied email")
	}
}

func TestInvitationEmailOnlyFollowsCommitAndFailurePreservesManualLink(t *testing.T) {
	t.Parallel()
	repository := &invitationRepositoryStub{issueErr: ErrInvitationQuota}
	vault := &invitationEmailVaultStub{sendErr: errors.New("relay unavailable")}
	service, err := NewInvitationService(
		invitationAuthenticatorStub{session: WebSession{User: User{ID: uuid.New()}}},
		&invitationAuthorizerStub{}, repository, vault, time.Now,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Issue(t.Context(), "cookie", "csrf", "new@example.test"); !errors.Is(err, ErrInvitationQuota) || vault.sends != 0 {
		t.Fatalf("uncommitted issue: err=%v sends=%d", err, vault.sends)
	}
	repository.issueErr = nil
	result, err := service.Issue(t.Context(), "cookie", "csrf", "new@example.test")
	if err != nil || result.EmailSent || result.Token == "" || result.Token != vault.token ||
		result.Invitation.ID != repository.command.ID || vault.sends != 1 {
		t.Fatalf("delivery failure lost the issued token or retried: err=%v sends=%d", err, vault.sends)
	}
}
