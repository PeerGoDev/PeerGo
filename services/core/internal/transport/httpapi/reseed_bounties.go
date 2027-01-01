package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
	"github.com/peergo/peergo/services/core/internal/modules/economy/reseedbounty"
	"github.com/peergo/peergo/services/core/internal/modules/identity"
)

type ReseedBountyRepository interface {
	Policy(context.Context) (reseedbounty.Policy, error)
	PoolBalance(context.Context) (int64, error)
	List(context.Context, uuid.UUID, []int64) ([]reseedbounty.Offer, error)
	ListRescues(context.Context, uuid.UUID, []int64, time.Time) ([]reseedbounty.Rescue, error)
	Publish(context.Context, reseedbounty.Publish, time.Time) error
	Accept(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) error
	ClaimRescue(context.Context, int64, uuid.UUID, uuid.UUID, time.Time) error
	Administration(context.Context) (reseedbounty.Administration, error)
	SavePolicy(context.Context, reseedbounty.Policy, uuid.UUID, uuid.UUID, time.Time) error
}

func (h *Handler) WithReseedBounties(repository ReseedBountyRepository) *Handler {
	h.reseedBounties = repository
	return h
}

func (h *Handler) ListMyReseedBounties(ctx context.Context, request generated.ListMyReseedBountiesRequestObject) (generated.ListMyReseedBountiesResponseObject, error) {
	session, err := h.identity.CurrentSession(ctx, sessionTokenFromContext(ctx))
	if err != nil {
		return generated.ListMyReseedBountiesdefaultApplicationProblemPlusJSONResponse{Body: bountyProblem(ctx, err), StatusCode: bountyStatus(err)}, nil
	}
	decision, err := h.authorization.Authorize(ctx, authz.Request{
		Subject: authz.Subject{ID: session.User.ID, Status: authz.SubjectActive}, Action: authz.ActionTorrentRead,
		CredentialAudience: authz.AudienceWebSession, Resource: authz.Resource{Scope: authz.SiteScope()},
		Context: authz.EvaluationContext{Now: time.Now().UTC()},
	})
	if err != nil {
		return nil, err
	}
	if !decision.Allow {
		err = authz.ErrForbidden
		return generated.ListMyReseedBountiesdefaultApplicationProblemPlusJSONResponse{Body: bountyProblem(ctx, err), StatusCode: bountyStatus(err)}, nil
	}
	if h.reseedBounties == nil {
		return nil, errors.New("reseed bounty repository is unavailable")
	}
	var torrentIDs []int64
	if request.Params.TorrentIds != nil {
		torrentIDs = *request.Params.TorrentIds
	}
	policy, poolBalance, items, rescues, err := loadReseedBountyDashboard(ctx, h.reseedBounties, session.User.ID, torrentIDs, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	response := generated.ListMyReseedBounties200JSONResponse{
		Policy: bountyPolicyDTO(policy), PoolBalance: poolBalance,
		Items:   make([]generated.ReseedBountyOffer, 0, len(items)),
		Rescues: make([]generated.ZeroSeedRescue, 0, len(rescues)),
	}
	for _, item := range items {
		response.Items = append(response.Items, generated.ReseedBountyOffer{
			Id: item.ID, TorrentId: item.TorrentID, Title: item.Title,
			Channel: generated.ReseedBountyOfferChannel(item.Channel), State: generated.ReseedBountyOfferState(item.State),
			Amount: item.Amount, Payout: item.Payout, SeedingHours: item.SeedingHours, AcceptUntil: item.AcceptUntil,
			ContinuationDays: item.ContinuationDays,
			Claims:           item.Claims, PublishedByMe: item.PublishedByMe, MyClaim: item.MyClaim, MyHours: item.MyHours, SelfClaim: item.SelfClaim,
		})
	}
	for _, rescue := range rescues {
		response.Rescues = append(response.Rescues, generated.ZeroSeedRescue{
			Id: rescue.ID, TorrentId: rescue.TorrentID, Title: rescue.Title, Mine: rescue.Mine,
			ClaimantName: rescue.ClaimantName,
			ClaimedAt:    rescue.ClaimedAt, MonthEnd: rescue.MonthEnd, SettledAt: rescue.SettledAt, Reward: rescue.Reward,
			CancelledAt: rescue.CancelledAt, CancelReason: rescue.CancelReason,
			WindowDays: rescue.WindowDays, FirstHours: rescue.FirstHours, TopHours: rescue.TopHours,
		})
	}
	return response, nil
}

// loadReseedBountyDashboard 聚合补种中心的展示数据。
//
// Policy 决定前端是否渲染发布入口，读取失败必须向上返回，不能静默降级成空策略，
// 否则会掩盖策略缺失并让入口消失。其余三块都是补充展示：奖池余额、已有悬赏、
// 0 种救援列表。线上若因迁移未跑齐导致其中某张表/列缺失，只让对应区块为空，
// 不能把整个接口变成 500——否则前端拿不到 policy，连发布个人悬赏按钮都不渲染。
// 写操作（Publish/Accept/Claim）不经过此函数，仍会正常暴露真实错误，不会被掩盖。
func loadReseedBountyDashboard(
	ctx context.Context,
	repository ReseedBountyRepository,
	userID uuid.UUID,
	torrentIDs []int64,
	now time.Time,
) (reseedbounty.Policy, int64, []reseedbounty.Offer, []reseedbounty.Rescue, error) {
	policy, err := repository.Policy(ctx)
	if err != nil {
		return reseedbounty.Policy{}, 0, nil, nil, err
	}

	var poolBalance int64
	if balance, balanceErr := repository.PoolBalance(ctx); balanceErr == nil {
		poolBalance = balance
	}

	var offers []reseedbounty.Offer
	if listed, listErr := repository.List(ctx, userID, torrentIDs); listErr == nil {
		offers = listed
	}

	var rescues []reseedbounty.Rescue
	if listed, listErr := repository.ListRescues(ctx, userID, torrentIDs, now); listErr == nil {
		rescues = listed
	}

	return policy, poolBalance, offers, rescues, nil
}

func (h *Handler) ClaimZeroSeedRescue(ctx context.Context, request generated.ClaimZeroSeedRescueRequestObject) (generated.ClaimZeroSeedRescueResponseObject, error) {
	now := time.Now().UTC()
	userID, decisionID, err := h.bountyMemberWrite(ctx, string(request.Params.XCSRFToken), now)
	if err == nil {
		err = h.reseedBounties.ClaimRescue(ctx, request.TorrentId, userID, decisionID, now)
	}
	if err != nil {
		return generated.ClaimZeroSeedRescuedefaultApplicationProblemPlusJSONResponse{Body: bountyProblem(ctx, err), StatusCode: bountyStatus(err)}, nil
	}
	return generated.ClaimZeroSeedRescue204Response{}, nil
}

func (h *Handler) PublishMemberReseedBounty(ctx context.Context, request generated.PublishMemberReseedBountyRequestObject) (generated.PublishMemberReseedBountyResponseObject, error) {
	now := time.Now().UTC()
	userID, decisionID, err := h.bountyMemberWrite(ctx, string(request.Params.XCSRFToken), now)
	if err == nil {
		err = h.publishBounty(ctx, request.Body, userID, decisionID, false, now)
	}
	if err != nil {
		return generated.PublishMemberReseedBountydefaultApplicationProblemPlusJSONResponse{Body: bountyProblem(ctx, err), StatusCode: bountyStatus(err)}, nil
	}
	return generated.PublishMemberReseedBounty204Response{}, nil
}

func (h *Handler) AcceptReseedBounty(ctx context.Context, request generated.AcceptReseedBountyRequestObject) (generated.AcceptReseedBountyResponseObject, error) {
	now := time.Now().UTC()
	userID, decisionID, err := h.bountyMemberWrite(ctx, string(request.Params.XCSRFToken), now)
	if err == nil {
		err = h.reseedBounties.Accept(ctx, request.BountyId, userID, decisionID, now)
	}
	if err != nil {
		return generated.AcceptReseedBountydefaultApplicationProblemPlusJSONResponse{Body: bountyProblem(ctx, err), StatusCode: bountyStatus(err)}, nil
	}
	return generated.AcceptReseedBounty204Response{}, nil
}

func (h *Handler) PublishOfficialReseedBounty(ctx context.Context, request generated.PublishOfficialReseedBountyRequestObject) (generated.PublishOfficialReseedBountyResponseObject, error) {
	now := time.Now().UTC()
	session, problem, err := h.authenticateStaffWrite(ctx, request.Params.XCSRFToken)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		return generated.PublishOfficialReseedBountydefaultApplicationProblemPlusJSONResponse{Body: *problem, StatusCode: problem.Status}, nil
	}
	actor := staffActor(session)
	decision, err := authz.AuthorizeStaffAction(ctx, h.authorization, actor, authz.ActionEconomySeedingRewardPolicyIssue, authz.SiteScope(), now, "publish-official-reseed-bounty")
	if err == nil {
		err = h.publishBounty(ctx, request.Body, actor.Subject.ID, decision.ID, true, now)
	}
	if err != nil {
		return generated.PublishOfficialReseedBountydefaultApplicationProblemPlusJSONResponse{Body: bountyProblem(ctx, err), StatusCode: bountyStatus(err)}, nil
	}
	return generated.PublishOfficialReseedBounty204Response{}, nil
}

func (h *Handler) GetReseedBountySettings(ctx context.Context, _ generated.GetReseedBountySettingsRequestObject) (generated.GetReseedBountySettingsResponseObject, error) {
	session, problem, err := h.authenticateStaffRead(ctx)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		return generated.GetReseedBountySettingsdefaultApplicationProblemPlusJSONResponse{Body: *problem, StatusCode: problem.Status}, nil
	}
	if _, err = authz.AuthorizeStaffAction(ctx, h.authorization, staffActor(session), authz.ActionEconomySeedingRewardPolicyRead, authz.SiteScope(), time.Now().UTC(), "read-reseed-bounty-settings"); err != nil {
		return generated.GetReseedBountySettingsdefaultApplicationProblemPlusJSONResponse{Body: bountyProblem(ctx, err), StatusCode: bountyStatus(err)}, nil
	}
	if h.reseedBounties == nil {
		return nil, errors.New("reseed bounty repository is unavailable")
	}
	info, err := h.reseedBounties.Administration(ctx)
	if err != nil {
		return nil, err
	}
	return generated.GetReseedBountySettings200JSONResponse{
		Policy: bountyPolicyDTO(info.Policy), PoolBalance: info.PoolBalance, PoolReserved: info.PoolReserved,
		PoolInitialized: info.PoolInitialized, TrialStartedAt: info.TrialStartedAt, TrialEndsAt: info.TrialEndsAt,
		Evaluated: info.Evaluated, Accepted: info.Accepted, Completed: info.Completed,
		SurvivalEvaluated: info.SurvivalEvaluated, Surviving: info.Surviving,
	}, nil
}

func (h *Handler) SaveReseedBountySettings(ctx context.Context, request generated.SaveReseedBountySettingsRequestObject) (generated.SaveReseedBountySettingsResponseObject, error) {
	now := time.Now().UTC()
	session, problem, err := h.authenticateStaffWrite(ctx, request.Params.XCSRFToken)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		return generated.SaveReseedBountySettingsdefaultApplicationProblemPlusJSONResponse{Body: *problem, StatusCode: problem.Status}, nil
	}
	actor := staffActor(session)
	decision, err := authz.AuthorizeStaffAction(ctx, h.authorization, actor, authz.ActionEconomySeedingRewardPolicyIssue, authz.SiteScope(), now, "save-reseed-bounty-settings")
	if err == nil {
		switch {
		case request.Body == nil:
			err = reseedbounty.ErrInput
		case h.reseedBounties == nil:
			return nil, errors.New("reseed bounty repository is unavailable")
		default:
			err = h.reseedBounties.SavePolicy(ctx, bountyPolicyInput(*request.Body), actor.Subject.ID, decision.ID, now)
		}
	}
	if err != nil {
		return generated.SaveReseedBountySettingsdefaultApplicationProblemPlusJSONResponse{Body: bountyProblem(ctx, err), StatusCode: bountyStatus(err)}, nil
	}
	return generated.SaveReseedBountySettings204Response{}, nil
}

func (h *Handler) bountyMemberWrite(ctx context.Context, csrf string, now time.Time) (uuid.UUID, uuid.UUID, error) {
	user, err := h.identity.AuthenticateWrite(ctx, sessionTokenFromContext(ctx), csrf)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	if h.reseedBounties == nil {
		return uuid.Nil, uuid.Nil, errors.New("reseed bounty repository is unavailable")
	}
	decision, err := authz.AuthorizeWebSelfAction(ctx, h.authorization, user.User.ID, authz.ActionTorrentReseedRequestSelf, now)
	return user.User.ID, decision.ID, err
}

func (h *Handler) publishBounty(ctx context.Context, input *generated.ReseedBountyPublish, user, decision uuid.UUID, official bool, now time.Time) error {
	if input == nil {
		return reseedbounty.ErrInput
	}
	if h.reseedBounties == nil {
		return errors.New("reseed bounty repository is unavailable")
	}
	return h.reseedBounties.Publish(ctx, reseedbounty.Publish{
		ID: input.RequestId, UserID: user, DecisionID: decision, TorrentID: input.TorrentId, Amount: input.Amount, Official: official,
	}, now)
}

func bountyStatus(err error) int {
	switch {
	case errors.Is(err, identity.ErrSessionNotFound):
		return http.StatusUnauthorized
	case errors.Is(err, authz.ErrForbidden), errors.Is(err, identity.ErrInvalidCSRF), errors.Is(err, reseedbounty.ErrRelated), errors.Is(err, reseedbounty.ErrSelfClaim), errors.Is(err, reseedbounty.ErrUploader), errors.Is(err, reseedbounty.ErrOfficialDisabled):
		return http.StatusForbidden
	case errors.Is(err, reseedbounty.ErrInput):
		return http.StatusBadRequest
	case errors.Is(err, reseedbounty.ErrLimit), errors.Is(err, reseedbounty.ErrRescueBanned):
		return http.StatusTooManyRequests
	case errors.Is(err, reseedbounty.ErrClosed), errors.Is(err, reseedbounty.ErrConflict), errors.Is(err, reseedbounty.ErrPool), errors.Is(err, economy.ErrInsufficientBalance):
		return http.StatusConflict
	case errors.Is(err, reseedbounty.ErrRescueClaimed), errors.Is(err, reseedbounty.ErrRescueIneligible),
		errors.Is(err, reseedbounty.ErrRescueBountyConflict), errors.Is(err, reseedbounty.ErrRescueConflict),
		errors.Is(err, reseedbounty.ErrRescueCancelled):
		return http.StatusConflict
	default:
		return http.StatusServiceUnavailable
	}
}

func bountyProblem(ctx context.Context, err error) generated.Problem {
	message, code := "悬赏暂时无法处理，请稍后重试。", "reseed_bounty_unavailable"
	switch {
	case errors.Is(err, reseedbounty.ErrInput):
		message, code = "请核对设置的数值范围和金额档位。", "reseed_bounty_input"
	case errors.Is(err, reseedbounty.ErrClosed):
		message, code = "悬赏入口已暂停、任务已结束，或种子当前不符合要求。", "reseed_bounty_closed"
	case errors.Is(err, reseedbounty.ErrOfficialDisabled):
		message, code = "官方悬赏暂未开放，目前只支持个人悬赏。", "reseed_bounty_official_disabled"
	case errors.Is(err, reseedbounty.ErrConflict):
		message, code = "这个种子已有进行中的悬赏，请查看原任务。", "reseed_bounty_conflict"
	case errors.Is(err, reseedbounty.ErrRelated):
		message, code = "根据悬赏防刷规则，当前账号不能领取这单。", "reseed_bounty_related"
	case errors.Is(err, reseedbounty.ErrSelfClaim):
		message, code = "不能领取自己发布的补种悬赏。", "reseed_bounty_self_claim"
	case errors.Is(err, reseedbounty.ErrRescueClaimed):
		message, code = "这个种子已有进行中的救援认领。", "zero_seed_rescue_claimed"
	case errors.Is(err, reseedbounty.ErrRescueIneligible):
		message, code = "Tracker 尚未确认该种子为 0 做种，或尚未确认你是唯一续保者。", "zero_seed_rescue_ineligible"
	case errors.Is(err, reseedbounty.ErrRescueBountyConflict):
		message, code = "这个种子有进行中的补种悬赏，不能同时认领 0 种救援。", "zero_seed_rescue_bounty_conflict"
	case errors.Is(err, reseedbounty.ErrRescueConflict):
		message, code = "这个种子有进行中的 0 种救援认领，不能同时发布悬赏。", "reseed_bounty_rescue_conflict"
	case errors.Is(err, reseedbounty.ErrRescueCancelled):
		message, code = "你近期放弃过这个种子的救援，暂时不能重新认领。", "zero_seed_rescue_cancelled"
	case errors.Is(err, reseedbounty.ErrRescueBanned):
		message, code = "近期放弃的救援过多，暂停认领新的 0 种救援。", "zero_seed_rescue_banned"
	case errors.Is(err, reseedbounty.ErrUploader):
		message, code = "官方悬赏的发起人和种子上传者不能领取该任务。", "reseed_bounty_uploader"
	case errors.Is(err, reseedbounty.ErrLimit):
		message, code = "已达到本周期的发布或接单上限。", "reseed_bounty_limit"
	case errors.Is(err, reseedbounty.ErrPool):
		message, code = "官方奖金池余额不足，或设置的上限低于已冻结金额。", "reseed_bounty_pool"
	case errors.Is(err, economy.ErrInsufficientBalance):
		message, code = "魔力余额不足，悬赏未发布。", "reseed_bounty_balance"
	case errors.Is(err, identity.ErrSessionNotFound):
		message, code = "请登录后重试。", "session_required"
	case errors.Is(err, authz.ErrForbidden), errors.Is(err, identity.ErrInvalidCSRF):
		message, code = "当前账号或会话没有操作权限。", "reseed_bounty_denied"
	}
	return newProblemFromContext(ctx, bountyStatus(err), code, "补种悬赏", message)
}

func bountyPolicyDTO(p reseedbounty.Policy) generated.ReseedBountyPolicy {
	values := generated.ReseedBountyPolicy{
		Enabled:                  p.Enabled,
		OfficialBountyEnabled:    p.OfficialBountyEnabled,
		SeedingHours:             p.SeedingHours,
		ContinuationDays:         p.ContinuationDays,
		OfficialSeedingHours:     p.OfficialSeedingHours,
		OfficialContinuationDays: p.OfficialContinuationDays,
		AcceptanceDays:           p.AcceptanceDays,
		FeePercent:               p.FeePercent,
		MaximumMagic:             p.MaximumMagic,
		PublishPerWeek:           p.PublishPerWeek,
		AcceptPerMonth:           p.AcceptPerMonth,
		PoolInitialMagic:         p.PoolInitialMagic,
		PoolMaximumMagic:         p.PoolMaximumMagic,
		TrialMonths:              p.TrialMonths,
		SurvivalDays:             p.SurvivalDays,
		TargetPoolMagic:          p.TargetPoolMagic,
		TargetCompletionPercent:  p.TargetCompletionPercent,
		TargetSurvivalPercent:    p.TargetSurvivalPercent,
		RescueEnabled:            p.RescueEnabled,
		RescueMonthlyLimit:       p.RescueMonthlyLimit,
		RescueFirstMagic:         p.RescueFirstMagic,
		RescueTopMagic:           p.RescueTopMagic,
		RescueWindowDays:         p.RescueWindowDays,
		RescueIdleGraceHours:     p.RescueIdleGraceHours,
		RescueFirstHours:         p.RescueFirstHours,
		RescueTopHours:           p.RescueTopHours,
		RescueBanAfterCancels:    p.RescueBanAfterCancels,
		SuggestedAmounts:         make([]generated.ReseedBountySuggestedAmount, 0, len(p.SuggestedAmounts)),
	}
	for _, band := range p.SuggestedAmounts {
		values.SuggestedAmounts = append(values.SuggestedAmounts, generated.ReseedBountySuggestedAmount{UpperGib: band.UpperGiB, Minimum: band.Minimum, Maximum: band.Maximum})
	}
	return values
}

func bountyPolicyInput(p generated.ReseedBountyPolicy) reseedbounty.Policy {
	values := reseedbounty.Policy{
		Enabled:                  p.Enabled,
		OfficialBountyEnabled:    p.OfficialBountyEnabled,
		SeedingHours:             p.SeedingHours,
		ContinuationDays:         p.ContinuationDays,
		OfficialSeedingHours:     p.OfficialSeedingHours,
		OfficialContinuationDays: p.OfficialContinuationDays,
		AcceptanceDays:           p.AcceptanceDays,
		FeePercent:               p.FeePercent,
		MaximumMagic:             p.MaximumMagic,
		PublishPerWeek:           p.PublishPerWeek,
		AcceptPerMonth:           p.AcceptPerMonth,
		PoolInitialMagic:         p.PoolInitialMagic,
		PoolMaximumMagic:         p.PoolMaximumMagic,
		TrialMonths:              p.TrialMonths,
		SurvivalDays:             p.SurvivalDays,
		TargetPoolMagic:          p.TargetPoolMagic,
		TargetCompletionPercent:  p.TargetCompletionPercent,
		TargetSurvivalPercent:    p.TargetSurvivalPercent,
		RescueEnabled:            p.RescueEnabled,
		RescueMonthlyLimit:       p.RescueMonthlyLimit,
		RescueFirstMagic:         p.RescueFirstMagic,
		RescueTopMagic:           p.RescueTopMagic,
		RescueWindowDays:         p.RescueWindowDays,
		RescueIdleGraceHours:     p.RescueIdleGraceHours,
		RescueFirstHours:         p.RescueFirstHours,
		RescueTopHours:           p.RescueTopHours,
		RescueBanAfterCancels:    p.RescueBanAfterCancels,
		SuggestedAmounts:         make([]reseedbounty.SuggestedAmount, 0, len(p.SuggestedAmounts)),
	}
	for _, band := range p.SuggestedAmounts {
		values.SuggestedAmounts = append(values.SuggestedAmounts, reseedbounty.SuggestedAmount{UpperGiB: band.UpperGib, Minimum: band.Minimum, Maximum: band.Maximum})
	}
	return values
}
