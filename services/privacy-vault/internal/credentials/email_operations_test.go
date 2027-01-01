package credentials

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
)

type emailOperationsRepositoryStub struct {
	at        time.Time
	addresses []EmailRecord
}

func (stub *emailOperationsRepositoryStub) ListEmails(context.Context, []uuid.UUID) ([]EmailRecord, error) {
	return stub.addresses, nil
}

type emailOperationsSenderStub struct {
	message TransactionalEmailMessage
	err     error
}

func (stub *emailOperationsSenderStub) SendTransactionalEmail(_ context.Context, message TransactionalEmailMessage) error {
	stub.message = message
	return stub.err
}

func (stub *emailOperationsRepositoryStub) EmailOperations(_ context.Context, at time.Time) (EmailOperationsStats, error) {
	stub.at = at
	return EmailOperationsStats{VerificationSent: 12, RecoveryCompleted: 3}, nil
}

func TestEmailOperationsStatusExcludesDeliverySecrets(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.August, 16, 9, 0, 0, 0, time.FixedZone("test", 8*60*60))
	repository := &emailOperationsRepositoryStub{}
	service, err := NewEmailOperationsService(repository, &emailOperationsSenderStub{}, testSecretProtector(t), EmailOperationsRuntime{
		DeliveryMode:               "development_outbox",
		EmailVerificationPublicURL: "http://localhost:5174/verify-email",
		PasswordRecoveryPublicURL:  "http://localhost:5174/reset-password",
	}, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	status, err := service.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.DeliveryMode != "development_outbox" || status.VerificationPublicOrigin != "http://localhost:5174" ||
		status.PasswordRecoveryPublicOrigin != "http://localhost:5174" || status.VerificationTTLSeconds != 1800 ||
		status.CooldownSeconds != 120 || status.Stats.VerificationSent != 12 || repository.at != now.UTC() ||
		!slices.Contains(status.Templates, "peergo-invitation-v1") {
		t.Fatalf("status = %+v, repository at = %s", status, repository.at)
	}
}

func TestInvitationEmailUsesConfiguredOriginActualExpiryAndCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sender := &emailOperationsSenderStub{}
		service, err := NewEmailOperationsService(&emailOperationsRepositoryStub{}, sender, testSecretProtector(t), EmailOperationsRuntime{
			DeliveryMode: "https_relay", EmailVerificationPublicURL: "https://peergo.example/verify-email",
			PasswordRecoveryPublicURL: "https://peergo.example/reset-password",
		}, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		token := strings.Repeat("A", 43)
		expires := time.Now().Add(13 * time.Minute)
		for _, invalid := range []struct {
			email, token string
			expires      time.Time
		}{
			{"invalid", token, expires},
			{"new@example.test", token, time.Now()},
			{"new@example.test", "https://invalid.example", expires},
			{"new@example.test", strings.Repeat("A", 41) + "\r\n", expires},
		} {
			if err := service.SendInvitationEmail(t.Context(), invalid.email, invalid.token, invalid.expires); !errors.Is(err, ErrInvitationEmailInput) || sender.message.Recipient != "" {
				t.Fatalf("invalid invitation delivery: %v", err)
			}
		}
		if err := service.SendInvitationEmail(t.Context(), " New@Example.TEST ", token, expires); err != nil {
			t.Fatal(err)
		}
		if sender.message.Template != EmailTemplateInvitation || sender.message.Recipient != "new@example.test" ||
			sender.message.ActionURL != "https://peergo.example/register#invite="+token ||
			!sender.message.ExpiresAt.Equal(expires) {
			t.Fatal("invitation delivery did not preserve the configured origin, token, recipient and expiry")
		}
		if err := validateTransactionalEmailMessage(sender.message); err != nil {
			t.Fatal(err)
		}
		sender.message = TransactionalEmailMessage{}
		if err := service.SendInvitationEmail(t.Context(), "new@example.test", token, expires); !errors.Is(err, ErrInvitationEmailCooldown) || sender.message.Recipient != "" {
			t.Fatalf("duplicate invitation delivery: %v", err)
		}
		time.Sleep(emailVerificationCooldown)
		synctest.Wait()
		sender.err = errors.New("relay offline")
		if err := service.SendInvitationEmail(t.Context(), "new@example.test", token, expires); !errors.Is(err, sender.err) {
			t.Fatalf("delivery error after cooldown: %v", err)
		}
	})
}

func TestSealedInvitationEmailOnlyDeliversForOriginalIssuerAndInvitation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sender := &emailOperationsSenderStub{}
		protector := testSecretProtector(t)
		service, err := NewEmailOperationsService(&emailOperationsRepositoryStub{}, sender, protector, EmailOperationsRuntime{
			DeliveryMode: "https_relay", EmailVerificationPublicURL: "https://peergo.example/verify-email",
			PasswordRecoveryPublicURL: "https://peergo.example/reset-password",
		}, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		issuer, invitation := uuid.New(), uuid.New()
		token := strings.Repeat("A", 43)
		expires := time.Now().Add(24 * time.Hour)
		for _, input := range []struct {
			issuer, id   uuid.UUID
			email, token string
		}{
			{uuid.Nil, invitation, "new@example.test", token},
			{issuer, uuid.Nil, "new@example.test", token},
			{issuer, invitation, "invalid", token},
			{issuer, invitation, "new@example.test", "invalid"},
		} {
			if data, err := service.SealInvitationEmail(t.Context(), input.issuer, input.id, input.email, input.token); !errors.Is(err, ErrInvitationEmailInput) || len(data) != 0 {
				t.Fatal("invalid invitation was sealed")
			}
		}
		delivery, err := service.SealInvitationEmail(t.Context(), issuer, invitation, " New@Example.TEST ", token)
		if err != nil || len(delivery) == 0 || len(delivery) > maxInvitationDeliveryBytes ||
			bytes.Contains(delivery, []byte(token)) || bytes.Contains(delivery, []byte("@")) || sender.message.Recipient != "" {
			t.Fatal("sealing must only produce an opaque delivery envelope")
		}
		var protected ProtectedSecret
		if err := json.Unmarshal(delivery, &protected); err != nil {
			t.Fatal(err)
		}
		if _, err := protector.Unprotect(totpSecretRecordKind, issuer, invitation, protected); err == nil {
			t.Fatal("invitation envelope was accepted for a different purpose")
		}
		protected.Ciphertext[0] ^= 1
		tampered, err := json.Marshal(protected)
		if err != nil {
			t.Fatal(err)
		}
		for _, input := range []struct {
			issuer, id uuid.UUID
			data       []byte
			expires    time.Time
		}{
			{uuid.New(), invitation, delivery, expires},
			{issuer, uuid.New(), delivery, expires},
			{issuer, invitation, tampered, expires},
			{issuer, invitation, delivery, time.Now()},
			{issuer, invitation, nil, expires},
			{issuer, invitation, []byte("invalid"), expires},
		} {
			if err := service.SendSealedInvitationEmail(t.Context(), input.issuer, input.id, input.data, input.expires); !errors.Is(err, ErrInvitationEmailInput) || sender.message.Recipient != "" {
				t.Fatal("invalid invitation delivery was accepted")
			}
		}
		send := func() error {
			return service.SendSealedInvitationEmail(t.Context(), issuer, invitation, delivery, expires)
		}
		if err := send(); err != nil {
			t.Fatal(err)
		}
		initial := sender.message
		if initial.Recipient != "new@example.test" || initial.ActionURL != "https://peergo.example/register#invite="+token ||
			initial.Template != EmailTemplateInvitation || !initial.ExpiresAt.Equal(expires) {
			t.Fatal("incorrect sealed invitation delivery")
		}
		sender.message = TransactionalEmailMessage{}
		if err := send(); !errors.Is(err, ErrInvitationEmailCooldown) || sender.message.Recipient != "" {
			t.Fatal("sealed invitation ignored cooldown")
		}
		time.Sleep(emailVerificationCooldown)
		synctest.Wait()
		if err := send(); err != nil || sender.message != initial {
			t.Fatal("resending must preserve the original recipient, link and expiration")
		}
	})
}

func TestEmailOperationsTestNormalizesAndDoesNotCreateBearerLink(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.August, 19, 9, 0, 0, 0, time.FixedZone("test", 8*60*60))
	sender := &emailOperationsSenderStub{}
	service, err := NewEmailOperationsService(&emailOperationsRepositoryStub{}, sender, testSecretProtector(t), EmailOperationsRuntime{
		DeliveryMode:               "https_relay",
		EmailVerificationPublicURL: "https://peergo.example/verify-email",
		PasswordRecoveryPublicURL:  "https://peergo.example/reset-password",
	}, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	acceptedAt, err := service.Test(context.Background(), "  ADMIN@Example.COM ")
	if err != nil {
		t.Fatal(err)
	}
	if acceptedAt != now.UTC() || sender.message.Template != EmailTemplateDeliveryTest ||
		sender.message.Recipient != "admin@example.com" || sender.message.ActionURL != "" || !sender.message.ExpiresAt.IsZero() {
		t.Fatalf("accepted at = %s, message = %+v", acceptedAt, sender.message)
	}
}

func TestAccountRetentionReminderUsesStoredRecipient(t *testing.T) {
	t.Parallel()
	ref := uuid.New()
	repository := &emailOperationsRepositoryStub{addresses: []EmailRecord{
		{CredentialRef: ref, Email: "member@example.test"},
	}}
	sender := &emailOperationsSenderStub{}
	service := &EmailOperationsService{repository: repository, sender: sender}
	if err := service.SendAccountRetentionReminder(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	if sender.message.Template != EmailTemplateInactivity || sender.message.Recipient != "member@example.test" ||
		sender.message.ActionURL != "" || !sender.message.ExpiresAt.IsZero() {
		t.Fatalf("unexpected reminder format: %+v", sender.message)
	}
}
