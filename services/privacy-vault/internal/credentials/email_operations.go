package credentials

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/google/uuid"
)

var (
	ErrEmailTestInput          = errors.New("email delivery test input is invalid")
	ErrEmailTestDelivery       = errors.New("email delivery test failed")
	ErrInvitationEmailInput    = errors.New("invitation email input is invalid")
	ErrInvitationEmailCooldown = errors.New("invitation email is cooling down")
)

type EmailOperationsRuntime struct {
	DeliveryMode               string
	EmailVerificationPublicURL string
	PasswordRecoveryPublicURL  string
}

type EmailOperationsStats struct {
	VerificationPending  int64 `json:"verification_pending"`
	VerificationSent     int64 `json:"verification_sent"`
	VerificationFailed   int64 `json:"verification_failed"`
	VerificationVerified int64 `json:"verification_verified"`
	RecoveryPending      int64 `json:"recovery_pending"`
	RecoverySent         int64 `json:"recovery_sent"`
	RecoveryFailed       int64 `json:"recovery_failed"`
	RecoveryCompleted    int64 `json:"recovery_completed"`
}

type EmailOperationsStatus struct {
	GeneratedAt                  time.Time
	DeliveryMode                 string
	VerificationPublicOrigin     string
	PasswordRecoveryPublicOrigin string
	VerificationTTLSeconds       int64
	PasswordRecoveryTTLSeconds   int64
	CooldownSeconds              int64
	Templates                    []string
	Stats                        EmailOperationsStats
}

type EmailOperationsRepository interface {
	EmailOperations(context.Context, time.Time) (EmailOperationsStats, error)
	ListEmails(context.Context, []uuid.UUID) ([]EmailRecord, error)
}

type EmailOperationsService struct {
	repository         EmailOperationsRepository
	sender             TransactionalEmailSender
	runtime            EmailOperationsRuntime
	now                func() time.Time
	invitationCooldown sync.Map
}

func NewEmailOperationsService(repository EmailOperationsRepository, sender TransactionalEmailSender, runtime EmailOperationsRuntime, now func() time.Time) (*EmailOperationsService, error) {
	verificationURL, verificationErr := url.Parse(runtime.EmailVerificationPublicURL)
	recoveryURL, recoveryErr := url.Parse(runtime.PasswordRecoveryPublicURL)
	if repository == nil || sender == nil || (runtime.DeliveryMode != "development_outbox" && runtime.DeliveryMode != "https_relay") ||
		verificationErr != nil || recoveryErr != nil || verificationURL.Scheme == "" || verificationURL.Host == "" || recoveryURL.Scheme == "" || recoveryURL.Host == "" {
		return nil, errors.New("email operations dependencies are required")
	}
	if now == nil {
		now = time.Now
	}
	return &EmailOperationsService{repository: repository, sender: sender, runtime: runtime, now: now}, nil
}

// Status exposes only deployment-safe metadata and aggregate delivery state.
// Raw recipients, bearer links, local paths, relay URLs and tokens stay inside
// Privacy Vault and never cross into the Core administration API.
func (service *EmailOperationsService) Status(ctx context.Context) (EmailOperationsStatus, error) {
	now := service.now().UTC().Round(0)
	stats, err := service.repository.EmailOperations(ctx, now)
	if err != nil {
		return EmailOperationsStatus{}, err
	}
	verificationURL, _ := url.Parse(service.runtime.EmailVerificationPublicURL)
	recoveryURL, _ := url.Parse(service.runtime.PasswordRecoveryPublicURL)
	return EmailOperationsStatus{
		GeneratedAt:                  now,
		DeliveryMode:                 service.runtime.DeliveryMode,
		VerificationPublicOrigin:     verificationURL.Scheme + "://" + verificationURL.Host,
		PasswordRecoveryPublicOrigin: recoveryURL.Scheme + "://" + recoveryURL.Host,
		VerificationTTLSeconds:       int64(emailVerificationTTL / time.Second),
		PasswordRecoveryTTLSeconds:   int64(passwordRecoveryTTL / time.Second),
		CooldownSeconds:              int64(emailVerificationCooldown / time.Second),
		Templates: []string{
			string(EmailTemplateVerification), string(EmailTemplatePasswordRecovery),
			string(EmailTemplateInactivity), string(EmailTemplateInvitation),
		},
		Stats: stats,
	}, nil
}

// Test sends the dedicated no-link template through the exact delivery adapter
// used by verification and password recovery. The normalized recipient is
// intentionally neither stored nor returned to Core.
func (service *EmailOperationsService) Test(ctx context.Context, rawRecipient string) (time.Time, error) {
	recipient, err := normalizeEmailAddress(rawRecipient)
	if err != nil {
		return time.Time{}, ErrEmailTestInput
	}
	acceptedAt := service.now().UTC().Round(0)
	if err := service.sender.SendTransactionalEmail(ctx, TransactionalEmailMessage{
		Template:  EmailTemplateDeliveryTest,
		Recipient: recipient,
	}); err != nil {
		return time.Time{}, errors.Join(ErrEmailTestDelivery, err)
	}
	return acceptedAt, nil
}

// SendInvitationEmail accepts only the issued token. The public origin comes
// from Vault configuration, never from the caller or a forwarded Host header.
func (service *EmailOperationsService) SendInvitationEmail(ctx context.Context, rawRecipient, token string, expiresAt time.Time) error {
	recipient, err := normalizeEmailAddress(rawRecipient)
	if err != nil || !expiresAt.After(service.now()) || len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return ErrInvitationEmailInput
	}
	if decoded, err := base64.RawURLEncoding.Strict().DecodeString(token); err != nil || len(decoded) != 32 {
		return ErrInvitationEmailInput
	}
	// An invitee has no credential yet. Suppress rapid reissues to this
	// address within this Vault process, retaining only a short-lived digest.
	key := sha256.Sum256([]byte(recipient))
	if _, loaded := service.invitationCooldown.LoadOrStore(key, true); loaded {
		return ErrInvitationEmailCooldown
	}
	time.AfterFunc(emailVerificationCooldown, func() { service.invitationCooldown.Delete(key) })

	origin, _ := url.Parse(service.runtime.EmailVerificationPublicURL)
	link := url.URL{Scheme: origin.Scheme, Host: origin.Host, Path: "/register", Fragment: "invite=" + token}
	return service.sender.SendTransactionalEmail(ctx, TransactionalEmailMessage{
		Template: EmailTemplateInvitation, Recipient: recipient, ActionURL: link.String(), ExpiresAt: expiresAt.UTC(),
	})
}

func (service *EmailOperationsService) SendAccountRetentionReminder(ctx context.Context, credentialRef uuid.UUID) error {
	recipients, err := service.repository.ListEmails(ctx, []uuid.UUID{credentialRef})
	if err != nil || len(recipients) == 0 {
		return err
	}
	return service.sender.SendTransactionalEmail(ctx, TransactionalEmailMessage{
		Template: EmailTemplateInactivity, Recipient: recipients[0].Email,
	})
}
