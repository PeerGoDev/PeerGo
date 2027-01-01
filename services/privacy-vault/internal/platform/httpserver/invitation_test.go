package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/peergo/peergo/services/privacy-vault/internal/credentials"
)

type invitationEmailRecorder struct {
	emailOperationsService
	recipient, token string
	expiresAt        time.Time
	calls            int
	err              error
}

type invitationRepositoryStub struct {
	credentials.EmailOperationsRepository
}

type invitationSender struct{ calls int }

func (sender *invitationSender) SendTransactionalEmail(context.Context, credentials.TransactionalEmailMessage) error {
	sender.calls++
	return nil
}

func TestSealedInvitationEndpointsAuthenticateAndReturnOnlyEnvelopeOrStatus(t *testing.T) {
	t.Parallel()
	const serviceToken = "test-invitation-email-service-token"
	const base = "/internal/v1/operations/email/invitation"
	const recipient = "new@example.test"
	token := strings.Repeat("A", 43)
	issuer, invitation := uuid.New(), uuid.New()
	protector, err := credentials.NewSecretProtector(bytes.Repeat([]byte{0x42}, 32), "test-epoch", nil)
	if err != nil {
		t.Fatal(err)
	}
	sender := &invitationSender{}
	service, err := credentials.NewEmailOperationsService(invitationRepositoryStub{}, sender, protector, credentials.EmailOperationsRuntime{
		DeliveryMode: "https_relay", EmailVerificationPublicURL: "https://peergo.example/verify-email",
		PasswordRecoveryPublicURL: "https://peergo.example/reset-password",
	}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	handler := New(nil, nil, nil, service, nil, nil, nil, nil, serviceToken, slog.New(slog.NewTextHandler(&logs, nil)))
	post := func(route string, payload map[string]any, auth string, want int) []byte {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, base+route, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+auth)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want || (want != http.StatusForbidden && res.Header().Get("Cache-Control") != "no-store") {
			t.Fatalf("expected %d, got %d", want, res.Code)
		}
		output := res.Body.String() + logs.String()
		if strings.Contains(output, recipient) || strings.Contains(output, token) {
			t.Fatal("invitation data exposed in response or logs")
		}
		return res.Body.Bytes()
	}
	seal := map[string]any{"issuer_id": issuer, "invitation_id": invitation, "recipient": recipient, "token": token}
	post("/seal", seal, "unauthorized", http.StatusForbidden)
	result := post("/seal", seal, serviceToken, http.StatusOK)
	var envelope map[string][]byte
	if err := json.Unmarshal(result, &envelope); err != nil || len(envelope) != 1 || len(envelope["delivery"]) == 0 || sender.calls != 0 {
		t.Fatal("seal must return only the envelope without sending mail")
	}
	send := map[string]any{"issuer_id": issuer, "invitation_id": invitation, "delivery": envelope["delivery"], "expires_at": time.Now().Add(time.Hour)}
	post("/send-sealed", send, "unauthorized", http.StatusForbidden)
	send["recipient"] = recipient
	post("/send-sealed", send, serviceToken, http.StatusBadRequest)
	delete(send, "recipient")
	if len(post("/send-sealed", send, serviceToken, http.StatusNoContent)) != 0 {
		t.Fatal("send returned a body")
	}
	post("/send-sealed", send, serviceToken, http.StatusTooManyRequests)
	if sender.calls != 1 {
		t.Fatalf("deliveries = %d", sender.calls)
	}
}

func (r *invitationEmailRecorder) SendInvitationEmail(_ context.Context, recipient, token string, expiresAt time.Time) error {
	r.calls++
	r.recipient, r.token, r.expiresAt = recipient, token, expiresAt
	return r.err
}

func TestInvitationEmailEndpointAuthenticatesAndDoesNotExposeSecrets(t *testing.T) {
	t.Parallel()
	const serviceToken = "test-invitation-email-service-token"
	const recipient = "new@example.test"
	token := strings.Repeat("A", 43)
	body := `{"recipient":"` + recipient + `","token":"` + token + `","expires_at":"2027-01-31T00:00:00Z"}`
	var logs bytes.Buffer
	recorder := &invitationEmailRecorder{}
	handler := New(nil, nil, nil, recorder, nil, nil, nil, nil, serviceToken, slog.New(slog.NewTextHandler(&logs, nil)))
	post := func(payload, auth string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/operations/email/invitation", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+auth)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("expected %d, got %d", want, res.Code)
		}
		output := res.Body.String() + logs.String()
		if strings.Contains(output, recipient) || strings.Contains(output, token) {
			t.Fatal("recipient or token exposed in response or logs")
		}
	}
	post(body, "wrong-service-token", http.StatusForbidden)
	post(body+"{}", serviceToken, http.StatusBadRequest)
	post(strings.Replace(body, "{", `{"action_url":"https://other.example",`, 1), serviceToken, http.StatusBadRequest)
	post(body, serviceToken, http.StatusNoContent)
	if recorder.calls != 1 || recorder.recipient != recipient || recorder.token != token || recorder.expiresAt.Format(time.RFC3339) != "2027-01-31T00:00:00Z" {
		t.Fatal("unexpected invitation delivery")
	}
	recorder.err = errors.New(recipient + token)
	post(body, serviceToken, http.StatusServiceUnavailable)
}
