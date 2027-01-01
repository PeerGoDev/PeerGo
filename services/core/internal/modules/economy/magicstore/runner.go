package magicstore

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

const expiryBatch = 200

type RunnerRepository interface {
	DrawDueRound(context.Context, time.Time) (bool, error)
	DrawDueSicboRound(context.Context, time.Time) (SicboDrawResult, error)
	ExpireChallenges(context.Context, time.Time, int) (int, error)
}

// Runner settles lottery and sicbo rounds and refunds expired PvP challenges.
// All steps serialize in the database so multiple workers can run safely.
type Runner struct {
	repository        RunnerRepository
	titleMedalAwarder TitleMedalAwarder
	expireTitles      func(context.Context, time.Time) error
	nextExpiryCheck   time.Time
	interval          time.Duration
	logger            *slog.Logger
	now               func() time.Time
}

func NewRunner(repository RunnerRepository, interval time.Duration, logger *slog.Logger, now func() time.Time) (*Runner, error) {
	if repository == nil || logger == nil || interval < 10*time.Second || interval > time.Hour {
		return nil, errors.New("magic store runner configuration is invalid")
	}
	if now == nil {
		now = time.Now
	}
	return &Runner{
		repository:        repository,
		titleMedalAwarder: NoopTitleMedalAwarder{},
		interval:          interval,
		logger:            logger,
		now:               now,
	}, nil
}

// SetTitleMedalAwarder 注入「称号 → 限时勋章」发放出口。未调用时保持默认的
// NoopTitleMedalAwarder，每轮结算零查询零副作用；传 nil 恢复为空实现。
// 接入方式见 sicbo_title_medal_hook.go 顶部说明。
func (runner *Runner) SetTitleMedalAwarder(awarder TitleMedalAwarder) {
	if awarder == nil {
		awarder = NoopTitleMedalAwarder{}
	}
	runner.titleMedalAwarder = awarder
}

// Expiry stays active even when the site disables new awards.
func (runner *Runner) SetTitleMedalExpiry(expire func(context.Context, time.Time) error) {
	runner.expireTitles = expire
}

func (runner *Runner) Run(ctx context.Context) error {
	// A round's deadline is immutable. Schedule directly against it instead
	// of rounding arbitrary round lengths up to the next housekeeping tick.
	sicboTimer := time.NewTimer(runner.nextSicboDelay(ctx))
	defer sicboTimer.Stop()
	runner.runOnce(ctx)
	ticker := time.NewTicker(runner.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sicboTimer.C:
			sicboTimer.Reset(runner.nextSicboDelay(ctx))
		case <-ticker.C:
			runner.runOnce(ctx)
		}
	}
}

func (runner *Runner) nextSicboDelay(ctx context.Context) time.Duration {
	result, err := runner.repository.DrawDueSicboRound(ctx, runner.now().UTC().Truncate(time.Microsecond))
	if err != nil {
		if ctx.Err() == nil {
			runner.logger.Error("magic sicbo draw failed", "error", err)
		}
		return runner.interval
	}
	if result.Drawn {
		runner.logger.Info("magic sicbo round drawn")
	}
	if result.NextDrawAt.IsZero() {
		return runner.interval
	}
	return max(0, result.NextDrawAt.Sub(runner.now()))
}

func (runner *Runner) runOnce(ctx context.Context) {
	// A long outage can leave at most one overdue round, because a new round
	// only opens when the previous one is drawn.
	now := runner.now().UTC().Truncate(time.Microsecond)
	drawn, err := runner.repository.DrawDueRound(ctx, now)
	if err != nil && ctx.Err() == nil {
		runner.logger.Error("magic lottery draw failed", "error", err)
	} else if drawn {
		runner.logger.Info("magic lottery round drawn")
	}
	runner.runTitleMedalHook(ctx, now)
	for {
		count, err := runner.repository.ExpireChallenges(ctx, now, expiryBatch)
		if err != nil {
			if ctx.Err() == nil {
				runner.logger.Error("magic pvp expiry failed", "error", err)
			}
			return
		}
		if count > 0 {
			runner.logger.Info("magic pvp challenges expired", "count", count)
		}
		if count < expiryBatch {
			return
		}
	}
}

// Grant renewals first. If expiry writes an entitlement revision at midnight
// before the new award, the next revision can only apply after that boundary.
func (runner *Runner) runTitleMedalHook(ctx context.Context, now time.Time) {
	if runner.titleMedalAwarder != nil {
		if err := runner.titleMedalAwarder.SettleSicboTitleMedals(ctx, now); err != nil && ctx.Err() == nil {
			runner.logger.Error("magic sicbo title medal award failed", "error", err)
		}
	}
	if runner.expireTitles != nil && !now.Before(runner.nextExpiryCheck) && ctx.Err() == nil {
		if err := runner.expireTitles(ctx, now); err != nil {
			runner.logger.Error("expire sicbo title medals", "error", err)
			return
		}
		runner.nextExpiryCheck = now.Add(time.Minute)
	}
}
