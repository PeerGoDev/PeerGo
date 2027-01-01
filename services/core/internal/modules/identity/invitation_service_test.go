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
	snapshot invitationIssuerSnapshot
	items    []MemberInvitation
	total    int
	command  IssueInvitationCommand
	issueErr error
}

type invitationEmailVaultStub struct {
	registered bool
	recipient  string
	token      string
	expiresAt  time.Time
	sends      int
	sendErr    error
}

func (stub *invitationEmailVaultStub) EmailRegistered(context.Context, string) (bool, error) {
	return stub.registered, nil
}

func (stub *invitationEmailVaultStub) SendInvitationEmail(_ context.Context, recipient, token string, expiresAt time.Time) error {
	stub.sends++
	stub.recipient, stub.token, stub.expiresAt = recipient, token, expiresAt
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

func TestInvitationIssueReturnsOneTimeTokenAndPersistsOnlyDigest(t *testing.T) {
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
