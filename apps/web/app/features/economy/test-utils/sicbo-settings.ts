import type { MagicStoreSettings } from "~/features/economy/api/magic-store.queries"

export const sicboSettings: MagicStoreSettings["sicbo"] = {
  enabled: true,
  round_seconds: 60,
  lock_seconds: 3,
  minimum_bet: 10,
  maximum_bet: 5000,
  daily_bet_limit: 12,
  odds: {
    big_small_bps: 19500,
    triple_any_bps: 50000,
    straight_any_bps: 40000,
    number_triple_bps: 100000,
    number_straight_bps: 70000,
    number_other_bps: 60000,
  },
  rebate_bps: 2550,
  rebate_workgroup_only: false,
  title_medals: {
    daily_god: 0,
    daily_charity: 0,
    monthly_god: 0,
    monthly_charity: 0,
  },
}

const emptyStats = { bets: 0, wins: 0, losses: 0, net_pnl: "0" }
const emptyRank = { winners: [], losers: [] }

export const emptySicboOverview = {
  sicbo_rebate: {
    date: "2026-12-01",
    eligible: true,
    loss: "0",
    rate_bps: sicboSettings.rebate_bps,
    amount: "0",
    claimed: false,
  },
  sicbo_stats: { today: emptyStats, month: emptyStats, total: emptyStats },
  sicbo_today_bets: 0,
  sicbo_leaderboards: {
    month_god: [],
    today_god: [],
    month_charity: [],
    today_charity: [],
    prev_month_god: [],
    prev_month_charity: [],
  },
  sicbo_ranks: { day: emptyRank, week: emptyRank, month: emptyRank },
  magic_tasks: [],
  player_medals: [],
}
