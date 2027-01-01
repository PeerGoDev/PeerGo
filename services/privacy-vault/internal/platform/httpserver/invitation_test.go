package httpserver

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type invitationEmailRecorder struct {
	emailOperationsService
	recipient, token string
	expiresAt        time.Time
	calls            int
	err              error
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
