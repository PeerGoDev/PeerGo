package httpapi

import (
	"context"
	"errors"
	"net/http"

	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/workgroups"
)

func (h *Handler) ListStaffReviewPayrollAudits(ctx context.Context, request generated.ListStaffReviewPayrollAuditsRequestObject) (generated.ListStaffReviewPayrollAuditsResponseObject, error) {
	session, problem, err := h.authenticateStaffRead(ctx)
	if err != nil {
		return nil, err
	}
	if problem == nil {
		page, err := h.workgroups.ReviewPayrollAudits(ctx, staffActor(session), request.MembershipId, workgroupMonthText(request.Params.Month),
			workgroupMonthlyPageLimit(request.Params.Limit), workgroupMonthlyPageOffset(request.Params.Offset))
		if err == nil {
			result := generated.WorkgroupReviewPayrollAuditPage{Items: make([]generated.WorkgroupReviewPayrollAudit, 0, len(page.Items))}
			for _, item := range page.Items {
				result.Items = append(result.Items, generated.WorkgroupReviewPayrollAudit{
					RoundId: item.RoundID, TorrentId: item.TorrentID, Title: item.Title, State: item.State,
					VotedAt: item.VotedAt, Vote: item.Vote, Verdict: item.Verdict, Reason: item.Reason,
					CanRecord: item.CanRecord, HasOriginal: item.HasOriginal,
				})
			}
			return generated.ListStaffReviewPayrollAudits200JSONResponse(result), nil
		}
		problem = workgroupMonthlyProblem(ctx, err)
		if problem == nil {
			return nil, err
		}
	}
	return generated.ListStaffReviewPayrollAuditsdefaultApplicationProblemPlusJSONResponse{Body: *problem, StatusCode: problem.Status}, nil
}

func (h *Handler) SaveStaffReviewPayrollAudit(ctx context.Context, request generated.SaveStaffReviewPayrollAuditRequestObject) (generated.SaveStaffReviewPayrollAuditResponseObject, error) {
	session, problem, err := h.authenticateStaffWrite(ctx, string(request.Params.XCSRFToken))
	if err != nil {
		return nil, err
	}
	if problem == nil && request.Body == nil {
		problem = valuePointer(invalidWorkgroupMonthlyInput(ctx))
	}
	if problem == nil {
		err = h.workgroups.SaveReviewPayrollAudit(ctx, staffActor(session), request.MembershipId, workgroupMonthText(request.Params.Month),
			request.Body.RoundId, string(request.Body.Verdict), request.Body.Reason)
		switch {
		case err == nil:
			return generated.SaveStaffReviewPayrollAudit204Response{}, nil
		case errors.Is(err, workgroups.ErrReviewPayrollAuditUnavailable):
			problem = valuePointer(newProblemFromContext(ctx, http.StatusConflict, "review_payroll_audit_unavailable", "此轮当前无法独立复核", "请核对该轮是否已结案、已录入复核，或当前账号是否参与过投票或发布。"))
		default:
			problem = workgroupMonthlyProblem(ctx, err)
			if problem == nil {
				return nil, err
			}
		}
	}
	return generated.SaveStaffReviewPayrollAuditdefaultApplicationProblemPlusJSONResponse{Body: *problem, StatusCode: problem.Status}, nil
}
