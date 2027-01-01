package identity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peergo/peergo/services/core/internal/contracts/vaultoperations"
)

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
