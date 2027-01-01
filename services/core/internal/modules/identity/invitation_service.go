package identity

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

const invitationEmailBindingDomain = "peergo:registration-invitation-email:v1\x00"

type InvitationRepository interface {
	Overview(context.Context, uuid.UUID, time.Time, int, int) (invitationIssuerSnapshot, []MemberInvitation, int, InvitationNetwork, error)
	Issue(context.Context, IssueInvitationCommand) (MemberInvitation, error)
	Resend(context.Context, ResendInvitationCommand) (MemberInvitation, []byte, error)
	Revoke(context.Context, RevokeInvitationCommand) (MemberInvitation, error)
}

type InvitationSessionAuthenticator interface {
	CurrentSession(context.Context, string) (WebSession, error)
	AuthenticateWrite(context.Context, string, string) (WebSession, error)
}

// Only Vault can open a delivery envelope. Resends never read back a
// recipient or bearer credential from storage.
type InvitationEmailVault interface {
	EmailRegistered(context.Context, string) (bool, error)
	SealInvitationEmail(context.Context, uuid.UUID, uuid.UUID, string, string) ([]byte, error)
	SendSealedInvitationEmail(context.Context, uuid.UUID, uuid.UUID, []byte, time.Time) error
}

// InvitationService keeps bearer-token generation above persistence and below
// transport. This prevents SQL rows, list DTOs and logs from ever receiving the
// recoverable invitation credential.
type InvitationService struct {
	authenticator       InvitationSessionAuthenticator
	authorizer          authz.Authorizer
	repository          InvitationRepository
	emailVault          InvitationEmailVault
	seedingTotalsReader SeedingTotalsReader
	now                 func() time.Time
	random              func([]byte) (int, error)
}

func NewInvitationService(
	authenticator InvitationSessionAuthenticator,
	authorizer authz.Authorizer,
	repository InvitationRepository,
	emailVault InvitationEmailVault,
	now func() time.Time,
) (*InvitationService, error) {
	if authenticator == nil || authorizer == nil || repository == nil || emailVault == nil {
		return nil, errors.New("invitation service dependencies are required")
	}
	if now == nil {
		now = time.Now
	}
	return &InvitationService{
		authenticator: authenticator,
		authorizer:    authorizer,
		repository:    repository,
		emailVault:    emailVault,
		now:           now,
		random:        rand.Read,
	}, nil
}

func (service *InvitationService) SetSeedingTotalsReader(reader SeedingTotalsReader) {
	service.seedingTotalsReader = reader
}

func (service *InvitationService) Overview(ctx context.Context, cookieToken string, limit, offset int) (InvitationOverview, error) {
	if limit < 1 || limit > MaxInvitationHistoryLimit || offset < 0 || offset > MaxInvitationHistoryOffset {
		return InvitationOverview{}, ErrInvitationInput
	}
	session, err := service.authenticator.CurrentSession(ctx, cookieToken)
	if err != nil {
		return InvitationOverview{}, err
	}
	now := service.now().UTC()
	if _, err := authz.AuthorizeWebSelfAction(ctx, service.authorizer, session.User.ID, authz.ActionInvitationReadSelf, now); err != nil {
		return InvitationOverview{}, err
	}
	snapshot, items, total, network, err := service.repository.Overview(ctx, session.User.ID, now, limit, offset)
	if err != nil {
		return InvitationOverview{}, err
	}
	eligibility, err := invitationEligibility(snapshot, now)
	if err != nil {
		return InvitationOverview{}, err
	}
	if service.seedingTotalsReader != nil && len(network.DirectMembers) > 0 {
		userIDs := make([]string, 0, len(network.DirectMembers))
		for _, member := range network.DirectMembers {
			userIDs = append(userIDs, member.UserID.String())
		}
		if totals, err := service.seedingTotalsReader.SeedingTotals(ctx, userIDs); err == nil {
			for i := range network.DirectMembers {
				if total, ok := totals[userIDs[i]]; ok {
					network.DirectMembers[i].OnlineSeedingCount = &total.Count
					network.DirectMembers[i].SeedingBytes = &total.Bytes
				}
			}
		}
	}
	return InvitationOverview{
		Eligibility: eligibility,
		Items:       items,
		Network:     network,
		Total:       total,
		Limit:       limit,
		Offset:      offset,
		ObservedAt:  now,
	}, nil
}

func (service *InvitationService) Issue(ctx context.Context, cookieToken, csrfToken, inviteeEmail string) (InvitationIssueResult, error) {
	session, err := service.authenticator.AuthenticateWrite(ctx, cookieToken, csrfToken)
	if err != nil {
		return InvitationIssueResult{}, err
	}
	now := service.now().UTC()
	decision, err := authz.AuthorizeWebSelfAction(ctx, service.authorizer, session.User.ID, authz.ActionInvitationIssueSelf, now)
	if err != nil {
		return InvitationIssueResult{}, err
	}
	command, token, err := service.prepareInvitation(ctx, session.User.ID, uuid.New(), inviteeEmail)
	if err != nil {
		return InvitationIssueResult{}, err
	}
	command.OccurredAt, command.Authorization = now, decision
	invitation, err := service.repository.Issue(ctx, command)
	if err != nil {
		return InvitationIssueResult{}, err
	}
	return service.deliverInvitation(ctx, session.User.ID, invitation, command.Delivery, token)
}

// Preparation does not send mail or change the balance.
func (service *InvitationService) prepareInvitation(ctx context.Context, userID, invitationID uuid.UUID, email string) (IssueInvitationCommand, string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	normalizedEmail, err := normalizeEmailAddress(email)
	if err != nil || normalizedEmail != email {
		return IssueInvitationCommand{}, "", ErrInvitationInput
	}
	registered, err := service.emailVault.EmailRegistered(ctx, normalizedEmail)
	if err != nil {
		return IssueInvitationCommand{}, "", ErrInvitationEmailDirectoryUnavailable
	}
	if registered {
		return IssueInvitationCommand{}, "", ErrInvitationEmailRegistered
	}
	raw := make([]byte, 32)
	if n, err := service.random(raw); err != nil || n != len(raw) {
		return IssueInvitationCommand{}, "", errors.New("generate invitation token")
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	delivery, err := service.sealDelivery(ctx, userID, invitationID, normalizedEmail, token)
	if err != nil {
		return IssueInvitationCommand{}, "", err
	}
	digest := sha256.Sum256([]byte(token))
	return IssueInvitationCommand{
		ID: invitationID, UserID: userID, TokenSHA256: digest[:],
		EmailBindingHMAC: invitationEmailBindingHMAC(token, normalizedEmail), Delivery: delivery,
	}, token, nil
}

func (service *InvitationService) sealDelivery(ctx context.Context, userID, invitationID uuid.UUID, email, token string) ([]byte, error) {
	delivery, err := service.emailVault.SealInvitationEmail(ctx, userID, invitationID, email, token)
	if err != nil || len(delivery) == 0 || len(delivery) > maxInvitationDeliveryBytes {
		return nil, ErrInvitationEmailDirectoryUnavailable
	}
	return delivery, nil
}

func (service *InvitationService) Resend(ctx context.Context, cookieToken, csrfToken string, invitationID uuid.UUID, email, originalToken string) (InvitationIssueResult, error) {
	if invitationID == uuid.Nil || (email != "") != (originalToken != "") {
		return InvitationIssueResult{}, ErrInvitationInput
	}
	session, err := service.authenticator.AuthenticateWrite(ctx, cookieToken, csrfToken)
	if err != nil {
		return InvitationIssueResult{}, err
	}
	now := service.now().UTC()
	decision, err := authz.AuthorizeWebSelfAction(ctx, service.authorizer, session.User.ID, authz.ActionInvitationIssueSelf, now)
	if err != nil {
		return InvitationIssueResult{}, err
	}
	command := ResendInvitationCommand{InvitationID: invitationID, UserID: session.User.ID, OccurredAt: now, Authorization: decision}
	if originalToken != "" {
		// An old invitation has no recoverable delivery address. Never issue a
		// replacement. The repository verifies both original values while holding
		// the row lock before storing the envelope or reserving the attempt.
		email = strings.ToLower(strings.TrimSpace(email))
		normalized, err := normalizeEmailAddress(email)
		if err != nil || email != normalized || len(originalToken) != base64.RawURLEncoding.EncodedLen(32) {
			return InvitationIssueResult{}, ErrInvitationInput
		}
		if raw, err := base64.RawURLEncoding.Strict().DecodeString(originalToken); err != nil || len(raw) != 32 {
			return InvitationIssueResult{}, ErrInvitationInput
		}
		digest := sha256.Sum256([]byte(originalToken))
		command.TokenSHA256 = digest[:]
		command.EmailBindingHMAC = invitationEmailBindingHMAC(originalToken, normalized)
		command.Delivery, err = service.sealDelivery(ctx, session.User.ID, invitationID, normalized, originalToken)
		if err != nil {
			return InvitationIssueResult{}, err
		}
	}
	invitation, delivery, err := service.repository.Resend(ctx, command)
	if err != nil {
		return InvitationIssueResult{}, err
	}
	return service.deliverInvitation(ctx, session.User.ID, invitation, delivery, "")
}

func (service *InvitationService) deliverInvitation(ctx context.Context, userID uuid.UUID, invitation MemberInvitation, delivery []byte, token string) (InvitationIssueResult, error) {
	// Only deliver after commit. If the relay fails we must still return any
	// newly created link once, even when the recipient is on cooldown.
	err := service.emailVault.SendSealedInvitationEmail(ctx, userID, invitation.ID, delivery, invitation.ExpiresAt)
	if token == "" && errors.Is(err, ErrInvitationResendCooldown) {
		return InvitationIssueResult{}, ErrInvitationResendCooldown
	}
	return InvitationIssueResult{Invitation: invitation, Token: token, EmailSent: err == nil}, nil
}

func invitationEmailBindingHMAC(token, normalizedEmail string) []byte {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte(invitationEmailBindingDomain))
	_, _ = mac.Write([]byte(normalizedEmail))
	return mac.Sum(nil)
}

func (service *InvitationService) Revoke(ctx context.Context, cookieToken, csrfToken string, invitationID uuid.UUID) (MemberInvitation, error) {
	if invitationID == uuid.Nil {
		return MemberInvitation{}, ErrInvitationInput
	}
	session, err := service.authenticator.AuthenticateWrite(ctx, cookieToken, csrfToken)
	if err != nil {
		return MemberInvitation{}, err
	}
	now := service.now().UTC()
	decision, err := authz.AuthorizeWebSelfAction(ctx, service.authorizer, session.User.ID, authz.ActionInvitationRevokeSelf, now)
	if err != nil {
		return MemberInvitation{}, err
	}
	return service.repository.Revoke(ctx, RevokeInvitationCommand{
		InvitationID: invitationID, UserID: session.User.ID,
		OccurredAt: now, Authorization: decision,
	})
}

func invitationEligibility(snapshot invitationIssuerSnapshot, now time.Time) (InvitationEligibility, error) {
	if snapshot.InviteValidDays < 1 || snapshot.InviteValidDays > 90 ||
		snapshot.MaxInvitesPerMember < 0 || snapshot.MaxInvitesPerMember > 100 ||
		snapshot.MinimumInviteAccountAgeDays < 0 || snapshot.MinimumInviteAccountAgeDays > 3650 ||
		snapshot.MinimumInviteLevel < 1 || snapshot.MinimumInviteLevel > 99 ||
		snapshot.CurrentLevel < 1 || snapshot.UsedInvites < 0 || snapshot.RemainingInvites < 0 ||
		snapshot.RemainingInvites > 1_000_000 || snapshot.TemporaryInvites < 0 ||
		snapshot.CreatedAt.IsZero() || snapshot.CreatedAt.After(now) {
		return InvitationEligibility{}, ErrInvitationInvariant
	}
	accountAgeDays := int(now.Sub(snapshot.CreatedAt.UTC()) / (24 * time.Hour))
	remaining := snapshot.RemainingInvites
	blocker := InvitationBlockerNone
	switch {
	case !snapshot.MemberInvitesEnabled:
		blocker = InvitationBlockerDisabled
	case snapshot.Status != "active" || snapshot.AccountRestricted:
		blocker = InvitationBlockerAccountUnavailable
	case !snapshot.EmailVerified:
		blocker = InvitationBlockerEmailUnverified
	case accountAgeDays < snapshot.MinimumInviteAccountAgeDays:
		blocker = InvitationBlockerAccountAge
	case snapshot.CurrentLevel < snapshot.MinimumInviteLevel:
		blocker = InvitationBlockerLevel
	case remaining+snapshot.TemporaryInvites == 0 || (snapshot.MaxInvitesPerMember > 0 && snapshot.UsedInvites >= snapshot.MaxInvitesPerMember):
		blocker = InvitationBlockerQuotaExhausted
	}
	return InvitationEligibility{
		Enabled: snapshot.MemberInvitesEnabled, Eligible: blocker == InvitationBlockerNone,
		Blocker: blocker, InviteValidDays: snapshot.InviteValidDays,
		MaxInvitesPerMember: snapshot.MaxInvitesPerMember, UsedInvites: snapshot.UsedInvites,
		RemainingInvites: remaining, TemporaryInvites: snapshot.TemporaryInvites,
		TemporaryInviteNextExpiry: snapshot.TemporaryInviteNextExpiry,
		MinimumAccountAgeDays:     snapshot.MinimumInviteAccountAgeDays,
		CurrentAccountAgeDays:     accountAgeDays, MinimumLevel: snapshot.MinimumInviteLevel,
		CurrentLevel: snapshot.CurrentLevel, EmailVerified: snapshot.EmailVerified,
	}, nil
}
