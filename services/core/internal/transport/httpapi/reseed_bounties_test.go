package httpapi

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/peergo/peergo/services/core/internal/modules/economy/reseedbounty"
)

// dashboardStub 只实现 loadReseedBountyDashboard 用到的查询方法。
// 每个方法可单独注入错误，用来验证「补充展示查询失败不影响整体接口」。
type dashboardStub struct {
	policy      reseedbounty.Policy
	policyErr   error
	poolBalance int64
	poolErr     error
	offers      []reseedbounty.Offer
	listErr     error
	rescues     []reseedbounty.Rescue
	rescuesErr  error
}

func (s *dashboardStub) Policy(context.Context) (reseedbounty.Policy, error) {
	return s.policy, s.policyErr
}

func (s *dashboardStub) PoolBalance(context.Context) (int64, error) {
	return s.poolBalance, s.poolErr
}

func (s *dashboardStub) List(context.Context, uuid.UUID, []int64) ([]reseedbounty.Offer, error) {
	return s.offers, s.listErr
}

func (s *dashboardStub) ListRescues(context.Context, uuid.UUID, []int64, time.Time) ([]reseedbounty.Rescue, error) {
	return s.rescues, s.rescuesErr
}

// 以下写操作不会被 loadReseedBountyDashboard 调用，仅为满足接口。
func (s *dashboardStub) Publish(context.Context, reseedbounty.Publish, time.Time) error {
	return errors.New("not implemented")
}

func (s *dashboardStub) Accept(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) error {
	return errors.New("not implemented")
}

func (s *dashboardStub) ClaimRescue(context.Context, int64, uuid.UUID, uuid.UUID, time.Time) error {
	return errors.New("not implemented")
}

func (s *dashboardStub) Administration(context.Context) (reseedbounty.Administration, error) {
	return reseedbounty.Administration{}, errors.New("not implemented")
}

func (s *dashboardStub) SavePolicy(context.Context, reseedbounty.Policy, uuid.UUID, uuid.UUID, time.Time) error {
	return errors.New("not implemented")
}

func TestLoadReseedBountyDashboardDegradesSupplementalQueries(t *testing.T) {
	t.Parallel()

	stub := &dashboardStub{
		policy: reseedbounty.Policy{Enabled: true, SeedingHours: 72},
		// 模拟线上迁移未跑齐：奖池账户缺失 + 救援表缺列 + 悬赏表查询失败。
		poolErr:    errors.New("relation economy.magic_accounts account does not exist"),
		listErr:    errors.New("column b.fee_mode does not exist"),
		rescuesErr: errors.New("column rescue.window_days does not exist"),
	}

	policy, poolBalance, offers, rescues, err := loadReseedBountyDashboard(
		context.Background(), stub, uuid.New(), []int64{10980}, time.Now(),
	)
	if err != nil {
		t.Fatalf("supplemental query failures must not fail dashboard: %v", err)
	}
	if !policy.Enabled {
		t.Fatal("policy must still be returned so the publish entry point renders")
	}
	if poolBalance != 0 {
		t.Fatalf("pool balance = %d, want 0 on failure", poolBalance)
	}
	if len(offers) != 0 {
		t.Fatalf("offers = %#v, want empty on failure", offers)
	}
	if len(rescues) != 0 {
		t.Fatalf("rescues = %#v, want empty on failure", rescues)
	}
}

func TestLoadReseedBountyDashboardKeepsSuccessfulData(t *testing.T) {
	t.Parallel()

	rescueID := uuid.New()
	stub := &dashboardStub{
		policy:      reseedbounty.Policy{Enabled: true},
		poolBalance: 30000,
		offers:      []reseedbounty.Offer{{ID: uuid.New(), TorrentID: 10980}},
		rescues:     []reseedbounty.Rescue{{ID: rescueID, TorrentID: 10980}},
	}

	policy, poolBalance, offers, rescues, err := loadReseedBountyDashboard(
		context.Background(), stub, uuid.New(), nil, time.Now(),
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !policy.Enabled || poolBalance != 30000 || len(offers) != 1 || len(rescues) != 1 {
		t.Fatalf("successful data not preserved: policy=%+v balance=%d offers=%d rescues=%d",
			policy, poolBalance, len(offers), len(rescues))
	}
}

func TestLoadReseedBountyDashboardPropagatesPolicyFailure(t *testing.T) {
	t.Parallel()

	stub := &dashboardStub{
		policyErr:   errors.New("relation economy.reseed_bounty_settings does not exist"),
		poolBalance: 30000,
	}

	_, _, _, _, err := loadReseedBountyDashboard(
		context.Background(), stub, uuid.New(), nil, time.Now(),
	)
	if err == nil {
		t.Fatal("policy failure must propagate so a missing strategy is not hidden")
	}
}
