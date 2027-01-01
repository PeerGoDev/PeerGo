package magicstore

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

var testSicboOdds = SicboOdds{
	BigSmallBPS: 19500, TripleAnyBPS: 50000, StraightAnyBPS: 40000,
	NumberTripleBPS: 100000, NumberStraightBPS: 70000, NumberOtherBPS: 60000,
}

func TestAnalyzeSicbo(t *testing.T) {
	cases := []struct {
		dice     SicboDice
		triple   bool
		straight bool
		bigSmall string
	}{
		{SicboDice{2, 2, 2}, true, false, "triple"},
		{SicboDice{1, 2, 3}, false, true, "small"},
		{SicboDice{4, 5, 6}, false, true, "big"},
		{SicboDice{6, 5, 4}, false, true, "big"},
		{SicboDice{1, 1, 2}, false, false, "small"},
		{SicboDice{3, 4, 6}, false, false, "big"},
		{SicboDice{2, 4, 5}, false, false, "big"},
		{SicboDice{1, 2, 6}, false, false, "small"},
	}
	for _, c := range cases {
		got := AnalyzeSicbo(c.dice)
		if got.IsTriple != c.triple || got.IsStraight != c.straight || got.BigSmall != c.bigSmall {
			t.Errorf("AnalyzeSicbo(%v) = %+v, want triple=%v straight=%v bigSmall=%s",
				c.dice, got, c.triple, c.straight, c.bigSmall)
		}
	}
}

func TestSicboMultiplier(t *testing.T) {
	triple := AnalyzeSicbo(SicboDice{3, 3, 3})
	straight := AnalyzeSicbo(SicboDice{2, 3, 4}) // small straight
	other := AnalyzeSicbo(SicboDice{2, 4, 5})    // sum 11, big, not straight

	cases := []struct {
		name string
		bt   SicboBetType
		num  string
		an   SicboAnalysis
		want int64
	}{
		{"big wins", SicboBig, "", AnalyzeSicbo(SicboDice{4, 5, 6}), 19500},
		{"big loses on small", SicboBig, "", straight, 0},
		{"big killed by triple", SicboBig, "", triple, 0},
		{"small wins", SicboSmall, "", straight, 19500},
		{"small killed by triple", SicboSmall, "", triple, 0},
		{"triple wins", SicboTriple, "", triple, 50000},
		{"triple loses", SicboTriple, "", other, 0},
		{"straight wins", SicboStraight, "", straight, 40000},
		{"straight loses", SicboStraight, "", other, 0},
		{"number triple", SicboNumber, "333", triple, 100000},
		{"number straight unordered", SicboNumber, "432", straight, 70000},
		{"number other", SicboNumber, "245", other, 60000},
		{"number mismatch", SicboNumber, "246", other, 0},
		{"number invalid", SicboNumber, "999", other, 0},
	}
	for _, c := range cases {
		if got := SicboMultiplier(c.bt, c.num, c.an, testSicboOdds); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestDrawSicboDiceDeterministic(t *testing.T) {
	seed := []byte("0123456789abcdef0123456789abcdef")
	roundID := uuid.MustParse("6b0f8f51-3c1e-4a8a-9a52-6f1d2a4b9c12")
	a := DrawSicboDice(seed, roundID)
	b := DrawSicboDice(seed, roundID)
	if a != b {
		t.Errorf("same seed/round produced different dice: %v vs %v", a, b)
	}
	for _, die := range a {
		if die < 1 || die > 6 {
			t.Errorf("die out of range: %d", die)
		}
	}
}

func TestDrawSicboDiceDifferentRounds(t *testing.T) {
	seed := []byte("0123456789abcdef0123456789abcdef")
	a := DrawSicboDice(seed, uuid.MustParse("6b0f8f51-3c1e-4a8a-9a52-6f1d2a4b9c12"))
	b := DrawSicboDice(seed, uuid.MustParse("6b0f8f51-3c1e-4a8a-9a52-6f1d2a4b9c13"))
	if a == b {
		t.Errorf("different rounds produced identical dice: %v", a)
	}
}

func TestSicboNumberOddsSnapshot(t *testing.T) {
	for pick, want := range map[string]int64{"333": 100000, "321": 70000, "245": 60000, "712": 0} {
		if got := sicboOddsFor(SicboNumber, pick, testSicboOdds); got != want {
			t.Errorf("odds for %s = %d, want %d", pick, got, want)
		}
	}
}

func TestSicboSettings(t *testing.T) {
	s := seededSettings(t)
	if s.Sicbo != defaultSicboGame() || s.Sicbo.MaximumBet != 1_000_000 || s.Sicbo.RebateBPS != 3000 || !s.Sicbo.RebateWorkgroupOnly {
		t.Fatalf("legacy settings defaults = %+v", s.Sicbo)
	}
	s.Sicbo.Enabled = false
	s.Sicbo.LockSeconds, s.Sicbo.RebateBPS = 0, 0
	s.Sicbo.RebateWorkgroupOnly = false
	s.Tasks = []TaskDefinition{}
	s.Sicbo.TitleMedals = SicboTitleMedals{DailyGod: 101, MonthlyCharity: 207}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeSettings(raw)
	if err != nil || got.Sicbo != s.Sicbo || len(got.Tasks) != 0 {
		t.Fatalf("saved settings changed on read: %+v, %v", got, err)
	}
	for name, mutate := range map[string]func(*Settings){
		"zero period":      func(s *Settings) { s.Sicbo.RoundSeconds = 0 },
		"short period":     func(s *Settings) { s.Sicbo.RoundSeconds = 19 },
		"invalid lock":     func(s *Settings) { s.Sicbo.LockSeconds = s.Sicbo.RoundSeconds - 4 },
		"invalid stake":    func(s *Settings) { s.Sicbo.MinimumBet = s.Sicbo.MaximumBet + 1 },
		"maximum stake":    func(s *Settings) { s.Sicbo.MaximumBet = 1_000_001 },
		"zero daily limit": func(s *Settings) { s.Sicbo.DailyBetLimit = 0 },
		"excess rebate":    func(s *Settings) { s.Sicbo.RebateBPS = 10001 },
		"negative rebate":  func(s *Settings) { s.Sicbo.RebateBPS = -1 },
		"excess odds":      func(s *Settings) { s.Sicbo.Odds.NumberOtherBPS = 100001 },
		"duplicate medal":  func(s *Settings) { s.Sicbo.TitleMedals = SicboTitleMedals{DailyGod: 1, MonthlyGod: 1} },
		"invalid medal":    func(s *Settings) { s.Sicbo.TitleMedals.MonthlyGod = -1 },
		"duplicate task":   func(s *Settings) { s.Tasks[0].Code = s.Tasks[1].Code },
		"unknown metric":   func(s *Settings) { s.Tasks[0].Metric = "unknown" },
		"unknown cycle":    func(s *Settings) { s.Tasks[0].Cycle = "weekly" },
		"oversize reward":  func(s *Settings) { s.Tasks[0].Reward = maximumPrice + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := seededSettings(t)
			mutate(&cfg)
			if _, err := NormalizeSettings(cfg); !errors.Is(err, ErrInput) {
				t.Fatalf("invalid settings accepted: %v", err)
			}
		})
	}
}

type sicboSettingsRepo struct {
	current AdminOverview
}

func (repo *sicboSettingsRepo) AdminOverview(context.Context) (AdminOverview, error) {
	return repo.current, nil
}

func (repo *sicboSettingsRepo) UpdateSettings(_ context.Context, cmd UpdateSettingsCommand) (AdminOverview, error) {
	repo.current.Settings = cmd.Settings
	repo.current.Version++
	return repo.current, nil
}

type storeOnlyAuthorizer struct{}

func (storeOnlyAuthorizer) Authorize(_ context.Context, req authz.Request) (authz.Decision, error) {
	return authz.Decision{
		Allow: req.Action == authz.ActionEconomyMagicStoreUpdate, GrantID: uuid.New(), MandateID: uuid.New(),
		GrantVersion: 1, RoleID: "staff", EffectiveUntil: req.Context.Now.Add(time.Hour),
	}, nil
}

func TestSicboBindingChangesRequireGrantPermission(t *testing.T) {
	cfg := seededSettings(t)
	cfg.Sicbo.TitleMedals.MonthlyGod = 100
	repo := &sicboSettingsRepo{AdminOverview{Version: 1, Settings: cfg}}
	service, err := NewAdminService(repo, storeOnlyAuthorizer{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	actor := authz.StaffActor{Subject: authz.Subject{ID: uuid.New(), Status: authz.SubjectActive}}
	cfg.Sicbo.MinimumBet++
	if _, err := service.UpdateSettings(t.Context(), actor, cfg, 1, "Change minimum bet"); err != nil {
		t.Fatalf("ordinary settings change denied: %v", err)
	}
	cfg.Sicbo.TitleMedals.MonthlyGod = 0
	if _, err := service.UpdateSettings(t.Context(), actor, cfg, 2, "Unbind monthly title"); !errors.Is(err, authz.ErrForbidden) || repo.current.Version != 2 {
		t.Fatalf("unauthorized title change: %v", err)
	}
}

type sicboTimerRepo struct {
	calls []time.Time
}

func (*sicboTimerRepo) DrawDueRound(context.Context, time.Time) (bool, error) {
	return false, nil
}

func (*sicboTimerRepo) ExpireChallenges(context.Context, time.Time, int) (int, error) {
	return 0, nil
}

func (repo *sicboTimerRepo) DrawDueSicboRound(_ context.Context, now time.Time) (SicboDrawResult, error) {
	repo.calls = append(repo.calls, now)
	// Database processing must not add latency to the next round timer.
	time.Sleep(125 * time.Millisecond)
	return SicboDrawResult{NextDrawAt: now.Add(21 * time.Second)}, nil
}

func TestSicboTimerFollowsRoundDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := &sicboTimerRepo{}
		runner, err := NewRunner(repo, 10*time.Second, slog.Default(), time.Now)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 43*time.Second)
		defer cancel()
		if err := runner.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if len(repo.calls) != 3 || !repo.calls[0].Equal(start) || !repo.calls[1].Equal(start.Add(21*time.Second)) || !repo.calls[2].Equal(start.Add(42*time.Second)) {
			t.Fatalf("expected checks at 0, 21, 42 seconds; got %v", repo.calls)
		}
	})
}
