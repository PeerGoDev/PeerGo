package httpapi

import (
	"context"
	"encoding/hex"
	"testing"
	"time"

	"github.com/google/uuid"

	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/economy/magicstore"
)

type sicboMemberStub struct {
	MagicStoreService
	bet func(string, string, uuid.UUID, uuid.UUID, magicstore.SicboBetType, string, int64) (magicstore.SicboReceipt, error)
}

func (s sicboMemberStub) PlaceSicboBet(_ context.Context, session, csrf string, key, round uuid.UUID, kind magicstore.SicboBetType, number string, amount int64) (magicstore.SicboReceipt, error) {
	return s.bet(session, csrf, key, round, kind, number, amount)
}

func (sicboMemberStub) AcceptMagicTask(context.Context, string, string, string) (magicstore.MagicTaskReceipt, error) {
	return magicstore.MagicTaskReceipt{}, magicstore.ErrGameDisabled
}

func TestSicboBetRequestAndReplay(t *testing.T) {
	ctx := context.WithValue(t.Context(), webSessionTokenContextKey{}, "session")
	key, round := uuid.New(), uuid.New()
	number := "123"
	req := generated.PlaceSicboBetRequestObject{
		Params: generated.PlaceSicboBetParams{IdempotencyKey: key, XCSRFToken: "csrf"},
		Body:   &generated.PlaceSicboBetRequest{RoundId: round, BetType: "number", BetNumber: &number, Amount: 42},
	}
	var betErr error
	h := (&Handler{}).WithMagicStore(sicboMemberStub{
		bet: func(session, csrf string, gotKey, gotRound uuid.UUID, kind magicstore.SicboBetType, gotNumber string, amount int64) (magicstore.SicboReceipt, error) {
			if session != "session" || csrf != "csrf" || gotKey != key || gotRound != round ||
				kind != magicstore.SicboNumber || gotNumber != number || amount != 42 {
				t.Fatal("wrong session, CSRF, idempotency key, round or bet forwarded")
			}
			return magicstore.SicboReceipt{
				Bet:          magicstore.SicboBet{RoundID: round, BetType: kind, BetNumber: number, Amount: amount},
				BalanceAfter: 9007199254740993, Replayed: true,
			}, betErr
		},
	}, nil)
	resp, err := h.PlaceSicboBet(ctx, req)
	got, ok := resp.(generated.PlaceSicboBet201JSONResponse)
	if err != nil || !ok || got.Bet.RoundId != round || got.Bet.Amount != "42" ||
		got.BalanceAfter != "9007199254740993" || got.Replayed == nil || !*got.Replayed {
		t.Fatalf("unexpected receipt: %#v, %v", resp, err)
	}
	for cause, code := range map[error]string{
		magicstore.ErrSicboClosed:        "sicbo_closed",
		magicstore.ErrSicboBetLimit:      "sicbo_bet_limit",
		magicstore.ErrSicboDailyBetLimit: "sicbo_daily_bet_limit",
		magicstore.ErrGameDisabled:       "magic_game_disabled",
	} {
		betErr = cause
		resp, err := h.PlaceSicboBet(ctx, req)
		problem, ok := resp.(generated.PlaceSicboBet409ApplicationProblemPlusJSONResponse)
		if err != nil || !ok || problem.Code != code {
			t.Fatalf("error %v returned %#v, %v", cause, resp, err)
		}
	}
	task, err := h.AcceptMagicTask(ctx, generated.AcceptMagicTaskRequestObject{TaskCode: "first-bet"})
	if _, ok := task.(generated.AcceptMagicTask409ApplicationProblemPlusJSONResponse); err != nil || !ok {
		t.Fatalf("closed task returned %#v, %v", task, err)
	}
}

func TestSicboRoundRevealsSeedOnlyAfterDraw(t *testing.T) {
	round := magicstore.SicboRound{
		Status: "open", Seed: []byte{1, 2, 3}, LockAt: time.Unix(1234, 0),
		Odds: magicstore.SicboOdds{BigSmallBPS: 18600},
	}
	open := sicboRoundDTO(round)
	if open.Seed != nil || !open.LockAt.Equal(round.LockAt) || open.Odds.BigSmallBps != 18600 {
		t.Fatalf("unexpected open round: %#v", open)
	}
	round.Status = "drawn"
	drawn := sicboRoundDTO(round)
	if drawn.Seed == nil || *drawn.Seed != hex.EncodeToString(round.Seed) {
		t.Fatal("draw is missing the seed")
	}
}

func TestSicboSettingsDTO(t *testing.T) {
	settings := magicstore.Settings{
		Sicbo: magicstore.SicboGame{
			Enabled: true, RoundSeconds: 90, LockSeconds: 6, MinimumBet: 10, MaximumBet: 99,
			DailyBetLimit: 17, RebateBPS: 750, RebateWorkgroupOnly: true,
			TitleMedals: magicstore.SicboTitleMedals{MonthlyCharity: 33},
			Odds:        magicstore.SicboOdds{NumberStraightBPS: 45600},
		},
		Tasks: []magicstore.TaskDefinition{},
	}
	dto := magicStoreSettingsDTO(settings)
	s := dto.Sicbo
	if !s.Enabled || s.RoundSeconds != 90 || s.LockSeconds != 6 || s.MinimumBet != 10 || s.MaximumBet != 99 ||
		s.DailyBetLimit != 17 || s.RebateBps != 750 || !s.RebateWorkgroupOnly || s.TitleMedals.MonthlyCharity != 33 ||
		s.Odds.NumberStraightBps != 45600 || dto.Tasks == nil || len(*dto.Tasks) != 0 {
		t.Fatalf("custom settings lost in API: %#v, tasks=%v", s, dto.Tasks)
	}
}
