package accountretention

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
	"github.com/peergo/peergo/services/core/internal/modules/identity"
)

var (
	ErrInput     = errors.New("invalid account retention settings or request")
	ErrConflict  = errors.New("account retention policy changed")
	ErrPaused    = errors.New("account retention is paused")
	ErrProtected = errors.New("account already has active protection")
)

const retentionDay = 24 * time.Hour

type PolicyInput struct {
	Enabled         bool
	ReminderDays    int
	PenaltyDays     int
	DailyMagic      int64
	DisableAtZero   bool
	ProtectionPrice int64
	ProtectionDays  int
}

type Policy struct {
	PolicyInput
	Version      int64
	EnabledSince *time.Time
}

type Status struct {
	Policy         Policy
	LastActiveAt   *time.Time
	ReminderAt     *time.Time
	NextPenaltyAt  *time.Time
	ProtectedUntil *time.Time
	Balance        int64
}

type sessions interface {
	CurrentSession(context.Context, string) (identity.WebSession, error)
	AuthenticateWrite(context.Context, string, string) (identity.WebSession, error)
}

type Service struct {
	repository *Repository
	sessions   sessions
	authorizer authz.Authorizer
	now        func() time.Time
}

func NewService(repository *Repository, sessions sessions, authorizer authz.Authorizer) *Service {
	return &Service{repository: repository, sessions: sessions, authorizer: authorizer, now: time.Now}
}

func (service *Service) StaffPolicy(ctx context.Context, actor authz.StaffActor) (Policy, error) {
	if _, err := authz.AuthorizeStaffAction(ctx, service.authorizer, actor, authz.ActionAccountRetentionManageRead, authz.SiteScope(), service.now().UTC(), "account-retention-policy"); err != nil {
		return Policy{}, err
	}
	return readPolicy(ctx, service.repository.pool, "")
}

func (service *Service) UpdatePolicy(ctx context.Context, actor authz.StaffActor, version int64, input PolicyInput) (Policy, error) {
	if version < 1 || input.ReminderDays < 1 || input.PenaltyDays <= input.ReminderDays || input.PenaltyDays > 3650 ||
		input.DailyMagic < 1 || input.DailyMagic > 1_000_000_000 || input.ProtectionPrice < 0 || input.ProtectionPrice > 1_000_000_000 ||
		input.ProtectionDays < 1 || input.ProtectionDays > 3650 {
		return Policy{}, ErrInput
	}
	now := service.now().UTC().Truncate(time.Microsecond)
	decision, err := authz.AuthorizeStaffAction(ctx, service.authorizer, actor, authz.ActionAccountRetentionUpdate, authz.SiteScope(), now, "account-retention-policy")
	if err != nil {
		return Policy{}, err
	}
	return service.repository.updatePolicy(ctx, actor.Subject.ID, decision.ID, version, input, now)
}

func (service *Service) MyStatus(ctx context.Context, cookie string) (Status, error) {
	session, err := service.sessions.CurrentSession(ctx, cookie)
	if err != nil {
		return Status{}, err
	}
	now := service.now().UTC()
	if _, err := authz.AuthorizeWebSelfAction(ctx, service.authorizer, session.User.ID, authz.ActionAccountRetentionReadSelf, now); err != nil {
		return Status{}, err
	}
	policy, err := readPolicy(ctx, service.repository.pool, "")
	if err != nil {
		return Status{}, err
	}
	account, err := readAccount(ctx, service.repository.pool, policy, session.User.ID)
	if err != nil {
		return Status{}, err
	}
	if !account.active {
		return Status{}, identity.ErrSessionNotFound
	}
	return account.status(policy, now), nil
}

func (service *Service) BuyProtection(ctx context.Context, cookie, csrf string, requestID uuid.UUID, version int64) (time.Time, error) {
	if version < 1 || requestID == uuid.Nil {
		return time.Time{}, ErrInput
	}
	session, err := service.sessions.AuthenticateWrite(ctx, cookie, csrf)
	if err != nil {
		return time.Time{}, err
	}
	now := service.now().UTC().Truncate(time.Microsecond)
	if _, err := authz.AuthorizeWebSelfAction(ctx, service.authorizer, session.User.ID, authz.ActionAccountRetentionProtectionPurchaseSelf, now); err != nil {
		return time.Time{}, err
	}
	return service.repository.buyProtection(ctx, session.User.ID, requestID, version, now)
}
