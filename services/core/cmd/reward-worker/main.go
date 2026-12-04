package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/peergo/peergo/services/core/internal/modules/economy/reseedbounty"
	"github.com/peergo/peergo/services/core/internal/modules/economy/reseedreward"
	"github.com/peergo/peergo/services/core/internal/modules/economy/seedingreward"
	"github.com/peergo/peergo/services/core/internal/modules/progression"
	"github.com/peergo/peergo/services/core/internal/platform/config"
	platformpostgres "github.com/peergo/peergo/services/core/internal/platform/postgres"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, logger); err != nil && !errors.Is(err, ctx.Err()) {
		logger.Error("Core reward worker failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	settings, err := config.LoadCoreDatabaseProcess()
	if err != nil {
		return fmt.Errorf("load Core reward worker configuration: %w", err)
	}
	startupCtx, cancelStartup := context.WithTimeout(ctx, 10*time.Second)
	defer cancelStartup()
	pool, err := pgxpool.New(startupCtx, settings.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open Core database: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(startupCtx); err != nil {
		return fmt.Errorf("ping Core database: %w", err)
	}
	if err := platformpostgres.RequireCurrentMigration(startupCtx, pool); err != nil {
		return fmt.Errorf("check Core database migrations: %w", err)
	}

	seedingLogger := logger.With("worker", "seeding_reward")
	seedingRepository, err := seedingreward.NewPostgresSettlementRepository(pool)
	if err != nil {
		return fmt.Errorf("compose seeding reward repository: %w", err)
	}
	seedingWorker, err := seedingreward.NewWorker(seedingRepository, seedingreward.WorkerConfig{}, seedingLogger)
	if err != nil {
		return fmt.Errorf("compose seeding reward worker: %w", err)
	}
	contributionLogger := logger.With("worker", "contribution_experience")
	contributionRepository, err := progression.NewPostgresContributionSettlementRepository(pool)
	if err != nil {
		return fmt.Errorf("compose contribution experience repository: %w", err)
	}
	contributionWorker, err := progression.NewContributionSettlementWorker(contributionRepository, progression.ContributionSettlementWorkerConfig{}, contributionLogger)
	if err != nil {
		return fmt.Errorf("compose contribution experience worker: %w", err)
	}
	reseedRepository, err := reseedreward.NewPostgresRepository(pool)
	if err != nil {
		return fmt.Errorf("compose reseed reward repository: %w", err)
	}
	reseedLogger := logger.With("worker", "reseed_reward")
	bountyRepository, err := reseedbounty.NewRepository(pool)
	if err != nil {
		return fmt.Errorf("compose reseed bounty repository: %w", err)
	}
	cancelStartup()
	seedingLogger.InfoContext(ctx, "Core seeding reward worker started")
	contributionLogger.InfoContext(ctx, "Core contribution experience worker started")
	reseedLogger.InfoContext(ctx, "Core reseed reward worker started")
	return runWorkers(ctx, seedingWorker.Run, contributionWorker.Run, func(ctx context.Context) error {
		return reseedreward.Run(ctx, reseedRepository, reseedLogger)
	}, func(ctx context.Context) error {
		return reseedbounty.Run(ctx, bountyRepository, logger.With("worker", "reseed_bounty"))
	})
}

func runWorkers(ctx context.Context, seedingRewards, contributionExperience, reseedRewards func(context.Context) error, bountyWorkers ...func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan error, 3+len(bountyWorkers))
	start := func(name string, run func(context.Context) error) {
		go func() {
			err := run(ctx)
			if err != nil {
				err = fmt.Errorf("%s: %w", name, err)
			} else if ctx.Err() == nil {
				err = fmt.Errorf("%s stopped unexpectedly", name)
			}
			results <- err
		}()
	}
	start("seeding reward worker", seedingRewards)
	start("contribution experience worker", contributionExperience)
	start("reseed reward worker", reseedRewards)
	for _, worker := range bountyWorkers {
		start("reseed bounty worker", worker)
	}
	first := <-results
	cancel()
	for range 2 + len(bountyWorkers) {
		first = errors.Join(first, <-results)
	}
	return first
}
