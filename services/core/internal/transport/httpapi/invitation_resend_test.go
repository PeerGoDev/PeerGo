package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/identity"
)

type resendInvitationStub struct {
	InvitationService
	id    uuid.UUID
	email string
	token string
	err   error
}

func (s *resendInvitationStub) Resend(_ context.Context, _ string, csrf string, id uuid.UUID, email, token string) (identity.InvitationIssueResult, error) {
	s.id, s.email, s.token = id, email, token
	if csrf != "valid" {
		return identity.InvitationIssueResult{}, identity.ErrInvalidCSRF
	}
	after := time.Now().UTC().Add(2 * time.Minute)
	result := identity.InvitationIssueResult{EmailSent: true, Invitation: identity.MemberInvitation{
		ID: id, Source: identity.InvitationRecordMember, Status: identity.InvitationStatusAvailable,
		EmailBound: true, ResendReady: true, ResendAfter: &after,
	}}
	// Even a service implementation returning the input must never echo it.
	result.Token = token
	return result, s.err
}

func TestInvitationResendResponse(t *testing.T) {
	t.Parallel()
	const original = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	const proof = `{"email":"original@example.test","token":"` + original + `"}`
	for _, tc := range []struct {
		name, body, csrf string
		fail             error
		wantStatus       int
		wantCode         string
		historical       bool
	}{
		{"ordinary", "{}", "valid", nil, 200, "", false},
		{"verified original", proof, "valid", nil, 200, "", true},
		{"mismatch", proof, "valid", identity.ErrInvitationResendMismatch, 409, "invitation_resend_mismatch", true},
		{"csrf", "{}", "invalid", nil, 403, "csrf_invalid", false},
		{"not owned", "{}", "valid", identity.ErrInvitationUnavailable, 409, "invitation_unavailable", false},
		{"stale", "{}", "valid", identity.ErrInvitationResendChanged, 409, "invitation_resend_changed", false},
		{"cooldown", "{}", "valid", identity.ErrInvitationResendCooldown, 429, "invitation_resend_cooldown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &resendInvitationStub{err: tc.fail}
			handler := Handler{invitations: stub}
			req := generated.ResendMyInvitationRequestObject{InvitationId: uuid.New(), Params: generated.ResendMyInvitationParams{XCSRFToken: generated.WebCSRFHeader(tc.csrf)}}
			if err := json.Unmarshal([]byte(tc.body), &req.Body); err != nil {
				t.Fatal(err)
			}
			response, err := handler.ResendMyInvitation(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			if err := response.VisitResendMyInvitationResponse(w); err != nil {
				t.Fatal(err)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.wantStatus || stub.id != req.InvitationId || strings.Contains(w.Body.String(), "@") || strings.Contains(w.Body.String(), original) || body["token"] != nil {
				t.Fatalf("unexpected status or response fields for %s: status %d", tc.name, w.Code)
			}
			if tc.wantStatus != http.StatusOK {
				if string(body["code"]) != "\""+tc.wantCode+"\"" {
					t.Fatalf("error code %s", body["code"])
				}
				return
			}
			if (tc.historical && (stub.email != "original@example.test" || stub.token != original)) || (!tc.historical && (stub.email != "" || stub.token != "")) ||
				string(body["email_sent"]) != "true" || !strings.Contains(string(body["invitation"]), `"resend_ready":true`) ||
				!strings.Contains(string(body["invitation"]), `"resend_after":`) {
				t.Fatal("missing resend details")
			}
		})
	}
}
