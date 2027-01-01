package magicstore

import (
	"bytes"
	"encoding/json"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maximumPrice        = int64(100_000_000)
	maximumUploadGiB    = 1 << 20 // 1024 TiB per unit
	maximumPrizes       = 12
	maximumLotteryTiers = 10
	maximumWinners      = 200
)

// Settings is the complete, versioned configuration of the magic shop and the
// magic games. Every field is an integer or a bounded string; prices are whole
// magic points.
type Settings struct {
	Timezone        string              `json:"timezone"`
	ShopEnabled     bool                `json:"shop_enabled"`
	Invite          InviteItem          `json:"invite"`
	TemporaryInvite TemporaryInviteItem `json:"temporary_invite"`
	UploadCredit    UploadCreditItem    `json:"upload_credit"`
	VIP             VIPItem             `json:"vip"`
	NameColor       NameColorItem       `json:"name_color"`
	MakeupCard      MakeupCardItem      `json:"makeup_card"`
	GamesEnabled    bool                `json:"games_enabled"`
	Scratch         ScratchGame         `json:"scratch"`
	Lottery         LotteryGame         `json:"lottery"`
	PvP             PvPGame             `json:"pvp"`
	Sicbo           SicboGame           `json:"sicbo"`
	Tasks           []TaskDefinition    `json:"tasks"`
}

// Task metric kinds: every growth task tracks one of these statistics from
// the moment the member accepts it.
const (
	TaskMetricSicboBets  = "sicbo_bets"  // 累计下注次数
	TaskMetricSicboStake = "sicbo_stake" // 累计下注魔力
	TaskMetricSicboWins  = "sicbo_wins"  // 连续中奖次数（当前连胜，中断归零）
)

// Task cycles: "once" tasks are permanently single-use; "monthly" tasks reset
// on the first day of each site-local calendar month and can be re-accepted.
const (
	TaskCycleOnce    = "once"
	TaskCycleMonthly = "monthly"
)

// TaskDefinition is one staff-configured growth task shown on the 任务 tab.
// Code is the stable identifier used by claims and progress rows.
type TaskDefinition struct {
	Code        string `json:"code"`
	Icon        string `json:"icon"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Metric      string `json:"metric"`
	Target      int64  `json:"target"`
	Reward      int64  `json:"reward"`
	Cycle       string `json:"cycle"`
}

// defaultMagicTasks ships six starter tasks for settings documents that
// predate the task system or were saved before any task existed.
func defaultMagicTasks() []TaskDefinition {
	return []TaskDefinition{
		{Code: "first-bet", Icon: "初", Title: "初试身手", Description: "完成第 1 次骰宝下注", Metric: TaskMetricSicboBets, Target: 1, Reward: 100, Cycle: TaskCycleMonthly},
		{Code: "ten-bets", Icon: "十", Title: "十拿九稳", Description: "累计完成 10 次骰宝下注", Metric: TaskMetricSicboBets, Target: 10, Reward: 300, Cycle: TaskCycleMonthly},
		{Code: "hundred-bets", Icon: "百", Title: "百战老手", Description: "累计完成 100 次骰宝下注", Metric: TaskMetricSicboBets, Target: 100, Reward: 2000, Cycle: TaskCycleOnce},
		{Code: "stake-1k", Icon: "金", Title: "一掷千金", Description: "骰宝累计下注 1,000 魔力", Metric: TaskMetricSicboStake, Target: 1000, Reward: 300, Cycle: TaskCycleMonthly},
		{Code: "first-win", Icon: "胜", Title: "旗开得胜", Description: "骰宝连续中奖 5 次", Metric: TaskMetricSicboWins, Target: 5, Reward: 100, Cycle: TaskCycleMonthly},
		{Code: "ten-wins", Icon: "运", Title: "好运连连", Description: "骰宝连续中奖 10 次", Metric: TaskMetricSicboWins, Target: 10, Reward: 500, Cycle: TaskCycleOnce},
	}
}

type InviteItem struct {
	Enabled bool  `json:"enabled"`
	Price   int64 `json:"price"`
	// MonthlyLimit counts purchased slots per calendar month; 0 is unlimited.
	MonthlyLimit int `json:"monthly_limit"`
}

type TemporaryInviteItem struct {
	Enabled      bool  `json:"enabled"`
	Price        int64 `json:"price"`
	ValidDays    int   `json:"valid_days"`
	MonthlyLimit int   `json:"monthly_limit"`
}

type UploadCreditItem struct {
	Enabled      bool  `json:"enabled"`
	Price        int64 `json:"price"`
	GiB          int   `json:"gib"`
	MonthlyLimit int   `json:"monthly_limit"`
}

type VIPItem struct {
	Enabled      bool  `json:"enabled"`
	Price        int64 `json:"price"`
	DurationDays int   `json:"duration_days"`
}

type NameColorItem struct {
	Enabled       bool  `json:"enabled"`
	SolidPrice    int64 `json:"solid_price"`
	GradientPrice int64 `json:"gradient_price"`
	DurationDays  int   `json:"duration_days"`
}

type MakeupCardItem struct {
	Enabled        bool  `json:"enabled"`
	Price          int64 `json:"price"`
	WindowDays     int   `json:"window_days"`
	MaximumHolding int   `json:"maximum_holding"`
}

type ScratchPrize struct {
	Label  string            `json:"label"`
	Payout int64             `json:"payout"`
	Weight int64             `json:"weight"`
	Kind   ScratchRewardKind `json:"kind,omitempty"`
	Days   int               `json:"days,omitempty"`
}

type ScratchGame struct {
	Enabled    bool           `json:"enabled"`
	TicketMode bool           `json:"ticket_mode,omitempty"`
	Price      int64          `json:"price"`
	DailyLimit int            `json:"daily_limit"`
	Prizes     []ScratchPrize `json:"prizes"`
}

type LotteryTier struct {
	Label    string `json:"label"`
	Winners  int    `json:"winners"`
	ShareBPS int64  `json:"share_bps"`
}

type LotteryGame struct {
	Enabled                bool          `json:"enabled"`
	TicketPrice            int64         `json:"ticket_price"`
	MaximumTicketsPerRound int           `json:"maximum_tickets_per_round"`
	DrawHour               int           `json:"draw_hour"`
	BurnBPS                int64         `json:"burn_bps"`
	Tiers                  []LotteryTier `json:"tiers"`
}

type PvPGame struct {
	Enabled              bool  `json:"enabled"`
	MinimumStake         int64 `json:"minimum_stake"`
	MaximumStake         int64 `json:"maximum_stake"`
	FeeBPS               int64 `json:"fee_bps"`
	MaximumOpenPerMember int   `json:"maximum_open_per_member"`
	ExpiryHours          int   `json:"expiry_hours"`
}

// SicboGame configures the three-dice game. RoundSeconds is the length of a
// betting round and LockSeconds is the no-bet window before the draw. Odds are
// stored in basis points so payouts stay integer and reproducible.
type SicboGame struct {
	Enabled             bool             `json:"enabled"`
	RoundSeconds        int              `json:"round_seconds"`
	LockSeconds         int              `json:"lock_seconds"`
	MinimumBet          int64            `json:"minimum_bet"`
	MaximumBet          int64            `json:"maximum_bet"`
	DailyBetLimit       int              `json:"daily_bet_limit"`
	RebateBPS           int64            `json:"rebate_bps"`
	RebateWorkgroupOnly bool             `json:"rebate_workgroup_only"`
	TitleMedals         SicboTitleMedals `json:"title_medals"`
	Odds                SicboOdds        `json:"odds"`
}

// Zero leaves a title unbound. Each active title needs its own medal.
type SicboTitleMedals struct {
	DailyGod       int64 `json:"daily_god"`
	DailyCharity   int64 `json:"daily_charity"`
	MonthlyGod     int64 `json:"monthly_god"`
	MonthlyCharity int64 `json:"monthly_charity"`
}

func (m SicboTitleMedals) bindings() map[SicboTitleKind]int64 {
	return map[SicboTitleKind]int64{
		SicboTitleDailyGod: m.DailyGod, SicboTitleDailyCharity: m.DailyCharity,
		SicboTitleMonthlyGod: m.MonthlyGod, SicboTitleMonthlyCharity: m.MonthlyCharity,
	}
}

// defaultSicboGame fills in the shipped sicbo configuration for older settings
// documents that predate the sicbo migration.
func defaultSicboGame() SicboGame {
	return SicboGame{
		Enabled:             true,
		RoundSeconds:        60,
		LockSeconds:         3,
		MinimumBet:          1,
		MaximumBet:          1_000_000,
		DailyBetLimit:       200,
		RebateBPS:           3000,
		RebateWorkgroupOnly: true,
		Odds: SicboOdds{
			BigSmallBPS:       19500,
			TripleAnyBPS:      50000,
			StraightAnyBPS:    40000,
			NumberTripleBPS:   100000,
			NumberStraightBPS: 70000,
			NumberOtherBPS:    60000,
		},
	}
}

// NameStyleTier separates plain colors from the more expensive gradients.
// A gradient purchase may also select any solid style.
type NameStyleTier string

const (
	NameStyleSolid    NameStyleTier = "solid"
	NameStyleGradient NameStyleTier = "gradient"
)

// The Web client owns the actual colors; Core only validates the key so a
// stored style always has a rendering.
var nameStyles = map[string]NameStyleTier{
	"crimson": NameStyleSolid, "orange": NameStyleSolid, "amber": NameStyleSolid,
	"emerald": NameStyleSolid, "teal": NameStyleSolid, "sky": NameStyleSolid,
	"indigo": NameStyleSolid, "violet": NameStyleSolid, "pink": NameStyleSolid,
	"sunset": NameStyleGradient, "ocean": NameStyleGradient, "aurora": NameStyleGradient,
	"flame": NameStyleGradient, "sakura": NameStyleGradient, "gold": NameStyleGradient,
	"rainbow": NameStyleGradient,
}

// NameStyleAllowed reports whether a member holding tier may display style.
func NameStyleAllowed(tier NameStyleTier, style string) bool {
	styleTier, known := nameStyles[style]
	if !known {
		return false
	}
	return styleTier == NameStyleSolid || tier == NameStyleGradient
}

type NameStyleOption struct {
	Key  string
	Tier NameStyleTier
}

var nameStyleOrder = []string{
	"crimson", "orange", "amber", "emerald", "teal", "sky", "indigo", "violet", "pink",
	"sunset", "ocean", "aurora", "flame", "sakura", "gold", "rainbow",
}

// NameStyleOptions lists every style in palette order, solid ones first.
func NameStyleOptions() []NameStyleOption {
	result := make([]NameStyleOption, 0, len(nameStyleOrder))
	for _, key := range nameStyleOrder {
		result = append(result, NameStyleOption{Key: key, Tier: nameStyles[key]})
	}
	return result
}

// NameStyleTierOf returns the minimum tier that unlocks style.
func NameStyleTierOf(style string) (NameStyleTier, bool) {
	tier, known := nameStyles[style]
	return tier, known
}

// DecodeSettings strictly decodes a stored or submitted settings document.
func DecodeSettings(document []byte) (Settings, error) {
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	settings := Settings{
		Sicbo: defaultSicboGame(),
		// Settings saved before upload exchange leave the item disabled.
		UploadCredit: UploadCreditItem{Price: 10_000, GiB: 1, MonthlyLimit: 10},
	}
	if err := decoder.Decode(&settings); err != nil {
		return Settings{}, ErrInput
	}
	if decoder.More() {
		return Settings{}, ErrInput
	}
	return NormalizeSettings(settings)
}

// NormalizeSettings trims labels and rejects any configuration that would be
// unsafe to run, including scratch tables that pay back more than they take.
func NormalizeSettings(settings Settings) (Settings, error) {
	settings.Timezone = strings.TrimSpace(settings.Timezone)
	if settings.Timezone == "" || len(settings.Timezone) > 64 {
		return Settings{}, ErrInput
	}
	if _, err := time.LoadLocation(settings.Timezone); err != nil {
		return Settings{}, ErrInput
	}
	if !validPrice(settings.Invite.Price) || !between(settings.Invite.MonthlyLimit, 0, 100) ||
		!validPrice(settings.TemporaryInvite.Price) || !between(settings.TemporaryInvite.ValidDays, 1, 90) ||
		!between(settings.TemporaryInvite.MonthlyLimit, 0, 100) ||
		!validPrice(settings.UploadCredit.Price) || !between(settings.UploadCredit.GiB, 1, maximumUploadGiB) ||
		!between(settings.UploadCredit.MonthlyLimit, 0, 100) ||
		!validPrice(settings.VIP.Price) || !between(settings.VIP.DurationDays, 1, 365) ||
		!validPrice(settings.NameColor.SolidPrice) || !validPrice(settings.NameColor.GradientPrice) ||
		!between(settings.NameColor.DurationDays, 1, 365) ||
		!validPrice(settings.MakeupCard.Price) || !between(settings.MakeupCard.WindowDays, 1, 30) ||
		!between(settings.MakeupCard.MaximumHolding, 1, 100) {
		return Settings{}, ErrInput
	}

	scratch := settings.Scratch
	if !validPrice(scratch.Price) || scratch.Price > 1_000_000 || !between(scratch.DailyLimit, 1, 1000) ||
		len(scratch.Prizes) < 2 || len(scratch.Prizes) > maximumPrizes {
		return Settings{}, ErrInput
	}
	totalWeight := new(big.Int)
	expectedPayout := new(big.Int)
	for index := range scratch.Prizes {
		prize := &scratch.Prizes[index]
		prize.Label = strings.TrimSpace(prize.Label)
		if !validLabel(prize.Label) || prize.Payout < 0 || prize.Payout > maximumPrice ||
			prize.Weight < 0 || prize.Weight > 1_000_000 {
			return Settings{}, ErrInput
		}
		totalWeight.Add(totalWeight, big.NewInt(prize.Weight))
		expectedPayout.Add(expectedPayout, new(big.Int).Mul(big.NewInt(prize.Payout), big.NewInt(prize.Weight)))
	}
	maximumPayout := new(big.Int).Mul(big.NewInt(scratch.Price), totalWeight)
	if totalWeight.Sign() == 0 || expectedPayout.Cmp(maximumPayout) > 0 {
		return Settings{}, ErrInput
	}
	if !validScratchRewards(scratch) || (scratch.TicketMode && (settings.MakeupCard.WindowDays != 7 || settings.MakeupCard.MaximumHolding != 7)) {
		return Settings{}, ErrInput
	}

	lottery := settings.Lottery
	if !validPrice(lottery.TicketPrice) || lottery.TicketPrice > 1_000_000 ||
		!between(lottery.MaximumTicketsPerRound, 1, 1000) || !between(lottery.DrawHour, 0, 23) ||
		lottery.BurnBPS < 0 || lottery.BurnBPS > 10000 ||
		len(lottery.Tiers) < 1 || len(lottery.Tiers) > maximumLotteryTiers {
		return Settings{}, ErrInput
	}
	totalShare, totalWinners := int64(0), 0
	for index := range lottery.Tiers {
		tier := &lottery.Tiers[index]
		tier.Label = strings.TrimSpace(tier.Label)
		if !validLabel(tier.Label) || !between(tier.Winners, 1, 100) || tier.ShareBPS < 1 || tier.ShareBPS > 10000 {
			return Settings{}, ErrInput
		}
		totalShare += tier.ShareBPS
		totalWinners += tier.Winners
	}
	if totalShare > 10000 || totalWinners > maximumWinners {
		return Settings{}, ErrInput
	}

	pvp := settings.PvP
	if !validPrice(pvp.MinimumStake) || pvp.MaximumStake < pvp.MinimumStake || pvp.MaximumStake > maximumPrice ||
		pvp.FeeBPS < 0 || pvp.FeeBPS > 5000 || !between(pvp.MaximumOpenPerMember, 1, 20) ||
		!between(pvp.ExpiryHours, 1, 168) {
		return Settings{}, ErrInput
	}

	sicbo := settings.Sicbo
	if !between(sicbo.RoundSeconds, 20, 300) || !between(sicbo.LockSeconds, 0, sicbo.RoundSeconds-5) ||
		!validPrice(sicbo.MinimumBet) || sicbo.MaximumBet < sicbo.MinimumBet || sicbo.MaximumBet > 1_000_000 ||
		sicbo.RebateBPS < 0 || sicbo.RebateBPS > 10_000 ||
		!between(sicbo.DailyBetLimit, 1, 1000) {
		return Settings{}, ErrInput
	}
	seenMedals := make(map[int64]bool, 4)
	for _, id := range sicbo.TitleMedals.bindings() {
		if id == 0 {
			continue
		}
		if id < 0 || seenMedals[id] {
			return Settings{}, ErrInput
		}
		seenMedals[id] = true
	}
	odds := sicbo.Odds
	if odds.BigSmallBPS < 10000 || odds.TripleAnyBPS < 10000 || odds.StraightAnyBPS < 10000 ||
		odds.NumberTripleBPS < 10000 || odds.NumberStraightBPS < 10000 || odds.NumberOtherBPS < 10000 ||
		odds.BigSmallBPS > 100000 || odds.TripleAnyBPS > 100000 || odds.StraightAnyBPS > 100000 ||
		odds.NumberTripleBPS > 100000 || odds.NumberStraightBPS > 100000 || odds.NumberOtherBPS > 100000 {
		return Settings{}, ErrInput
	}

	if settings.Tasks == nil {
		settings.Tasks = defaultMagicTasks()
	}
	if len(settings.Tasks) > 20 {
		return Settings{}, ErrInput
	}
	seenCodes := make(map[string]struct{}, len(settings.Tasks))
	normalizedTasks := make([]TaskDefinition, len(settings.Tasks))
	for index, task := range settings.Tasks {
		task.Code = strings.ToLower(strings.TrimSpace(task.Code))
		task.Icon = strings.TrimSpace(task.Icon)
		task.Title = strings.TrimSpace(task.Title)
		task.Description = strings.TrimSpace(task.Description)
		if !validTaskCode(task.Code) || !validTaskText(task.Icon, 1, 4) ||
			!validTaskText(task.Title, 1, 20) || !validTaskText(task.Description, 1, 60) ||
			task.Target < 1 || task.Target > 100_000_000 || !validPrice(task.Reward) {
			return Settings{}, ErrInput
		}
		switch task.Metric {
		case TaskMetricSicboBets, TaskMetricSicboStake, TaskMetricSicboWins:
		default:
			return Settings{}, ErrInput
		}
		// Backward compatibility: settings saved before the cycle field existed
		// carry an empty cycle. Adopt the starter task's cycle when the code
		// matches, otherwise fall back to a single-use task.
		if task.Cycle == "" {
			task.Cycle = defaultCycleForCode(task.Code)
		}
		switch task.Cycle {
		case TaskCycleOnce, TaskCycleMonthly:
		default:
			return Settings{}, ErrInput
		}
		if _, duplicate := seenCodes[task.Code]; duplicate {
			return Settings{}, ErrInput
		}
		seenCodes[task.Code] = struct{}{}
		normalizedTasks[index] = task
	}
	settings.Tasks = normalizedTasks
	return settings, nil
}

// defaultCycleForCode returns the starter cycle for a known task code so old
// settings documents upgrade cleanly. Unknown codes become single-use tasks.
func defaultCycleForCode(code string) string {
	for _, task := range defaultMagicTasks() {
		if task.Code == code {
			return task.Cycle
		}
	}
	return TaskCycleOnce
}

func validTaskCode(value string) bool {
	if len(value) < 2 || len(value) > 32 {
		return false
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
			return false
		}
	}
	return true
}

func validTaskText(value string, minimum, maximum int) bool {
	count := utf8.RuneCountInString(value)
	return utf8.ValidString(value) && count >= minimum && count <= maximum
}

// ScratchExpectedReturnBPS is the long-run share of the card price paid back.
func ScratchExpectedReturnBPS(game ScratchGame) int64 {
	totalWeight, expected := int64(0), new(big.Int)
	for _, prize := range game.Prizes {
		totalWeight += prize.Weight
		expected.Add(expected, new(big.Int).Mul(big.NewInt(prize.Payout), big.NewInt(prize.Weight)))
	}
	if totalWeight == 0 || game.Price == 0 {
		return 0
	}
	expected.Mul(expected, big.NewInt(10000))
	expected.Quo(expected, new(big.Int).Mul(big.NewInt(game.Price), big.NewInt(totalWeight)))
	return expected.Int64()
}

func (settings Settings) location() *time.Location {
	location, err := time.LoadLocation(settings.Timezone)
	if err != nil {
		return time.UTC
	}
	return location
}

func validPrice(value int64) bool { return value >= 1 && value <= maximumPrice }

func between(value, minimum, maximum int) bool { return value >= minimum && value <= maximum }

func validLabel(value string) bool {
	count := utf8.RuneCountInString(value)
	return utf8.ValidString(value) && count >= 1 && count <= 20
}
