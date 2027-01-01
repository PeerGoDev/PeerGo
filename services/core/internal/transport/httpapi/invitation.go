package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
	"github.com/peergo/peergo/services/core/internal/modules/identity"
)

func (h *Handler) GetMyInvitations(ctx context.Context, request generated.GetMyInvitationsRequestObject) (generated.GetMyInvitationsResponseObject, error) {
	limit := identity.DefaultInvitationHistoryLimit
	if request.Params.Limit != nil {
		limit = *request.Params.Limit
	}
	offset := 0
	if request.Params.Offset != nil {
		offset = *request.Params.Offset
	}
	overview, err := h.invitations.Overview(ctx, sessionTokenFromContext(ctx), limit, offset)
	switch {
	case errors.Is(err, identity.ErrInvitationInput):
		problem := newProblemFromContext(ctx, http.StatusBadRequest, "invalid_invitation_query", "邀请记录查询无效", "每页数量必须在 1 到 100 之间，偏移量必须在 0 到 99999 之间。")
		return generated.GetMyInvitations400ApplicationProblemPlusJSONResponse{
			ProblemResponseApplicationProblemPlusJSONResponse: generated.ProblemResponseApplicationProblemPlusJSONResponse(problem),
		}, nil
	case errors.Is(err, identity.ErrSessionNotFound):
		problem := newProblemFromContext(ctx, http.StatusUnauthorized, "session_required", "需要登录", "请重新登录后查看自己的邀请记录。")
		return generated.GetMyInvitations401ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, authz.ErrForbidden), errors.Is(err, identity.ErrInvitationIneligible):
		problem := newProblemFromContext(ctx, http.StatusForbidden, "invitation_read_denied", "无法查看邀请", "当前账户暂时不能使用邀请功能。")
		return generated.GetMyInvitations403ApplicationProblemPlusJSONResponse(problem), nil
	case err != nil:
		return nil, err
	}
	return generated.GetMyInvitations200JSONResponse(invitationOverviewDTO(overview)), nil
}

func (h *Handler) IssueMyInvitation(ctx context.Context, request generated.IssueMyInvitationRequestObject) (generated.IssueMyInvitationResponseObject, error) {
	if request.Body == nil {
		problem := newProblemFromContext(ctx, http.StatusBadRequest, "invalid_invitation_issue", "无法签发邀请码", "请输入被邀请人的邮箱。")
		return generated.IssueMyInvitation400ApplicationProblemPlusJSONResponse{
			ProblemResponseApplicationProblemPlusJSONResponse: generated.ProblemResponseApplicationProblemPlusJSONResponse(problem),
		}, nil
	}
	result, err := h.invitations.Issue(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), string(request.Body.Email))
	switch {
	case errors.Is(err, identity.ErrInvitationInput):
		problem := newProblemFromContext(ctx, http.StatusBadRequest, "invalid_invitation_issue", "无法签发邀请码", "请输入有效的被邀请人邮箱。")
		return generated.IssueMyInvitation400ApplicationProblemPlusJSONResponse{
			ProblemResponseApplicationProblemPlusJSONResponse: generated.ProblemResponseApplicationProblemPlusJSONResponse(problem),
		}, nil
	case errors.Is(err, identity.ErrSessionNotFound):
		problem := newProblemFromContext(ctx, http.StatusUnauthorized, "session_required", "需要登录", "请重新登录后签发邀请码。")
		return generated.IssueMyInvitation401ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, identity.ErrInvalidCSRF):
		problem := newProblemFromContext(ctx, http.StatusForbidden, "csrf_invalid", "请求验证失败", "请刷新页面后重试。")
		return generated.IssueMyInvitation403ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, authz.ErrForbidden):
		problem := newProblemFromContext(ctx, http.StatusForbidden, "invitation_issue_denied", "无法签发邀请码", "当前账户没有签发邀请码的权限。")
		return generated.IssueMyInvitation403ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, identity.ErrInvitationDisabled):
		problem := newProblemFromContext(ctx, http.StatusForbidden, "member_invitations_disabled", "成员邀请暂未开放", "管理员当前没有开放成员签发邀请码。")
		return generated.IssueMyInvitation403ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, identity.ErrInvitationIneligible):
		problem := newProblemFromContext(ctx, http.StatusForbidden, "invitation_issuer_ineligible", "暂时不能签发邀请码", "当前账户尚未满足邮箱、注册时长、等级或账户状态要求。")
		return generated.IssueMyInvitation403ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, identity.ErrInvitationQuota):
		problem := newProblemFromContext(ctx, http.StatusConflict, "invitation_quota_exhausted", "邀请名额已用完", "已成功邀请和当前有效邀请码已经占满可用名额。")
		return generated.IssueMyInvitation409ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, identity.ErrInvitationEmailRegistered):
		problem := newProblemFromContext(ctx, http.StatusConflict, "invitation_email_already_registered", "该邮箱已注册", "请填写尚未注册本站的邮箱。")
		return generated.IssueMyInvitation409ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, identity.ErrInvitationEmailDirectoryUnavailable):
		problem := newProblemFromContext(ctx, http.StatusServiceUnavailable, "invitation_email_check_unavailable", "暂时无法核验邮箱", "隐私凭据服务暂时不可用，请稍后重试；本次没有扣除邀请名额。")
		return generated.IssueMyInvitationdefaultApplicationProblemPlusJSONResponse{Body: problem, StatusCode: http.StatusServiceUnavailable}, nil
	case err != nil:
		return nil, err
	}
	return generated.IssueMyInvitation201JSONResponse{
		Invitation: memberInvitationDTO(result.Invitation), Token: result.Token, EmailSent: result.EmailSent,
	}, nil
}

func (h *Handler) ResendMyInvitation(ctx context.Context, request generated.ResendMyInvitationRequestObject) (generated.ResendMyInvitationResponseObject, error) {
	problem := func(status int, code, title, detail string) (generated.ResendMyInvitationResponseObject, error) {
		return generated.ResendMyInvitationdefaultApplicationProblemPlusJSONResponse{
			Body: newProblemFromContext(ctx, status, code, title, detail), StatusCode: status,
		}, nil
	}
	if request.Body == nil {
		return problem(http.StatusBadRequest, "invalid_invitation_resend", "无法重新发送", "请刷新邀请记录后重试。")
	}
	var email string
	if request.Body.Email != nil {
		email = string(*request.Body.Email)
	}
	var token string
	if request.Body.Token != nil {
		token = *request.Body.Token
	}
	result, err := h.invitations.Resend(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.InvitationId, email, token)
	switch {
	case errors.Is(err, identity.ErrInvitationInput):
		return problem(http.StatusBadRequest, "invalid_invitation_resend", "重发信息不完整", "请提供原邀请码或原注册链接，并填写原邮箱。")
	case errors.Is(err, identity.ErrSessionNotFound):
		return problem(http.StatusUnauthorized, "session_required", "需要登录", "请重新登录后重发邀请。")
	case errors.Is(err, identity.ErrInvalidCSRF):
		return problem(http.StatusForbidden, "csrf_invalid", "请求验证失败", "请刷新页面后重试。")
	case errors.Is(err, authz.ErrForbidden), errors.Is(err, identity.ErrInvitationIneligible), errors.Is(err, identity.ErrInvitationDisabled):
		return problem(http.StatusForbidden, "invitation_resend_denied", "无法重新发送", "当前账户暂时不能发送邀请邮件。")
	case errors.Is(err, identity.ErrInvitationUnavailable), errors.Is(err, identity.ErrInvitationNotFound):
		return problem(http.StatusConflict, "invitation_unavailable", "邀请已不可用", "只能重发本人签发且尚未领取、未撤销、未到期的有效邀请。")
	case errors.Is(err, identity.ErrInvitationResendChanged):
		return problem(http.StatusConflict, "invitation_resend_changed", "邀请状态已更新", "请刷新邀请记录后重试。已有投递信息的邀请只能发送至原邮箱。")
	case errors.Is(err, identity.ErrInvitationResendMismatch):
		return problem(http.StatusConflict, "invitation_resend_mismatch", "邀请信息核验失败", "请核对原邀请码或原注册链接及原邮箱。未发送邮件，也未扣除名额。")
	case errors.Is(err, identity.ErrInvitationResendCooldown):
		return problem(http.StatusTooManyRequests, "invitation_resend_cooldown", "邮件发送过于频繁", "请在上次发送两分钟后重试。本次不会扣除邀请名额。")
	case errors.Is(err, identity.ErrInvitationEmailDirectoryUnavailable):
		return problem(http.StatusServiceUnavailable, "invitation_email_check_unavailable", "邀请邮件服务暂不可用", "请稍后重试，原链接和邀请名额未变。")
	case err != nil:
		return nil, err
	}
	response := generated.ResendMyInvitation200JSONResponse{
		Invitation: memberInvitationDTO(result.Invitation), EmailSent: result.EmailSent,
	}
	return response, nil
}

func (h *Handler) RevokeMyInvitation(ctx context.Context, request generated.RevokeMyInvitationRequestObject) (generated.RevokeMyInvitationResponseObject, error) {
	result, err := h.invitations.Revoke(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.InvitationId)
	switch {
	case errors.Is(err, identity.ErrInvitationInput):
		problem := newProblemFromContext(ctx, http.StatusBadRequest, "invalid_invitation_revocation", "无法撤销邀请码", "邀请码标识无效，请刷新页面后重试。")
		return generated.RevokeMyInvitation400ApplicationProblemPlusJSONResponse{
			ProblemResponseApplicationProblemPlusJSONResponse: generated.ProblemResponseApplicationProblemPlusJSONResponse(problem),
		}, nil
	case errors.Is(err, identity.ErrSessionNotFound):
		problem := newProblemFromContext(ctx, http.StatusUnauthorized, "session_required", "需要登录", "请重新登录后撤销邀请码。")
		return generated.RevokeMyInvitation401ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, identity.ErrInvalidCSRF):
		problem := newProblemFromContext(ctx, http.StatusForbidden, "csrf_invalid", "请求验证失败", "请刷新页面后重试。")
		return generated.RevokeMyInvitation403ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, authz.ErrForbidden):
		problem := newProblemFromContext(ctx, http.StatusForbidden, "invitation_revoke_denied", "无法撤销邀请码", "当前账户没有撤销邀请码的权限。")
		return generated.RevokeMyInvitation403ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, identity.ErrInvitationUnavailable), errors.Is(err, identity.ErrInvitationNotFound):
		problem := newProblemFromContext(ctx, http.StatusConflict, "invitation_not_revocable", "邀请码不能撤销", "邀请码可能已经被领取、使用或撤销，请刷新记录后确认。")
		return generated.RevokeMyInvitation409ApplicationProblemPlusJSONResponse(problem), nil
	case err != nil:
		return nil, err
	}
	return generated.RevokeMyInvitation200JSONResponse(memberInvitationDTO(result)), nil
}

func invitationOverviewDTO(overview identity.InvitationOverview) generated.InvitationOverview {
	items := make([]generated.MemberInvitation, 0, len(overview.Items))
	for _, item := range overview.Items {
		items = append(items, memberInvitationDTO(item))
	}
	eligibility := overview.Eligibility
	directMembers := make([]generated.InvitedMember, 0, len(overview.Network.DirectMembers))
	for _, member := range overview.Network.DirectMembers {
		directMembers = append(directMembers, invitedMemberDTO(member))
	}
	ancestorMembers := make([]generated.InvitedMember, 0, len(overview.Network.AncestorMembers))
	for _, member := range overview.Network.AncestorMembers {
		ancestorMembers = append(ancestorMembers, invitedMemberDTO(member))
	}
	return generated.InvitationOverview{
		Eligibility: generated.InvitationEligibility{
			Enabled: eligibility.Enabled, Eligible: eligibility.Eligible,
			Blocker:             generated.InvitationEligibilityBlocker(eligibility.Blocker),
			InviteValidDays:     eligibility.InviteValidDays,
			MaxInvitesPerMember: eligibility.MaxInvitesPerMember,
			UsedInvites:         eligibility.UsedInvites, RemainingInvites: eligibility.RemainingInvites,
			MinimumAccountAgeDays: eligibility.MinimumAccountAgeDays,
			CurrentAccountAgeDays: eligibility.CurrentAccountAgeDays,
			MinimumLevel:          eligibility.MinimumLevel, CurrentLevel: eligibility.CurrentLevel,
			EmailVerified:             eligibility.EmailVerified,
			TemporaryInvites:          eligibility.TemporaryInvites,
			TemporaryInviteNextExpiry: eligibility.TemporaryInviteNextExpiry,
		},
		Items: items,
		Network: generated.InvitationNetwork{
			DirectMembers: directMembers, AncestorMembers: ancestorMembers,
			DirectCount:      overview.Network.DirectCount,
			TotalDescendants: overview.Network.TotalDescendants,
			HaremReward:      historicalInvitationRewardDTO(overview.Network.HaremReward),
			InvitationReward: historicalInvitationRewardDTO(overview.Network.InvitationReward),
			LiveHaremReward: generated.LiveHaremReward{
				Policy: generated.HaremRewardPolicySummary{
					Revision:         overview.Network.LiveHaremReward.Policy.Revision,
					Enabled:          overview.Network.LiveHaremReward.Policy.Enabled,
					RewardBps:        int(overview.Network.LiveHaremReward.Policy.RewardBPS),
					Depth:            int(overview.Network.LiveHaremReward.Policy.Depth),
					MinimumSeedCount: int(overview.Network.LiveHaremReward.Policy.MinimumSeedCount),
					HourlyCap:        strconv.FormatInt(overview.Network.LiveHaremReward.Policy.HourlyCap, 10),
					ActivityDays:     int(overview.Network.LiveHaremReward.Policy.ActivityDays),
					SettlementHours:  int(overview.Network.LiveHaremReward.Policy.SettlementHours),
					EffectiveFrom:    overview.Network.LiveHaremReward.Policy.EffectiveFrom,
				},
				CurrentHourlyEstimateMilli: strconv.FormatInt(overview.Network.LiveHaremReward.CurrentHourlyEstimateMilli, 10),
				AwardedAmount:              strconv.FormatInt(overview.Network.LiveHaremReward.AwardedAmount, 10),
				SettlementCount:            overview.Network.LiveHaremReward.SettlementCount,
				LastSettledAt:              overview.Network.LiveHaremReward.LastSettledAt,
			},
		},
		Total: overview.Total, Limit: overview.Limit,
		Offset: overview.Offset, ObservedAt: overview.ObservedAt,
	}
}

func invitedMemberDTO(member identity.InvitedMember) generated.InvitedMember {
	var seedingBytes *string
	if member.SeedingBytes != nil {
		seedingBytes = valuePointer(strconv.FormatInt(*member.SeedingBytes, 10))
	}
	return generated.InvitedMember{
		NumericId: member.NumericID, Username: member.Username,
		DisplayName:              member.DisplayName,
		Source:                   generated.InvitationRelationshipSource(member.Source),
		EstablishedAt:            member.EstablishedAt,
		LastActiveAt:             member.LastActiveAt,
		LatestRewardWindow:       member.LatestRewardWindow,
		CurrentSeedingCount:      int(member.CurrentSeedingCount),
		OnlineSeedingCount:       member.OnlineSeedingCount,
		SeedingBytes:             seedingBytes,
		CurrentSeedingReward:     strconv.FormatInt(member.CurrentSeedingReward, 10),
		CurrentContributionMilli: strconv.FormatInt(member.CurrentContributionMilli, 10),
		HaremEligible:            member.HaremEligible,
	}
}

func historicalInvitationRewardDTO(reward identity.HistoricalInvitationReward) generated.HistoricalInvitationReward {
	return generated.HistoricalInvitationReward{
		Amount:         strconv.FormatInt(reward.Amount, 10),
		SourceRows:     reward.SourceRows,
		LastRewardedAt: reward.LastRewardedAt,
	}
}

func memberInvitationDTO(item identity.MemberInvitation) generated.MemberInvitation {
	return generated.MemberInvitation{
		Id: item.ID, Source: generated.MemberInvitationSource(item.Source),
		Status: generated.InvitationStatus(item.Status), EmailBound: item.EmailBound,
		ResendReady: &item.ResendReady, ResendAfter: item.ResendAfter,
		InviteeUsername: item.InviteeUsername, CreatedAt: item.CreatedAt,
		ExpiresAt: item.ExpiresAt, ClaimedAt: item.ClaimedAt,
		ConsumedAt: item.ConsumedAt, RevokedAt: item.RevokedAt,
	}
}
