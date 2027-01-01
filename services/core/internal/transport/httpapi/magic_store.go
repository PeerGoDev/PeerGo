package httpapi

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
	"github.com/peergo/peergo/services/core/internal/modules/economy/magicstore"
	"github.com/peergo/peergo/services/core/internal/modules/identity"
)

type MagicStoreService interface {
	ShopOverview(context.Context, string) (magicstore.ShopOverview, error)
	Purchase(context.Context, string, string, uuid.UUID, magicstore.ItemKey, int, string, *int64, *int) (magicstore.PurchaseReceipt, error)
	SetNameStyle(context.Context, string, string, string) (magicstore.NameStyle, error)
	ActiveNameStyles(context.Context, string) ([]magicstore.NameStyle, error)
	GamesOverview(context.Context, string) (magicstore.GamesOverview, uuid.UUID, error)
	PlayScratch(context.Context, string, string, uuid.UUID) (magicstore.ScratchReceipt, error)
	BuyScratchPack(context.Context, string, string, uuid.UUID, int, int64) (magicstore.ScratchPackReceipt, error)
	BuyLotteryTickets(context.Context, string, string, uuid.UUID, int, *uuid.UUID) (magicstore.LotteryReceipt, error)
	CreateChallenge(context.Context, string, string, uuid.UUID, magicstore.PvPMode, int64, magicstore.RPSChoice, string) (magicstore.PvPChallenge, uuid.UUID, error)
	AcceptChallenge(context.Context, string, string, uuid.UUID, magicstore.RPSChoice) (magicstore.PvPChallenge, uuid.UUID, error)
	CancelChallenge(context.Context, string, string, uuid.UUID) (magicstore.PvPChallenge, uuid.UUID, error)
	PlaceSicboBet(context.Context, string, string, uuid.UUID, uuid.UUID, magicstore.SicboBetType, string, int64) (magicstore.SicboReceipt, error)
	ClaimSicboRebate(context.Context, string, string) (magicstore.SicboRebateReceipt, error)
	AcceptMagicTask(context.Context, string, string, string) (magicstore.MagicTaskReceipt, error)
	ClaimMagicTask(context.Context, string, string, string) (magicstore.MagicTaskReceipt, error)
}

type MagicStoreAdministrationService interface {
	Overview(context.Context, authz.StaffActor) (magicstore.AdminOverview, error)
	UpdateSettings(context.Context, authz.StaffActor, magicstore.Settings, int64, string) (magicstore.AdminOverview, error)
}

var errMagicStoreUnavailable = errors.New("magic store service is not configured")

// WithMagicStore attaches the magic shop and game services.
func (h *Handler) WithMagicStore(member MagicStoreService, administration MagicStoreAdministrationService) *Handler {
	h.magicStore, h.magicStoreAdministration = member, administration
	return h
}

type magicProblemSpec struct {
	status              int
	code, title, detail string
}

var magicStoreProblems = []struct {
	err  error
	spec magicProblemSpec
}{
	{magicstore.ErrInput, magicProblemSpec{http.StatusBadRequest, "invalid_magic_store_request", "请求无效", "请刷新页面后重新操作。"}},
	{identity.ErrSessionNotFound, magicProblemSpec{http.StatusUnauthorized, "session_required", "需要登录", "请重新登录后继续。"}},
	{identity.ErrInvalidCSRF, magicProblemSpec{http.StatusForbidden, "csrf_invalid", "请求验证失败", "请刷新页面后重试。"}},
	{authz.ErrForbidden, magicProblemSpec{http.StatusForbidden, "magic_store_denied", "没有权限", "当前账号不能使用这项魔力功能。"}},
	{magicstore.ErrChallengeForbidden, magicProblemSpec{http.StatusForbidden, "pvp_challenge_forbidden", "不能撤回", "只有发起人可以撤回自己的擂台。"}},
	{magicstore.ErrChallengeNotFound, magicProblemSpec{http.StatusNotFound, "pvp_challenge_not_found", "擂台不存在", "这个擂台已经不存在，请刷新列表。"}},
	{magicstore.ErrShopDisabled, magicProblemSpec{http.StatusConflict, "magic_shop_disabled", "商品暂未开放", "魔力商店或该商品已暂停销售。"}},
	{magicstore.ErrShopPriceChanged, magicProblemSpec{http.StatusConflict, "magic_shop_price_changed", "商品配置已变更", "请核对最新价格和兑换内容后重新购买。"}},
	{magicstore.ErrUploadCreditLimit, magicProblemSpec{http.StatusConflict, "magic_upload_credit_limit", "无法兑换", "有效上传量已达上限，无法继续兑换。"}},
	{magicstore.ErrGameDisabled, magicProblemSpec{http.StatusConflict, "magic_game_disabled", "游戏暂未开放", "该游戏已暂停，请稍后再来。"}},
	{magicstore.ErrInsufficientMagic, magicProblemSpec{http.StatusConflict, "magic_insufficient", "魔力值不足", "当前可用魔力值不足以完成这次操作。"}},
	{magicstore.ErrIdempotencyConflict, magicProblemSpec{http.StatusConflict, "magic_idempotency_conflict", "请求标识已经使用", "请刷新页面后重新操作。"}},
	{magicstore.ErrSettingsConflict, magicProblemSpec{http.StatusConflict, "magic_store_settings_conflict", "配置已经变化", "当前编辑基于旧版本，请重新载入后再提交。"}},
	{magicstore.ErrMonthlyLimit, magicProblemSpec{http.StatusConflict, "magic_shop_monthly_limit", "本月已达限购", "该商品本月购买数量已达上限，下个月再来吧。"}},
	{magicstore.ErrHoldingLimit, magicProblemSpec{http.StatusConflict, "magic_shop_holding_limit", "持有数量已达上限", "先用掉一些再来购买。"}},
	{magicstore.ErrInviteIneligible, magicProblemSpec{http.StatusConflict, "magic_shop_invite_ineligible", "暂不能购买邀请", "当前账号不满足发送邀请的条件，购买后也无法使用。"}},
	{magicstore.ErrVIPPermanent, magicProblemSpec{http.StatusConflict, "magic_shop_vip_permanent", "已是永久 VIP", "永久 VIP 无需再购买时长。"}},
	{magicstore.ErrAccountUnavailable, magicProblemSpec{http.StatusConflict, "magic_account_unavailable", "账号状态不可用", "账号当前不是正常状态。"}},
	{magicstore.ErrNameStyleTier, magicProblemSpec{http.StatusConflict, "name_style_tier", "样式档位不匹配", "渐变档可以选择纯色，纯色档需要升级为渐变档才能使用渐变样式。"}},
	{magicstore.ErrNameStyleMissing, magicProblemSpec{http.StatusConflict, "name_style_missing", "没有有效的彩色 ID", "请先购买彩色 ID。"}},
	{magicstore.ErrDailyLimit, magicProblemSpec{http.StatusConflict, "magic_game_daily_limit", "今日次数已用完", "明天再来试试手气。"}},
	{magicstore.ErrScratchStockEmpty, magicProblemSpec{http.StatusConflict, "scratch_stock_empty", "没有可刮的卡", "请先购买刮刮卡。"}},
	{magicstore.ErrLotteryClosed, magicProblemSpec{http.StatusConflict, "lottery_closed", "所选期次已停止售票", "请查看最新期次后重新购票。"}},
	{magicstore.ErrLotteryTicketLimit, magicProblemSpec{http.StatusConflict, "lottery_ticket_limit", "已达本期购票上限", "每人每期的购票数量有上限。"}},
	{magicstore.ErrChallengeClosed, magicProblemSpec{http.StatusConflict, "pvp_challenge_closed", "擂台已结束", "这个擂台已被应战、撤回或过期。"}},
	{magicstore.ErrChallengeOwn, magicProblemSpec{http.StatusConflict, "pvp_challenge_own", "不能应战自己", "请等待其他会员应战。"}},
	{magicstore.ErrChallengeOpenLimit, magicProblemSpec{http.StatusConflict, "pvp_challenge_open_limit", "开放擂台过多", "请等已有擂台结束或撤回后再发起。"}},
	{magicstore.ErrSicboClosed, magicProblemSpec{http.StatusConflict, "sicbo_closed", "本期已封盘", "本期已停止下注，请等下一期开奖。"}},
	{magicstore.ErrSicboBetLimit, magicProblemSpec{http.StatusConflict, "sicbo_bet_limit", "本期已下注", "每期只能下注一次，请等下一期。"}},
	{magicstore.ErrSicboDailyBetLimit, magicProblemSpec{http.StatusConflict, "sicbo_daily_bet_limit", "今日下注次数已用完", "今日下注次数已达上限，明天再来试试手气。"}},
	{magicstore.ErrSicboRebateUnavailable, magicProblemSpec{http.StatusConflict, "sicbo_rebate_unavailable", "暂无可领取返还", "昨天没有骰宝净亏损，今天没有可领取的返还。"}},
	{magicstore.ErrSicboRebateGroupOnly, magicProblemSpec{http.StatusForbidden, "sicbo_rebate_group_only", "组内成员专享", "「卷土重来」每日任务仅限工作组成员（转种组 / 种审组 / 保种组）领取。"}},

	{magicstore.ErrMagicTaskNotFound, magicProblemSpec{http.StatusNotFound, "magic_task_not_found", "任务不存在", "这个任务已经下线，请刷新页面。"}},
	{magicstore.ErrMagicTaskNotAccepted, magicProblemSpec{http.StatusConflict, "magic_task_not_accepted", "还未接取任务", "请先点击领取任务，再开始累计进度。"}},
	{magicstore.ErrMagicTaskIncomplete, magicProblemSpec{http.StatusConflict, "magic_task_incomplete", "任务尚未完成", "完成当前任务目标后才能领取奖励。"}},
}

// magicResponse turns a known magic store error into the operation's problem
// response; unknown errors and statuses the operation does not declare become
// a 500 through the returned error.
func magicResponse[T any](ctx context.Context, err error, build func(generated.Problem) (T, bool)) (T, error) {
	var zero T
	for _, candidate := range magicStoreProblems {
		if errors.Is(err, candidate.err) {
			spec := candidate.spec
			if response, ok := build(newProblemFromContext(ctx, spec.status, spec.code, spec.title, spec.detail)); ok {
				return response, nil
			}
			break
		}
	}
	return zero, err
}

func problemEnvelope(problem generated.Problem) generated.ProblemResponseApplicationProblemPlusJSONResponse {
	return generated.ProblemResponseApplicationProblemPlusJSONResponse(problem)
}

func (h *Handler) GetMyMagicShop(ctx context.Context, _ generated.GetMyMagicShopRequestObject) (generated.GetMyMagicShopResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	overview, err := h.magicStore.ShopOverview(ctx, sessionTokenFromContext(ctx))
	if err != nil {
		return magicResponse(ctx, err, func(p generated.Problem) (generated.GetMyMagicShopResponseObject, bool) {
			switch p.Status {
			case http.StatusUnauthorized:
				return generated.GetMyMagicShop401ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
			case http.StatusForbidden:
				return generated.GetMyMagicShop403ApplicationProblemPlusJSONResponse(p), true
			}
			return nil, false
		})
	}
	return generated.GetMyMagicShop200JSONResponse(magicShopOverviewDTO(overview)), nil
}

func (h *Handler) PurchaseMagicShopItem(ctx context.Context, request generated.PurchaseMagicShopItemRequestObject) (generated.PurchaseMagicShopItemResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	build := func(p generated.Problem) (generated.PurchaseMagicShopItemResponseObject, bool) {
		switch p.Status {
		case http.StatusBadRequest:
			return generated.PurchaseMagicShopItem400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
		case http.StatusUnauthorized:
			return generated.PurchaseMagicShopItem401ApplicationProblemPlusJSONResponse(p), true
		case http.StatusForbidden:
			return generated.PurchaseMagicShopItem403ApplicationProblemPlusJSONResponse(p), true
		case http.StatusConflict:
			return generated.PurchaseMagicShopItem409ApplicationProblemPlusJSONResponse(p), true
		}
		return nil, false
	}
	if request.Body == nil {
		return magicResponse(ctx, magicstore.ErrInput, build)
	}
	style := ""
	if request.Body.StyleKey != nil {
		style = *request.Body.StyleKey
	}
	receipt, err := h.magicStore.Purchase(
		ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.Params.IdempotencyKey,
		magicstore.ItemKey(request.Body.ItemKey), request.Body.Quantity, style, request.Body.ExpectedUnitPrice, request.Body.ExpectedUploadGib,
	)
	if err != nil {
		return magicResponse(ctx, err, build)
	}
	return generated.PurchaseMagicShopItem201JSONResponse{
		Order: magicShopOrderDTO(receipt.Order), BalanceAfter: strconv.FormatInt(receipt.BalanceAfter, 10), Replayed: receipt.Replayed,
	}, nil
}

func (h *Handler) SetMyNameStyle(ctx context.Context, request generated.SetMyNameStyleRequestObject) (generated.SetMyNameStyleResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	build := func(p generated.Problem) (generated.SetMyNameStyleResponseObject, bool) {
		switch p.Status {
		case http.StatusBadRequest:
			return generated.SetMyNameStyle400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
		case http.StatusUnauthorized:
			return generated.SetMyNameStyle401ApplicationProblemPlusJSONResponse(p), true
		case http.StatusForbidden:
			return generated.SetMyNameStyle403ApplicationProblemPlusJSONResponse(p), true
		case http.StatusConflict:
			return generated.SetMyNameStyle409ApplicationProblemPlusJSONResponse(p), true
		}
		return nil, false
	}
	if request.Body == nil {
		return magicResponse(ctx, magicstore.ErrInput, build)
	}
	style, err := h.magicStore.SetNameStyle(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.Body.StyleKey)
	if err != nil {
		return magicResponse(ctx, err, build)
	}
	return generated.SetMyNameStyle200JSONResponse(nameStyleDTO(style)), nil
}

func (h *Handler) ListNameStyles(ctx context.Context, _ generated.ListNameStylesRequestObject) (generated.ListNameStylesResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	styles, err := h.magicStore.ActiveNameStyles(ctx, sessionTokenFromContext(ctx))
	if err != nil {
		return magicResponse(ctx, err, func(p generated.Problem) (generated.ListNameStylesResponseObject, bool) {
			switch p.Status {
			case http.StatusUnauthorized:
				return generated.ListNameStyles401ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
			case http.StatusForbidden:
				return generated.ListNameStyles403ApplicationProblemPlusJSONResponse(p), true
			}
			return nil, false
		})
	}
	items := make([]generated.MemberNameStyle, 0, len(styles))
	for _, style := range styles {
		items = append(items, nameStyleDTO(style))
	}
	return generated.ListNameStyles200JSONResponse{Items: items}, nil
}

func (h *Handler) GetMyMagicGames(ctx context.Context, _ generated.GetMyMagicGamesRequestObject) (generated.GetMyMagicGamesResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	overview, viewer, err := h.magicStore.GamesOverview(ctx, sessionTokenFromContext(ctx))
	if err != nil {
		return magicResponse(ctx, err, func(p generated.Problem) (generated.GetMyMagicGamesResponseObject, bool) {
			switch p.Status {
			case http.StatusUnauthorized:
				return generated.GetMyMagicGames401ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
			case http.StatusForbidden:
				return generated.GetMyMagicGames403ApplicationProblemPlusJSONResponse(p), true
			}
			return nil, false
		})
	}
	return generated.GetMyMagicGames200JSONResponse(magicGamesOverviewDTO(overview, viewer)), nil
}

func (h *Handler) PlayScratchCard(ctx context.Context, request generated.PlayScratchCardRequestObject) (generated.PlayScratchCardResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	receipt, err := h.magicStore.PlayScratch(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.Params.IdempotencyKey)
	if err != nil {
		return magicResponse(ctx, err, func(p generated.Problem) (generated.PlayScratchCardResponseObject, bool) {
			switch p.Status {
			case http.StatusBadRequest:
				return generated.PlayScratchCard400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
			case http.StatusUnauthorized:
				return generated.PlayScratchCard401ApplicationProblemPlusJSONResponse(p), true
			case http.StatusForbidden:
				return generated.PlayScratchCard403ApplicationProblemPlusJSONResponse(p), true
			case http.StatusConflict:
				return generated.PlayScratchCard409ApplicationProblemPlusJSONResponse(p), true
			}
			return nil, false
		})
	}
	return generated.PlayScratchCard201JSONResponse{
		Card: scratchCardDTO(receipt.Card), BalanceAfter: strconv.FormatInt(receipt.BalanceAfter, 10), Replayed: receipt.Replayed,
	}, nil
}

func (h *Handler) BuyLotteryTickets(ctx context.Context, request generated.BuyLotteryTicketsRequestObject) (generated.BuyLotteryTicketsResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	build := func(p generated.Problem) (generated.BuyLotteryTicketsResponseObject, bool) {
		switch p.Status {
		case http.StatusBadRequest:
			return generated.BuyLotteryTickets400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
		case http.StatusUnauthorized:
			return generated.BuyLotteryTickets401ApplicationProblemPlusJSONResponse(p), true
		case http.StatusForbidden:
			return generated.BuyLotteryTickets403ApplicationProblemPlusJSONResponse(p), true
		case http.StatusConflict:
			return generated.BuyLotteryTickets409ApplicationProblemPlusJSONResponse(p), true
		}
		return nil, false
	}
	if request.Body == nil {
		return magicResponse(ctx, magicstore.ErrInput, build)
	}
	receipt, err := h.magicStore.BuyLotteryTickets(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.Params.IdempotencyKey, request.Body.Quantity, request.Body.RoundId)
	if err != nil {
		return magicResponse(ctx, err, build)
	}
	return generated.BuyLotteryTickets201JSONResponse{
		RoundId: receipt.RoundID, RoundNumber: receipt.RoundNumber, Quantity: receipt.Quantity,
		FirstTicket: receipt.FirstTicket, LastTicket: receipt.LastTicket, TotalPrice: receipt.TotalPrice,
		BalanceAfter: strconv.FormatInt(receipt.BalanceAfter, 10), Replayed: receipt.Replayed,
	}, nil
}

func (h *Handler) PlaceSicboBet(ctx context.Context, request generated.PlaceSicboBetRequestObject) (generated.PlaceSicboBetResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	build := func(p generated.Problem) (generated.PlaceSicboBetResponseObject, bool) {
		switch p.Status {
		case http.StatusBadRequest:
			return generated.PlaceSicboBet400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
		case http.StatusUnauthorized:
			return generated.PlaceSicboBet401ApplicationProblemPlusJSONResponse(p), true
		case http.StatusForbidden:
			return generated.PlaceSicboBet403ApplicationProblemPlusJSONResponse(p), true
		case http.StatusConflict:
			return generated.PlaceSicboBet409ApplicationProblemPlusJSONResponse(p), true
		}
		return nil, false
	}
	if request.Body == nil {
		return magicResponse(ctx, magicstore.ErrInput, build)
	}
	betNumber := ""
	if request.Body.BetNumber != nil {
		betNumber = *request.Body.BetNumber
	}
	receipt, err := h.magicStore.PlaceSicboBet(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken),
		request.Params.IdempotencyKey, request.Body.RoundId, magicstore.SicboBetType(request.Body.BetType), betNumber, request.Body.Amount)
	if err != nil {
		return magicResponse(ctx, err, build)
	}
	return generated.PlaceSicboBet201JSONResponse{
		Bet: sicboBetDTO(receipt.Bet), BalanceAfter: strconv.FormatInt(receipt.BalanceAfter, 10),
		Replayed: &receipt.Replayed,
	}, nil
}

func (h *Handler) ClaimSicboRebate(ctx context.Context, request generated.ClaimSicboRebateRequestObject) (generated.ClaimSicboRebateResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	receipt, err := h.magicStore.ClaimSicboRebate(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken))
	if err != nil {
		return magicResponse(ctx, err, func(p generated.Problem) (generated.ClaimSicboRebateResponseObject, bool) {
			switch p.Status {
			case http.StatusBadRequest:
				return generated.ClaimSicboRebate400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
			case http.StatusUnauthorized:
				return generated.ClaimSicboRebate401ApplicationProblemPlusJSONResponse(p), true
			case http.StatusForbidden:
				return generated.ClaimSicboRebate403ApplicationProblemPlusJSONResponse(p), true
			case http.StatusConflict:
				return generated.ClaimSicboRebate409ApplicationProblemPlusJSONResponse(p), true
			}
			return nil, false
		})
	}
	return generated.ClaimSicboRebate201JSONResponse{
		Date: receipt.Date, Amount: strconv.FormatInt(receipt.Amount, 10),
		BalanceAfter: strconv.FormatInt(receipt.BalanceAfter, 10), Replayed: &receipt.Replayed,
	}, nil
}

func (h *Handler) AcceptMagicTask(ctx context.Context, request generated.AcceptMagicTaskRequestObject) (generated.AcceptMagicTaskResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	receipt, err := h.magicStore.AcceptMagicTask(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.TaskCode)
	if err != nil {
		return magicResponse(ctx, err, func(p generated.Problem) (generated.AcceptMagicTaskResponseObject, bool) {
			switch p.Status {
			case http.StatusBadRequest:
				return generated.AcceptMagicTask400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
			case http.StatusUnauthorized:
				return generated.AcceptMagicTask401ApplicationProblemPlusJSONResponse(p), true
			case http.StatusForbidden:
				return generated.AcceptMagicTask403ApplicationProblemPlusJSONResponse(p), true
			case http.StatusNotFound:
				return generated.AcceptMagicTask404ApplicationProblemPlusJSONResponse(p), true
			case http.StatusConflict:
				return generated.AcceptMagicTask409ApplicationProblemPlusJSONResponse(p), true
			}
			return nil, false
		})
	}
	return generated.AcceptMagicTask200JSONResponse(magicTaskReceiptDTO(receipt)), nil
}

func (h *Handler) ClaimMagicTask(ctx context.Context, request generated.ClaimMagicTaskRequestObject) (generated.ClaimMagicTaskResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	receipt, err := h.magicStore.ClaimMagicTask(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.TaskCode)
	if err != nil {
		return magicResponse(ctx, err, func(p generated.Problem) (generated.ClaimMagicTaskResponseObject, bool) {
			switch p.Status {
			case http.StatusBadRequest:
				return generated.ClaimMagicTask400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
			case http.StatusUnauthorized:
				return generated.ClaimMagicTask401ApplicationProblemPlusJSONResponse(p), true
			case http.StatusForbidden:
				return generated.ClaimMagicTask403ApplicationProblemPlusJSONResponse(p), true
			case http.StatusNotFound:
				return generated.ClaimMagicTask404ApplicationProblemPlusJSONResponse(p), true
			case http.StatusConflict:
				return generated.ClaimMagicTask409ApplicationProblemPlusJSONResponse(p), true
			}
			return nil, false
		})
	}
	return generated.ClaimMagicTask200JSONResponse(magicTaskReceiptDTO(receipt)), nil
}

func (h *Handler) CreatePvPChallenge(ctx context.Context, request generated.CreatePvPChallengeRequestObject) (generated.CreatePvPChallengeResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	build := func(p generated.Problem) (generated.CreatePvPChallengeResponseObject, bool) {
		switch p.Status {
		case http.StatusBadRequest:
			return generated.CreatePvPChallenge400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
		case http.StatusUnauthorized:
			return generated.CreatePvPChallenge401ApplicationProblemPlusJSONResponse(p), true
		case http.StatusForbidden:
			return generated.CreatePvPChallenge403ApplicationProblemPlusJSONResponse(p), true
		case http.StatusConflict:
			return generated.CreatePvPChallenge409ApplicationProblemPlusJSONResponse(p), true
		}
		return nil, false
	}
	if request.Body == nil {
		return magicResponse(ctx, magicstore.ErrInput, build)
	}
	choice, message := magicstore.RPSChoice(""), ""
	if request.Body.Choice != nil {
		choice = magicstore.RPSChoice(*request.Body.Choice)
	}
	if request.Body.Message != nil {
		message = *request.Body.Message
	}
	challenge, viewer, err := h.magicStore.CreateChallenge(
		ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.Params.IdempotencyKey,
		magicstore.PvPMode(request.Body.Mode), request.Body.Stake, choice, message,
	)
	if err != nil {
		return magicResponse(ctx, err, build)
	}
	return generated.CreatePvPChallenge201JSONResponse(pvpChallengeDTO(challenge, viewer)), nil
}

func (h *Handler) AcceptPvPChallenge(ctx context.Context, request generated.AcceptPvPChallengeRequestObject) (generated.AcceptPvPChallengeResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	choice := magicstore.RPSChoice("")
	if request.Body != nil && request.Body.Choice != nil {
		choice = magicstore.RPSChoice(*request.Body.Choice)
	}
	challenge, viewer, err := h.magicStore.AcceptChallenge(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.ChallengeId, choice)
	if err != nil {
		return magicResponse(ctx, err, func(p generated.Problem) (generated.AcceptPvPChallengeResponseObject, bool) {
			switch p.Status {
			case http.StatusBadRequest:
				return generated.AcceptPvPChallenge400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
			case http.StatusUnauthorized:
				return generated.AcceptPvPChallenge401ApplicationProblemPlusJSONResponse(p), true
			case http.StatusForbidden:
				return generated.AcceptPvPChallenge403ApplicationProblemPlusJSONResponse(p), true
			case http.StatusNotFound:
				return generated.AcceptPvPChallenge404ApplicationProblemPlusJSONResponse(p), true
			case http.StatusConflict:
				return generated.AcceptPvPChallenge409ApplicationProblemPlusJSONResponse(p), true
			}
			return nil, false
		})
	}
	return generated.AcceptPvPChallenge200JSONResponse(pvpChallengeDTO(challenge, viewer)), nil
}

func (h *Handler) CancelPvPChallenge(ctx context.Context, request generated.CancelPvPChallengeRequestObject) (generated.CancelPvPChallengeResponseObject, error) {
	if h.magicStore == nil {
		return nil, errMagicStoreUnavailable
	}
	challenge, viewer, err := h.magicStore.CancelChallenge(ctx, sessionTokenFromContext(ctx), string(request.Params.XCSRFToken), request.ChallengeId)
	if err != nil {
		return magicResponse(ctx, err, func(p generated.Problem) (generated.CancelPvPChallengeResponseObject, bool) {
			switch p.Status {
			case http.StatusUnauthorized:
				return generated.CancelPvPChallenge401ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(p)}, true
			case http.StatusForbidden:
				return generated.CancelPvPChallenge403ApplicationProblemPlusJSONResponse(p), true
			case http.StatusNotFound:
				return generated.CancelPvPChallenge404ApplicationProblemPlusJSONResponse(p), true
			case http.StatusConflict:
				return generated.CancelPvPChallenge409ApplicationProblemPlusJSONResponse(p), true
			}
			return nil, false
		})
	}
	return generated.CancelPvPChallenge200JSONResponse(pvpChallengeDTO(challenge, viewer)), nil
}

func (h *Handler) GetMagicStoreSettings(ctx context.Context, _ generated.GetMagicStoreSettingsRequestObject) (generated.GetMagicStoreSettingsResponseObject, error) {
	if h.magicStoreAdministration == nil {
		return nil, errMagicStoreUnavailable
	}
	session, problem, err := h.authenticateStaffRead(ctx)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		if problem.Status == http.StatusUnauthorized {
			return generated.GetMagicStoreSettings401ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(*problem)}, nil
		}
		return generated.GetMagicStoreSettings403ApplicationProblemPlusJSONResponse(*problem), nil
	}
	overview, err := h.magicStoreAdministration.Overview(ctx, staffActor(session))
	if errors.Is(err, authz.ErrForbidden) {
		problem := newProblemFromContext(ctx, http.StatusForbidden, "magic_store_manage_read_denied", "无法查看魔力商店配置", "当前后台身份没有 economy.magicstore.manage.read 权限。")
		return generated.GetMagicStoreSettings403ApplicationProblemPlusJSONResponse(problem), nil
	}
	if err != nil {
		return nil, err
	}
	return generated.GetMagicStoreSettings200JSONResponse(magicStoreAdminOverviewDTO(overview)), nil
}

func (h *Handler) UpdateMagicStoreSettings(ctx context.Context, request generated.UpdateMagicStoreSettingsRequestObject) (generated.UpdateMagicStoreSettingsResponseObject, error) {
	if h.magicStoreAdministration == nil {
		return nil, errMagicStoreUnavailable
	}
	inputProblem := func() generated.UpdateMagicStoreSettingsResponseObject {
		problem := newProblemFromContext(ctx, http.StatusBadRequest, "invalid_magic_store_settings", "配置无效", "请检查价格、数量范围、奖品赔率（刮刮乐期望返还不能超过票价）和修改原因。")
		return generated.UpdateMagicStoreSettings400ApplicationProblemPlusJSONResponse{ProblemResponseApplicationProblemPlusJSONResponse: problemEnvelope(problem)}
	}
	if request.Body == nil {
		return inputProblem(), nil
	}
	session, problem, err := h.authenticateStaffWrite(ctx, request.Params.XCSRFToken)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		if problem.Status == http.StatusUnauthorized {
			return generated.UpdateMagicStoreSettings401ApplicationProblemPlusJSONResponse(*problem), nil
		}
		return generated.UpdateMagicStoreSettings403ApplicationProblemPlusJSONResponse(*problem), nil
	}
	settings, err := magicStoreSettingsInput(request.Body.Settings)
	if err != nil {
		return inputProblem(), nil
	}
	overview, err := h.magicStoreAdministration.UpdateSettings(ctx, staffActor(session), settings, request.Body.ExpectedVersion, request.Body.Reason)
	switch {
	case errors.Is(err, magicstore.ErrInput):
		return inputProblem(), nil
	case errors.Is(err, authz.ErrForbidden):
		problem := newProblemFromContext(ctx, http.StatusForbidden, "magic_store_update_denied", "没有权限修改魔力商店", "保存设置需要魔力商店修改权限，变更骰宝头衔勋章还需要勋章授予权限。")
		return generated.UpdateMagicStoreSettings403ApplicationProblemPlusJSONResponse(problem), nil
	case errors.Is(err, magicstore.ErrSettingsConflict):
		problem := newProblemFromContext(ctx, http.StatusConflict, "magic_store_settings_conflict", "配置已经变化", "当前编辑基于旧版本，请重新载入后再提交。")
		return generated.UpdateMagicStoreSettings409ApplicationProblemPlusJSONResponse(problem), nil
	case err != nil:
		return nil, err
	}
	return generated.UpdateMagicStoreSettings200JSONResponse(magicStoreAdminOverviewDTO(overview)), nil
}

// The generated settings type mirrors magicstore.Settings field for field
// through identical JSON names, so a JSON round trip is the exact mapping.
func magicStoreSettingsDTO(settings magicstore.Settings) generated.MagicStoreSettings {
	var result generated.MagicStoreSettings
	encoded, _ := json.Marshal(settings)
	_ = json.Unmarshal(encoded, &result)
	return result
}

func magicStoreSettingsInput(settings generated.MagicStoreSettings) (magicstore.Settings, error) {
	encoded, err := json.Marshal(settings)
	if err != nil {
		return magicstore.Settings{}, err
	}
	return magicstore.DecodeSettings(encoded)
}

func nameStyleDTO(style magicstore.NameStyle) generated.MemberNameStyle {
	return generated.MemberNameStyle{
		UserId: style.UserID, Username: style.Username, Tier: generated.NameStyleTier(style.Tier),
		StyleKey: style.StyleKey, ExpiresAt: style.ExpiresAt,
	}
}

func magicShopOrderDTO(order magicstore.Order) generated.MagicShopOrder {
	return generated.MagicShopOrder{
		Id: order.ID, ItemKey: generated.MagicShopItemKey(order.ItemKey), Quantity: order.Quantity,
		UnitPrice: order.UnitPrice, TotalPrice: order.TotalPrice, StyleKey: order.StyleKey,
		EffectUntil: order.EffectUntil, PurchasedAt: order.PurchasedAt, UploadGib: order.UploadGiB,
	}
}

func magicShopOverviewDTO(overview magicstore.ShopOverview) generated.MagicShopOverview {
	options := magicstore.NameStyleOptions()
	result := generated.MagicShopOverview{
		Settings: magicStoreSettingsDTO(overview.Settings), SettingsVersion: overview.SettingsVersion,
		MagicBalance:                       strconv.FormatInt(overview.MagicBalance, 10),
		InvitesPurchasedThisMonth:          overview.InvitesPurchasedThisMonth,
		TemporaryInvitesPurchasedThisMonth: overview.TemporaryPurchasedMonth,
		UploadCreditsPurchasedThisMonth:    overview.UploadCreditsPurchasedThisMonth,
		RemainingInvites:                   overview.RemainingInvites,
		TemporaryInvites:                   overview.TemporaryInvites,
		TemporaryInviteNextExpiry:          overview.TemporaryInviteNextExpiry,
		Vip: generated.MagicShopVIPStatus{
			Active: overview.VIP.Active, Permanent: overview.VIP.Permanent, Until: overview.VIP.Until,
		},
		MakeupCards:      overview.MakeupCards,
		NameStyleOptions: make([]generated.NameStyleOption, 0, len(options)),
		RecentOrders:     make([]generated.MagicShopOrder, 0, len(overview.RecentOrders)),
	}
	if overview.InviteBlocker != "" {
		blocker := overview.InviteBlocker
		result.InviteBlocker = &blocker
	}
	if overview.NameStyle != nil {
		style := nameStyleDTO(*overview.NameStyle)
		result.NameStyle = &style
	}
	for _, option := range options {
		result.NameStyleOptions = append(result.NameStyleOptions, generated.NameStyleOption{Key: option.Key, Tier: generated.NameStyleTier(option.Tier)})
	}
	for _, order := range overview.RecentOrders {
		result.RecentOrders = append(result.RecentOrders, magicShopOrderDTO(order))
	}
	return result
}

func scratchCardDTO(card magicstore.ScratchCard) generated.ScratchCard {
	result := generated.ScratchCard{
		Id: card.ID, Price: card.Price, Prize: card.Prize, PrizeIndex: card.PrizeIndex,
		PrizeLabel: card.PrizeLabel, PurchasedAt: card.PurchasedAt, RewardDays: card.RewardDays, RewardUntil: card.RewardUntil,
	}
	if card.RewardKind != "" {
		kind := generated.ScratchRewardKind(card.RewardKind)
		result.RewardKind = &kind
	}
	return result
}

func lotteryRoundDTO(round magicstore.LotteryRound) generated.LotteryRound {
	tiers := make([]generated.LotteryTier, 0, len(round.Tiers))
	for _, tier := range round.Tiers {
		tiers = append(tiers, generated.LotteryTier{Label: tier.Label, Winners: tier.Winners, ShareBps: tier.ShareBPS})
	}
	var prizes []int64
	if round.Status == "drawn" {
		allocation := magicstore.AllocatePrizes(round.CarriedIn, round.SalesTotal, round.BurnBPS, round.Tiers, round.TicketsSold)
		prizes = make([]int64, 0, len(allocation.Tiers))
		for _, tier := range allocation.Tiers {
			prizes = append(prizes, tier.PrizeEach)
		}
	} else {
		prizes = magicstore.EstimatedPrizes(round.CarriedIn, round.SalesTotal, round.BurnBPS, round.Tiers)
	}
	ranges := make([][]int, 0, len(round.MyTicketRanges))
	for _, span := range round.MyTicketRanges {
		ranges = append(ranges, []int{span[0], span[1]})
	}
	winners := make([]generated.LotteryWinner, 0, len(round.Winners))
	for _, winner := range round.Winners {
		winners = append(winners, generated.LotteryWinner{
			DrawRank: winner.DrawRank, TierIndex: winner.TierIndex, TierLabel: winner.TierLabel,
			TicketNumber: winner.TicketNumber, Username: winner.Username, Prize: winner.Prize,
		})
	}
	result := generated.LotteryRound{
		Id: round.ID, RoundNumber: round.RoundNumber, Status: generated.LotteryRoundStatus(round.Status),
		TicketPrice: round.TicketPrice, MaximumTicketsPerMember: round.MaximumTicketsPerMember,
		BurnBps: round.BurnBPS, Tiers: tiers, OpensAt: round.OpensAt, DrawAt: round.DrawAt,
		SeedSha256: hex.EncodeToString(round.SeedSHA256[:]), CarriedIn: round.CarriedIn,
		TicketsSold: round.TicketsSold, SalesTotal: round.SalesTotal, Burned: round.Burned,
		PaidOut: round.PaidOut, CarriedOut: round.CarriedOut, DrawnAt: round.DrawnAt,
		EstimatedPrizes: prizes, MyTickets: round.MyTickets, MyTicketRanges: ranges,
		MyPrize: round.MyPrize, Winners: winners,
	}
	if len(round.Seed) > 0 {
		seed := hex.EncodeToString(round.Seed)
		result.Seed = &seed
	}
	return result
}

func pvpChallengeDTO(challenge magicstore.PvPChallenge, viewer uuid.UUID) generated.PvPChallenge {
	result := generated.PvPChallenge{
		Id: challenge.ID, Mode: generated.PvPMode(challenge.Mode), Status: generated.PvPChallengeStatus(challenge.Status),
		CreatorId: challenge.CreatorID, CreatorUsername: challenge.CreatorUsername, Stake: challenge.Stake,
		FeeBps: challenge.FeeBPS, Message: challenge.Message, OpponentId: challenge.OpponentID,
		OpponentUsername: challenge.OpponentUsername, CreatorRoll: challenge.CreatorRoll,
		OpponentRoll: challenge.OpponentRoll, WinnerId: challenge.WinnerID, Fee: challenge.Fee,
		ExpiresAt: challenge.ExpiresAt, CreatedAt: challenge.CreatedAt, ClosedAt: challenge.ClosedAt,
		ViewerIsCreator: viewer == challenge.CreatorID,
	}
	// An open rock-paper-scissors challenge must not leak the creator's hand.
	if challenge.CreatorChoice != nil && (result.ViewerIsCreator || challenge.Status != magicstore.PvPOpen) {
		choice := generated.PvPChallengeCreatorChoice(*challenge.CreatorChoice)
		result.CreatorChoice = &choice
	}
	if challenge.OpponentChoice != nil {
		choice := generated.PvPChallengeOpponentChoice(*challenge.OpponentChoice)
		result.OpponentChoice = &choice
	}
	return result
}

func pvpChallengeListDTO(challenges []magicstore.PvPChallenge, viewer uuid.UUID) []generated.PvPChallenge {
	result := make([]generated.PvPChallenge, 0, len(challenges))
	for _, challenge := range challenges {
		result = append(result, pvpChallengeDTO(challenge, viewer))
	}
	return result
}

func magicGamesOverviewDTO(overview magicstore.GamesOverview, viewer uuid.UUID) generated.MagicGamesOverview {
	result := generated.MagicGamesOverview{
		Settings: magicStoreSettingsDTO(overview.Settings), SettingsVersion: overview.SettingsVersion,
		MagicBalance:             strconv.FormatInt(overview.MagicBalance, 10),
		ScratchUsedToday:         overview.ScratchUsedToday,
		ScratchExpectedReturnBps: magicstore.ScratchExpectedReturnBPS(overview.Settings.Scratch),
		ScratchStock:             overview.ScratchStock,
		ScratchStockCap:          magicstore.ScratchStockCap,
		ScratchTotalSpent:        strconv.FormatInt(overview.ScratchTotalSpent, 10),
		ScratchWinners:           make([]generated.ScratchWinner, 0, len(overview.ScratchWinners)),
		RecentScratchCards:       make([]generated.ScratchCard, 0, len(overview.RecentScratchCards)),
		OpenChallenges:           pvpChallengeListDTO(overview.OpenChallenges, viewer),
		MyChallenges:             pvpChallengeListDTO(overview.MyChallenges, viewer),
		RecentSettled:            pvpChallengeListDTO(overview.RecentSettled, viewer),
	}
	for _, pack := range magicstore.ScratchPackOptions() {
		result.ScratchPackOptions = append(result.ScratchPackOptions, generated.ScratchPackOption{
			Quantity: generated.ScratchPackOptionQuantity(pack.Quantity), Gifted: pack.Gifted,
		})
	}
	for _, winner := range overview.ScratchWinners {
		result.ScratchWinners = append(result.ScratchWinners, generated.ScratchWinner{Username: winner.Username,
			PrizeLabel: winner.PrizeLabel, RewardKind: generated.ScratchRewardKind(winner.RewardKind), DrawnAt: winner.DrawnAt})
	}
	if overview.ScratchNextPool != nil {
		pool := magicStoreSettingsDTO(magicstore.Settings{Scratch: *overview.ScratchNextPool}).Scratch
		result.ScratchNextPool = &pool
	}
	for _, card := range overview.RecentScratchCards {
		result.RecentScratchCards = append(result.RecentScratchCards, scratchCardDTO(card))
	}
	if overview.CurrentRound != nil {
		round := lotteryRoundDTO(*overview.CurrentRound)
		result.CurrentRound = &round
	}
	if overview.PreviousRound != nil {
		round := lotteryRoundDTO(*overview.PreviousRound)
		result.PreviousRound = &round
	}
	if overview.SicboCurrentRound != nil {
		round := sicboRoundDTO(*overview.SicboCurrentRound)
		result.SicboCurrentRound = &round
	}
	recentRounds := make([]generated.SicboRound, 0, len(overview.SicboRecentRounds))
	for _, round := range overview.SicboRecentRounds {
		recentRounds = append(recentRounds, sicboRoundDTO(round))
	}
	result.SicboRecentRounds = &recentRounds
	recentBets := make([]generated.SicboBet, 0, len(overview.SicboRecentBets))
	for _, bet := range overview.SicboRecentBets {
		recentBets = append(recentBets, sicboBetDTO(bet))
	}
	result.SicboRecentBets = &recentBets
	result.SicboRebate = sicboRebateDTO(overview.SicboRebate)
	tasks := make([]generated.MagicTask, 0, len(overview.MagicTasks))
	for _, task := range overview.MagicTasks {
		tasks = append(tasks, magicTaskDTO(task))
	}
	result.MagicTasks = tasks
	result.SicboStats = sicboStatsDTO(overview.SicboStats)
	result.SicboTodayBets = overview.SicboTodayBets
	result.SicboHonor = &generated.SicboHonor{
		GodMonth:        overview.SicboHonor.GodMonth,
		KingMonth:       overview.SicboHonor.KingMonth,
		BigCharityMonth: overview.SicboHonor.BigCharityMonth,
		CharityMonth:    overview.SicboHonor.CharityMonth,
	}
	result.SicboLeaderboards = sicboLeaderboardsDTO(overview.SicboLeaderboards)
	result.SicboRanks = sicboRanksDTO(overview.SicboRanks)
	playerMedals := make([]generated.PlayerMedalEntry, 0, len(overview.PlayerMedals))
	for _, entry := range overview.PlayerMedals {
		medals := make([]generated.PlayerMedal, 0, len(entry.Medals))
		for _, medal := range entry.Medals {
			medals = append(medals, generated.PlayerMedal{Name: medal.Name, ImagePath: medal.ImagePath})
		}
		playerMedals = append(playerMedals, generated.PlayerMedalEntry{Username: entry.Username, Medals: medals})
	}
	result.PlayerMedals = playerMedals
	return result
}

func sicboStatBucketDTO(bucket magicstore.SicboStatBucket) generated.SicboStatBucket {
	return generated.SicboStatBucket{
		Bets:   bucket.Bets,
		Wins:   bucket.Wins,
		Losses: bucket.Losses,
		NetPnl: generated.SignedIntegerText(strconv.FormatInt(bucket.NetPnL, 10)),
	}
}

func sicboStatsDTO(stats magicstore.SicboStats) generated.SicboStats {
	return generated.SicboStats{
		Today: sicboStatBucketDTO(stats.Today),
		Month: sicboStatBucketDTO(stats.Month),
		Total: sicboStatBucketDTO(stats.Total),
	}
}

func sicboLeaderboardRowsDTO(rows []magicstore.SicboLeaderboardEntry) []generated.SicboLeaderboardEntry {
	out := make([]generated.SicboLeaderboardEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, generated.SicboLeaderboardEntry{
			Username:  row.Username,
			NetPnl:    generated.SignedIntegerText(strconv.FormatInt(row.NetPnL, 10)),
			Bets:      row.Bets,
			TitleDays: row.TitleDays,
		})
	}
	return out
}

func sicboLeaderboardsDTO(lb magicstore.SicboLeaderboards) generated.SicboLeaderboards {
	return generated.SicboLeaderboards{
		MonthGod:         sicboLeaderboardRowsDTO(lb.MonthGod),
		TodayGod:         sicboLeaderboardRowsDTO(lb.TodayGod),
		MonthCharity:     sicboLeaderboardRowsDTO(lb.MonthCharity),
		TodayCharity:     sicboLeaderboardRowsDTO(lb.TodayCharity),
		PrevMonthGod:     sicboLeaderboardRowsDTO(lb.PrevMonthGod),
		PrevMonthCharity: sicboLeaderboardRowsDTO(lb.PrevMonthCharity),
	}
}

func sicboRankRowsDTO(rows []magicstore.SicboRankEntry) []generated.SicboRankEntry {
	out := make([]generated.SicboRankEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, generated.SicboRankEntry{
			Username:  row.Username,
			NetPnl:    generated.SignedIntegerText(strconv.FormatInt(row.NetPnL, 10)),
			TotalBet:  generated.SignedIntegerText(strconv.FormatInt(row.TotalBet, 10)),
			Rounds:    row.Rounds,
			WinRounds: row.WinRounds,
			Bets:      row.Bets,
		})
	}
	return out
}

func sicboRankPeriodDTO(p magicstore.SicboRankPeriod) generated.SicboRankPeriod {
	return generated.SicboRankPeriod{
		Winners: sicboRankRowsDTO(p.Winners),
		Losers:  sicboRankRowsDTO(p.Losers),
	}
}

func sicboRanksDTO(r magicstore.SicboRanks) generated.SicboRanks {
	return generated.SicboRanks{
		Day:   sicboRankPeriodDTO(r.Day),
		Week:  sicboRankPeriodDTO(r.Week),
		Month: sicboRankPeriodDTO(r.Month),
	}
}

func sicboRebateDTO(rebate magicstore.SicboRebateStatus) generated.SicboRebate {
	result := generated.SicboRebate{
		Date: rebate.Date, Eligible: rebate.Eligible, Loss: generated.SignedIntegerText(strconv.FormatInt(rebate.Loss, 10)),
		RateBps: rebate.RateBPS, Amount: generated.SignedIntegerText(strconv.FormatInt(rebate.Amount, 10)),
		Claimed: rebate.Claimed,
	}
	if rebate.Claimed {
		value := generated.SignedIntegerText(strconv.FormatInt(rebate.ClaimedAmount, 10))
		result.ClaimedAmount = &value
	}
	return result
}

func magicTaskDTO(task magicstore.MagicTaskProgress) generated.MagicTask {
	return generated.MagicTask{
		Code: task.Code, Icon: task.Icon, Title: task.Title, Description: task.Description,
		Metric: generated.MagicTaskMetric(task.Metric), Target: task.Target, Progress: task.Progress,
		Reward: task.Reward, State: generated.MagicTaskState(task.State),
		Cycle: generated.MagicTaskCycle(task.Cycle),
	}
}

func magicTaskReceiptDTO(receipt magicstore.MagicTaskReceipt) generated.MagicTaskReceipt {
	replayed := receipt.Replayed
	return generated.MagicTaskReceipt{
		Code: receipt.Code, State: generated.MagicTaskState(receipt.State), Progress: receipt.Progress,
		Target: receipt.Target, Reward: receipt.Reward,
		BalanceAfter: generated.SignedIntegerText(strconv.FormatInt(receipt.BalanceAfter, 10)),
		Replayed:     &replayed,
	}
}

func sicboOddsDTO(odds magicstore.SicboOdds) generated.SicboOddsSettings {
	return generated.SicboOddsSettings{
		BigSmallBps: odds.BigSmallBPS, TripleAnyBps: odds.TripleAnyBPS,
		StraightAnyBps: odds.StraightAnyBPS, NumberTripleBps: odds.NumberTripleBPS,
		NumberStraightBps: odds.NumberStraightBPS, NumberOtherBps: odds.NumberOtherBPS,
	}
}

func sicboBetDTO(bet magicstore.SicboBet) generated.SicboBet {
	result := generated.SicboBet{
		Id: bet.ID, RoundId: bet.RoundID, RoundNumber: bet.RoundNumber,
		UserId: bet.UserID, Username: bet.Username, BetType: generated.SicboBetType(bet.BetType),
		Amount: strconv.FormatInt(bet.Amount, 10), OddsBps: bet.OddsBPS, PlacedAt: bet.PlacedAt,
	}
	if bet.BetNumber != "" {
		result.BetNumber = &bet.BetNumber
	}
	if bet.Payout != nil {
		value := strconv.FormatInt(*bet.Payout, 10)
		result.Payout = &value
	}
	result.IsWin = bet.IsWin
	return result
}

func sicboRoundDTO(round magicstore.SicboRound) generated.SicboRound {
	result := generated.SicboRound{
		Id: round.ID, RoundNumber: round.RoundNumber, Status: generated.SicboRoundStatus(round.Status),
		SeedSha256: hex.EncodeToString(round.SeedSHA256[:]), Odds: sicboOddsDTO(round.Odds),
		OpensAt: round.OpensAt, LockAt: round.LockAt, DrawAt: round.DrawAt,
		TotalStake:  strconv.FormatInt(round.TotalStake, 10),
		TotalPayout: strconv.FormatInt(round.TotalPayout, 10), BetCount: round.BetCount,
	}
	if round.Status == "drawn" && len(round.Seed) > 0 {
		seed := hex.EncodeToString(round.Seed)
		result.Seed = &seed
	}
	if round.Dice != nil {
		dice := []int{round.Dice[0], round.Dice[1], round.Dice[2]}
		result.Dice = &dice
	}
	if round.Analysis != nil {
		bigSmall := generated.SicboRoundBigSmall(round.Analysis.BigSmall)
		result.BigSmall = &bigSmall
		isStraight := round.Analysis.IsStraight
		result.IsStraight = &isStraight
	}
	result.DrawnAt = round.DrawnAt
	if len(round.Bets) > 0 {
		bets := make([]generated.SicboBet, 0, len(round.Bets))
		for _, bet := range round.Bets {
			bets = append(bets, sicboBetDTO(bet))
		}
		result.Bets = &bets
	}
	if round.MyBet != nil {
		bet := sicboBetDTO(*round.MyBet)
		result.MyBet = &bet
	}
	return result
}

func magicStoreAdminOverviewDTO(overview magicstore.AdminOverview) generated.MagicStoreAdminOverview {
	result := generated.MagicStoreAdminOverview{
		Settings: magicStoreSettingsDTO(overview.Settings), Version: overview.Version, UpdatedAt: overview.UpdatedAt,
		ScratchExpectedReturnBps: magicstore.ScratchExpectedReturnBPS(overview.Settings.Scratch),
		Revisions:                make([]generated.MagicStoreSettingsRevision, 0, len(overview.Revisions)),
	}
	result.Accounts.ShopSink = strconv.FormatInt(overview.Accounts.ShopSink, 10)
	result.Accounts.GameHouse = strconv.FormatInt(overview.Accounts.GameHouse, 10)
	result.Accounts.LotteryPool = strconv.FormatInt(overview.Accounts.LotteryPool, 10)
	result.Accounts.PvpEscrow = strconv.FormatInt(overview.Accounts.PvPEscrow, 10)
	for _, revision := range overview.Revisions {
		result.Revisions = append(result.Revisions, generated.MagicStoreSettingsRevision{
			Version: revision.Version, Reason: revision.Reason, ActorUsername: revision.ActorUsername, OccurredAt: revision.OccurredAt,
		})
	}
	return result
}
