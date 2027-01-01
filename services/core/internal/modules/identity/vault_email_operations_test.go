package identity

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/peergo/peergo/services/core/internal/contracts/vaultoperations"
)

func TestVaultSealedInvitationEmailUsesOpaqueDeliveryAndMapsCooldown(t *testing.T) {
	t.Parallel()
	const serviceToken = "test-vault-email-operations-service-token"
	const recipient = "new@example.test"
	const path = "/internal/v1/operations/email/invitation"
	issuer, invitation := uuid.New(), uuid.New()
	token := strings.Repeat("A", 43)
	delivery := []byte{0, 255, 1, 2, 3, 4, 5}
	expires := time.Now().UTC().Add(time.Hour)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+serviceToken || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected invitation request")
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		switch r.URL.RequestURI() {
		case path + "/seal":
			var req struct {
				IssuerID     uuid.UUID `json:"issuer_id"`
				InvitationID uuid.UUID `json:"invitation_id"`
				Recipient    string    `json:"recipient"`
				Token        string    `json:"token"`
			}
			if err := decoder.Decode(&req); err != nil || req.IssuerID != issuer || req.InvitationID != invitation ||
				req.Recipient != recipient || req.Token != token {
				t.Error("invalid sealing request")
			}
			_ = json.NewEncoder(w).Encode(map[string][]byte{"delivery": delivery})
		case path + "/send-sealed":
			var req struct {
				IssuerID     uuid.UUID `json:"issuer_id"`
				InvitationID uuid.UUID `json:"invitation_id"`
				Delivery     []byte    `json:"delivery"`
				ExpiresAt    time.Time `json:"expires_at"`
			}
			if err := decoder.Decode(&req); err != nil || req.IssuerID != issuer || req.InvitationID != invitation ||
				!req.ExpiresAt.Equal(expires) {
				t.Error("invalid sealed invitation delivery request")
			}
			switch {
			case bytes.Equal(req.Delivery, delivery):
				w.WriteHeader(http.StatusNoContent)
			case string(req.Delivery) == "limited":
				w.WriteHeader(http.StatusTooManyRequests)
			default:
				http.Error(w, recipient+token, http.StatusServiceUnavailable)
			}
		default:
			t.Error("unexpected invitation endpoint")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client, err := NewVaultClient(server.URL, serviceToken, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := client.SealInvitationEmail(t.Context(), issuer, invitation, recipient, token)
	if err != nil || !bytes.Equal(sealed, delivery) {
		t.Fatal("sealing did not return the opaque envelope")
	}
	send := func(data []byte) error {
		return client.SendSealedInvitationEmail(t.Context(), issuer, invitation, data, expires)
	}
	if err := send(sealed); err != nil {
		t.Fatal(err)
	}
	if err := send([]byte("limited")); !errors.Is(err, ErrInvitationResendCooldown) {
		t.Fatalf("expected cooldown, got %v", err)
	}
	if err := send([]byte("failed")); err == nil || strings.Contains(err.Error(), recipient) || strings.Contains(err.Error(), token) {
		t.Fatal("expected a redacted delivery failure")
	}
}

func TestVaultSealInvitationEmailRejectsInvalidResponses(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`{"delivery":""}`, `{"delivery":"AA=="}{}`, `{"delivery":"AA==","recipient":"new@example.test"}`,
		`{"delivery":"` + strings.Repeat("A", 5500) + `"}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(server.Close)
		client, err := NewVaultClient(server.URL, "test-vault-email-operations-service-token", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		result, err := client.SealInvitationEmail(t.Context(), uuid.New(), uuid.New(), "new@example.test", strings.Repeat("A", 43))
		if err == nil || len(result) != 0 || strings.Contains(err.Error(), "@") {
			t.Fatal("accepted an invalid sealing response")
		}
	}
}

func TestVaultInvitationEmailUsesAuthenticatedPostAndRedactsErrors(t *testing.T) {
	t.Parallel()
	expires := time.Now().UTC().Add(time.Hour)
	token := strings.Repeat("A", 43)
	serviceToken := "test-vault-email-operations-service-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/internal/v1/operations/email/invitation" ||
			r.Header.Get("Authorization") != "Bearer "+serviceToken || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected invitation request")
		}
		var input struct {
			Recipient string    `json:"recipient"`
			Token     string    `json:"token"`
			ExpiresAt time.Time `json:"expires_at"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Token != token || !input.ExpiresAt.Equal(expires) {
			t.Error("incorrect invitation token or expiry")
		}
		if input.Recipient == "new@example.test" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, input.Recipient+token, http.StatusServiceUnavailable)
	}))
	defer server.Close()
	client, err := NewVaultClient(server.URL, serviceToken, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SendInvitationEmail(t.Context(), "new@example.test", token, expires); err != nil {
		t.Fatal(err)
	}
	err = client.SendInvitationEmail(t.Context(), "failed@example.test", token, expires)
	if err == nil || strings.Contains(err.Error(), "@") || strings.Contains(err.Error(), token) {
		t.Fatal("expected a redacted failure")
	}
}

func TestVaultEmailOperationsAcceptsCurrentAndEarlierTemplateSets(t *testing.T) {
	for _, templates := range [][]string{
		{"peergo-email-verification-v1", "peergo-password-recovery-v1"},
		{"peergo-email-verification-v1", "peergo-password-recovery-v1", "peergo-account-inactivity-v1"},
		{"peergo-email-verification-v1", "peergo-password-recovery-v1", "peergo-account-inactivity-v1", "peergo-invitation-v1"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(vaultoperations.EmailStatus{
				GeneratedAt: time.Now().UTC(), DeliveryMode: "https_relay",
				VerificationPublicOrigin: "https://example.test", PasswordRecoveryPublicOrigin: "https://example.test",
				VerificationTTLSeconds: 1800, PasswordRecoveryTTLSeconds: 1800, CooldownSeconds: 60,
				Templates: templates,
			})
		}))
		t.Cleanup(server.Close)
		client, err := NewVaultClient(server.URL, "test-vault-email-operations-service-token", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		status, err := client.EmailOperations(t.Context())
		if err != nil || !slices.Equal(status.Templates, templates) {
			t.Fatalf("email operations templates = %v, want %v, error = %v", status.Templates, templates, err)
		}
	}
}
