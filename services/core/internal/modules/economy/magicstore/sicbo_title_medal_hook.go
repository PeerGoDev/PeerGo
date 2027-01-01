package magicstore

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// ============================================================================
// 骰宝称号 → 限时勋章（全自动）
//
// 称号按站点时区的自然日 / 自然月结算：
//   - 每日财神 / 每日散财童子：次日本地 0 点结算「上一个完整自然日」的盈亏榜，
//     胜者获得的勋章在结算后的这一整个自然日内有效（到再下一个 0 点）；
//   - 每月财神爷 / 每月散财星君：次月 1 日本地 0 点结算「上一个完整自然月」的
//     称号天数榜，胜者获得的勋章在结算后的这一整个自然月内有效（到再下月 1 日 0 点）。
//
// 只结算「已经结束」的周期，绝不在周期进行中用实时榜首提前发奖，避免白天
// 榜首反复易主导致抢跑套利。同一周期重复结算由确定性的 RequestID 幂等去重
// （见 sicbo_title_medal_awarder.go），因此 worker 重启后补结算不会重复发。
//
// 接入点：cmd/promotion-worker/main.go 里读取 PEERGO_SICBO_TITLE_MEDAL_* 配置，
// 通过 magicGameRunner.SetTitleMedalAwarder(...) 注入真实发放器；未注入时
// Runner 使用 NoopTitleMedalAwarder，零查询零副作用。
// ============================================================================

// SicboTitleKind 表示可以颁发限时勋章的骰宝称号种类。
type SicboTitleKind string

const (
	SicboTitleDailyGod       SicboTitleKind = "daily_god"       // 每日财神：当日全站净盈利最高
	SicboTitleDailyCharity   SicboTitleKind = "daily_charity"   // 每日散财童子：当日全站净亏损最多
	SicboTitleMonthlyGod     SicboTitleKind = "monthly_god"     // 每月财神爷：当月「财神」每日称号天数榜首
	SicboTitleMonthlyCharity SicboTitleKind = "monthly_charity" // 每月散财星君：当月「散财童子」每日称号天数榜首
)

// IsDailySicboTitleKind reports whether the kind is settled every natural day.
func IsDailySicboTitleKind(kind SicboTitleKind) bool {
	return kind == SicboTitleDailyGod || kind == SicboTitleDailyCharity
}

// IsMonthlySicboTitleKind reports whether the kind is settled every natural month.
func IsMonthlySicboTitleKind(kind SicboTitleKind) bool {
	return kind == SicboTitleMonthlyGod || kind == SicboTitleMonthlyCharity
}

// SicboTitleDisplayName returns the member-facing name of a title kind.
func SicboTitleDisplayName(kind SicboTitleKind) string {
	switch kind {
	case SicboTitleDailyGod:
		return "每日财神"
	case SicboTitleDailyCharity:
		return "每日散财童子"
	case SicboTitleMonthlyGod:
		return "每月财神爷"
	case SicboTitleMonthlyCharity:
		return "每月散财星君"
	default:
		return string(kind)
	}
}

// SicboTitleAward 是一次已经结算完成的称号归属事件。
// Period 是站点时区下的自然日（YYYY-MM-DD）或自然月（YYYY-MM），配合 Kind 与
// UserID 可构造确定性幂等键；OccurredAt 是结算边界（周期结束的时刻），
// ExpiresAt 是该勋章失效的时刻（结算后一个自然日 / 自然月的结束），二者都是 UTC。
type SicboTitleAward struct {
	Kind       SicboTitleKind
	Period     string
	UserID     uuid.UUID
	Username   string
	TitleDays  int64
	NetPnL     int64
	OccurredAt time.Time
	ExpiresAt  time.Time
}

// TitleMedalAwarder 是「称号 → 限时勋章」的发放出口。Runner 每轮结算（约 10 秒）
// 调用一次，由实现自行判断当前是否有新的自然日 / 自然月待结算；已结算过的周期
// 直接跳过，所以这里的调用非常廉价。
type TitleMedalAwarder interface {
	SettleSicboTitleMedals(ctx context.Context, now time.Time) error
}

// NoopTitleMedalAwarder 是默认的空实现，保证出口未启用时零副作用。
type NoopTitleMedalAwarder struct{}

func (NoopTitleMedalAwarder) SettleSicboTitleMedals(context.Context, time.Time) error {
	return nil
}

// SicboSettledWindows 描述在某个结算时刻刚刚结束的两个自然周期。
//   - 日：DayPeriod 是上一个本地自然日（YYYY-MM-DD），DayStart 是它 0 点（取榜单
//     快照的时刻），DaySettledAt 是它结束、也就是发奖的时刻，DayExpiresAt 是
//     发奖后这一整个自然日的结束；
//   - 月：语义同上，按自然月计算。
type SicboSettledWindows struct {
	DayPeriod      string
	DayStart       time.Time
	DaySettledAt   time.Time
	DayExpiresAt   time.Time
	MonthPeriod    string
	MonthStart     time.Time
	MonthSettledAt time.Time
	MonthExpiresAt time.Time
}

// sicboSettledWindows computes the completed natural day and month that are
// final at now in the site timezone, together with the exact expiry boundary
// each resulting medal should carry.
func sicboSettledWindows(now time.Time, location *time.Location) SicboSettledWindows {
	if location == nil {
		location = time.UTC
	}
	local := now.In(location)
	todayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	yesterdayStart := todayStart.AddDate(0, 0, -1)
	monthStart := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, location)
	previousMonthStart := monthStart.AddDate(0, -1, 0)
	return SicboSettledWindows{
		DayPeriod:      yesterdayStart.Format("2006-01-02"),
		DayStart:       yesterdayStart,
		DaySettledAt:   todayStart,
		DayExpiresAt:   todayStart.AddDate(0, 0, 1),
		MonthPeriod:    previousMonthStart.Format("2006-01"),
		MonthStart:     previousMonthStart,
		MonthSettledAt: monthStart,
		MonthExpiresAt: monthStart.AddDate(0, 1, 0),
	}
}

// ResolveSicboSettledTitleAwards derives the up to four title awards of the
// two completed periods from their leaderboard snapshots. daily must have been
// read at windows.DayStart and monthly at windows.MonthStart; a zero snapshot
// simply contributes no awards.
func ResolveSicboSettledTitleAwards(daily, monthly SicboLeaderboards, windows SicboSettledWindows) []SicboTitleAward {
	awards := make([]SicboTitleAward, 0, 4)
	add := func(kind SicboTitleKind, period string, entry SicboLeaderboardEntry, titleDays int64, occurredAt, expiresAt time.Time) {
		if entry.Username == "" {
			return
		}
		awards = append(awards, SicboTitleAward{
			Kind:       kind,
			Period:     period,
			Username:   entry.Username,
			TitleDays:  titleDays,
			NetPnL:     entry.NetPnL,
			OccurredAt: occurredAt.UTC(),
			ExpiresAt:  expiresAt.UTC(),
		})
	}
	if len(daily.TodayGod) > 0 {
		add(SicboTitleDailyGod, windows.DayPeriod, daily.TodayGod[0], 1, windows.DaySettledAt, windows.DayExpiresAt)
	}
	if len(daily.TodayCharity) > 0 {
		add(SicboTitleDailyCharity, windows.DayPeriod, daily.TodayCharity[0], 1, windows.DaySettledAt, windows.DayExpiresAt)
	}
	if len(monthly.MonthGod) > 0 {
		add(SicboTitleMonthlyGod, windows.MonthPeriod, monthly.MonthGod[0], monthly.MonthGod[0].TitleDays, windows.MonthSettledAt, windows.MonthExpiresAt)
	}
	if len(monthly.MonthCharity) > 0 {
		add(SicboTitleMonthlyCharity, windows.MonthPeriod, monthly.MonthCharity[0], monthly.MonthCharity[0].TitleDays, windows.MonthSettledAt, windows.MonthExpiresAt)
	}
	return awards
}
