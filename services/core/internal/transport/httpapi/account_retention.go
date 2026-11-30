package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/accountretention"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
	"github.com/peergo/peergo/services/core/internal/modules/identity"
)

type AccountRetentionService interface {
	MyStatus(context.Context, string) (accountretention.Status, error)
	BuyProtection(context.Context, string, string, uuid.UUID, int64) (time.Time, error)
	StaffPolicy(context.Context, authz.StaffActor) (accountretention.Policy, error)
	UpdatePolicy(context.Context, authz.StaffActor, int64, accountretention.PolicyInput) (accountretention.Policy, error)
}

var errAccountRetentionUnavailable = errors.New("account retention service is unavailable")

func (h *Handler) WithAccountRetention(service AccountRetentionService) *Handler {
	h.accountRetention = service
	return h
}

func (h *Handler) GetMyAccountRetention(ctx context.Context, _ generated.GetMyAccountRetentionRequestObject) (generated.GetMyAccountRetentionResponseObject, error) {
	if h.accountRetention == nil {
		return nil, errAccountRetentionUnavailable
	}
	view, err := h.accountRetention.MyStatus(ctx, sessionTokenFromContext(ctx))
	if err != nil {
		problem, unexpected := accountRetentionProblem(ctx, err)
		return generated.GetMyAccountRetentiondefaultApplicationProblemPlusJSONResponse{Body: problem, StatusCode: problem.Status}, unexpected
	}
	return generated.GetMyAccountRetention200JSONResponse{
		Policy: accountRetentionPolicyDTO(view.Policy), MagicBalance: strconv.FormatInt(view.Balance, 10),
		LastActiveAt: view.LastActiveAt, ReminderAt: view.ReminderAt,
		NextPenaltyAt: view.NextPenaltyAt, ProtectedUntil: view.ProtectedUntil,
	}, nil
}

func (h *Handler) BuyMyAccountProtection(ctx context.Context, request generated.BuyMyAccountProtectionRequestObject) (generated.BuyMyAccountProtectionResponseObject, error) {
	if h.accountRetention == nil {
		return nil, errAccountRetentionUnavailable
	}
	var until time.Time
	err := accountretention.ErrInput
	if request.Body != nil {
		until, err = h.accountRetention.BuyProtection(ctx, sessionTokenFromContext(ctx),
			request.Params.XCSRFToken, request.Params.IdempotencyKey, request.Body.ExpectedVersion)
	}
	if err != nil {
		problem, unexpected := accountRetentionProblem(ctx, err)
		return generated.BuyMyAccountProtectiondefaultApplicationProblemPlusJSONResponse{Body: problem, StatusCode: problem.Status}, unexpected
	}
	return generated.BuyMyAccountProtection201JSONResponse{ProtectedUntil: until}, nil
}

func (h *Handler) GetStaffAccountRetention(ctx context.Context, _ generated.GetStaffAccountRetentionRequestObject) (generated.GetStaffAccountRetentionResponseObject, error) {
	if h.accountRetention == nil {
		return nil, errAccountRetentionUnavailable
	}
	session, problem, err := h.authenticateStaffRead(ctx)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		return generated.GetStaffAccountRetentiondefaultApplicationProblemPlusJSONResponse{Body: *problem, StatusCode: problem.Status}, nil
	}
	policy, err := h.accountRetention.StaffPolicy(ctx, staffActor(session))
	if err != nil {
		problem, unexpected := accountRetentionProblem(ctx, err)
		return generated.GetStaffAccountRetentiondefaultApplicationProblemPlusJSONResponse{Body: problem, StatusCode: problem.Status}, unexpected
	}
	return generated.GetStaffAccountRetention200JSONResponse(accountRetentionPolicyDTO(policy)), nil
}

func (h *Handler) UpdateStaffAccountRetention(ctx context.Context, request generated.UpdateStaffAccountRetentionRequestObject) (generated.UpdateStaffAccountRetentionResponseObject, error) {
	if h.accountRetention == nil {
		return nil, errAccountRetentionUnavailable
	}
	session, problem, err := h.authenticateStaffWrite(ctx, request.Params.XCSRFToken)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		return generated.UpdateStaffAccountRetentiondefaultApplicationProblemPlusJSONResponse{Body: *problem, StatusCode: problem.Status}, nil
	}
	var policy accountretention.Policy
	err = accountretention.ErrInput
	if body := request.Body; body != nil {
		policy, err = h.accountRetention.UpdatePolicy(ctx, staffActor(session), body.ExpectedVersion, accountretention.PolicyInput{
			Enabled: body.Enabled, ReminderDays: body.ReminderDays, PenaltyDays: body.PenaltyDays, DailyMagic: body.DailyMagic,
			DisableAtZero: body.DisableAtZero, ProtectionPrice: body.ProtectionPrice, ProtectionDays: body.ProtectionDays,
		})
	}
	if err != nil {
		problem, unexpected := accountRetentionProblem(ctx, err)
		return generated.UpdateStaffAccountRetentiondefaultApplicationProblemPlusJSONResponse{Body: problem, StatusCode: problem.Status}, unexpected
	}
	return generated.UpdateStaffAccountRetention200JSONResponse(accountRetentionPolicyDTO(policy)), nil
}

func accountRetentionPolicyDTO(policy accountretention.Policy) generated.AccountRetentionPolicy {
	return generated.AccountRetentionPolicy{
		Version: policy.Version, Enabled: policy.Enabled, EnabledSince: policy.EnabledSince,
		ReminderDays: policy.ReminderDays, PenaltyDays: policy.PenaltyDays, DailyMagic: policy.DailyMagic,
		DisableAtZero: policy.DisableAtZero, ProtectionPrice: policy.ProtectionPrice, ProtectionDays: policy.ProtectionDays,
	}
}

func accountRetentionProblem(ctx context.Context, err error) (generated.Problem, error) {
	switch {
	case errors.Is(err, identity.ErrSessionNotFound):
		return newProblemFromContext(ctx, http.StatusUnauthorized, "session_required", "需要登录", "登录后可查看账号保留规则。"), nil
	case errors.Is(err, authz.ErrForbidden), errors.Is(err, identity.ErrInvalidCSRF):
		return newProblemFromContext(ctx, http.StatusForbidden, "account_retention_denied", "当前会话无法执行此操作", "请刷新页面并核对当前权限。"), nil
	case errors.Is(err, accountretention.ErrInput):
		return newProblemFromContext(ctx, http.StatusBadRequest, "invalid_account_retention_input", "保号参数无效", "请填写有效的整数，扣费天数需晚于提醒天数。"), nil
	case errors.Is(err, accountretention.ErrConflict):
		return newProblemFromContext(ctx, http.StatusConflict, "account_retention_policy_changed", "保号规则已更新", "请刷新后核对最新规则。"), nil
	case errors.Is(err, accountretention.ErrPaused):
		return newProblemFromContext(ctx, http.StatusConflict, "account_retention_paused", "保号规则已暂停", "暂停期间无法购买保护。"), nil
	case errors.Is(err, accountretention.ErrProtected):
		return newProblemFromContext(ctx, http.StatusConflict, "account_protection_active", "已有生效的账号保护", "保护到期后可再次购买。"), nil
	case errors.Is(err, economy.ErrInsufficientBalance):
		return newProblemFromContext(ctx, http.StatusConflict, "insufficient_magic_balance", "魔力余额不足", "请核对当前余额与保护价格。"), nil
	default:
		return generated.Problem{}, err
	}
}
