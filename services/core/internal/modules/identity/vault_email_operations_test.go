package identity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/peergo/peergo/services/core/internal/contracts/vaultoperations"
)

func TestVaultEmailOperationsAcceptsInactivityTemplate(t *testing.T) {
	for _, templates := range [][]string{
		{"peergo-email-verification-v1", "peergo-password-recovery-v1"},
		{"peergo-email-verification-v1", "peergo-password-recovery-v1", "peergo-account-inactivity-v1"},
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
