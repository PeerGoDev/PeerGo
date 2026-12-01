package httpapi

import (
	"context"
	"errors"
	"net/http"

	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
	"github.com/peergo/peergo/services/core/internal/modules/notifications"
)

func (h *Handler) ListStaffSupportFeedback(ctx context.Context, request generated.ListStaffSupportFeedbackRequestObject) (generated.ListStaffSupportFeedbackResponseObject, error) {
	session, problem, err := h.authenticateStaffRead(ctx)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		if problem.Status == http.StatusUnauthorized {
			return generated.ListStaffSupportFeedback401ApplicationProblemPlusJSONResponse(*problem), nil
		}
		return generated.ListStaffSupportFeedback403ApplicationProblemPlusJSONResponse(*problem), nil
	}
	limit, offset := notifications.DefaultLimit, 0
	if request.Params.Limit != nil {
		limit = *request.Params.Limit
	}
	if request.Params.Offset != nil {
		offset = *request.Params.Offset
	}
	page, err := h.notifications.ListSupportFeedback(ctx, staffActor(session), limit, offset)
	switch {
	case errors.Is(err, notifications.ErrInput):
		problem := newProblemFromContext(ctx, http.StatusBadRequest, "invalid_support_feedback_query", "反馈查询无效", "请检查页码后重试。")
		return generated.ListStaffSupportFeedback400ApplicationProblemPlusJSONResponse{
			ProblemResponseApplicationProblemPlusJSONResponse: generated.ProblemResponseApplicationProblemPlusJSONResponse(problem),
		}, nil
	case errors.Is(err, authz.ErrForbidden):
		problem := newProblemFromContext(ctx, http.StatusForbidden, "support_feedback_read_denied", "无法查看会员反馈", "当前后台身份没有会员反馈读取权限。")
		return generated.ListStaffSupportFeedback403ApplicationProblemPlusJSONResponse(problem), nil
	case err != nil:
		return nil, err
	}
	items := make([]generated.SupportFeedback, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, generated.SupportFeedback{
			Id: item.ID, SenderNumericId: item.SenderNumericID, SenderUsername: item.SenderUsername,
			Title: item.Title, Content: item.Content, Status: generated.SupportFeedbackStatus(item.Status), CreatedAt: item.CreatedAt,
		})
	}
	return generated.ListStaffSupportFeedback200JSONResponse{
		Items: items, Total: page.Total, Limit: page.Limit, Offset: page.Offset,
	}, nil
}
