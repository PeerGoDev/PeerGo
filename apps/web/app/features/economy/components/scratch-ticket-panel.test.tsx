import { render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { expect, it, vi } from "vitest"

import type { MagicGamesOverview } from "~/features/economy/api/magic-store.queries"
import { ScratchTicketPanel } from "~/features/economy/components/scratch-ticket-panel"
import {
  emptySicboOverview,
  sicboSettings,
} from "~/features/economy/test-utils/sicbo-settings"

const { buy, draw } = vi.hoisted(() => ({ buy: vi.fn(), draw: vi.fn() }))

vi.mock(
  "~/features/economy/api/magic-store.queries",
  async (importOriginal) => ({
    ...(await importOriginal<
      typeof import("~/features/economy/api/magic-store.queries")
    >()),
    useBuyScratchPack: () => ({ mutateAsync: buy }),
    usePlayScratchCard: () => ({ mutateAsync: draw }),
  })
)

function overview(stock: number): MagicGamesOverview {
  return {
    settings: {
      games_enabled: true,
      sicbo: sicboSettings,
      scratch: {
        enabled: true,
        ticket_mode: true,
        price: 1000,
        daily_limit: 20,
        prizes: [
          { kind: "none", label: "谢谢参与", payout: 0, weight: 8200 },
          { kind: "magic", label: "保底", payout: 1000, weight: 1800 },
        ],
      },
    } as MagicGamesOverview["settings"],
    settings_version: 2,
    magic_balance: "200000",
    scratch_stock: stock,
    scratch_stock_cap: 120,
    scratch_pack_options: [
      { quantity: 1, gifted: 0 },
      { quantity: 20, gifted: 1 },
      { quantity: 50, gifted: 3 },
    ],
    scratch_used_today: 0,
    scratch_total_spent: "0",
    scratch_expected_return_bps: 1800,
    scratch_winners: [],
    recent_scratch_cards: [],
    open_challenges: [],
    my_challenges: [],
    recent_settled: [],
    ...emptySicboOverview,
  }
}

it("quotes the gift pack and submits the pack quantity without drawing a card", async () => {
  buy.mockReset().mockResolvedValue({})
  draw.mockReset()
  const user = userEvent.setup()
  render(<ScratchTicketPanel overview={overview(0)} csrfToken="csrf" />)
  await user.click(screen.getByRole("button", { name: /50 张/ }))
  expect(screen.getByText("实得 53 张")).toBeVisible()
  expect(screen.getByText("50,000 魔力")).toBeVisible()
  await user.click(screen.getByRole("button", { name: "立即购买" }))
  expect(buy).toHaveBeenCalledWith({
    quantity: 50,
    expectedVersion: 2,
    csrfToken: "csrf",
    idempotencyKey: expect.any(String),
  })
  expect(draw).not.toHaveBeenCalled()
})

it("reveals a server result and stops automatic drawing without spending another card", async () => {
  buy.mockReset()
  draw.mockReset().mockResolvedValue({
    card: {
      id: "draw-result",
      price: 1000,
      prize: 1000,
      prize_label: "保底",
      prize_index: 1,
      reward_kind: "magic",
      purchased_at: "2026-12-01T10:00:00Z",
    },
  })
  const user = userEvent.setup()
  render(<ScratchTicketPanel overview={overview(3)} csrfToken="csrf" />)
  await user.click(screen.getByRole("button", { name: "自动刮卡" }))
  expect(await screen.findByRole("status")).toHaveTextContent("+1,000 魔力")
  await user.click(screen.getByRole("button", { name: "停止" }))
  await waitFor(
    () =>
      expect(screen.getByRole("button", { name: "自动刮卡" })).toBeEnabled(),
    { timeout: 2000 }
  )
  expect(draw).toHaveBeenCalledTimes(1)
  expect(buy).not.toHaveBeenCalled()
})

it("groups the prize preview with purchases and keeps the exact odds collapsed", async () => {
  const user = userEvent.setup()
  const data = overview(8)
  data.settings.scratch.prizes.push(
    { kind: "id", label: "纯色 ID 1 天", payout: 0, days: 1, weight: 50 },
    { kind: "id", label: "纯色 ID 7 天", payout: 0, days: 7, weight: 15 }
  )
  data.settings.scratch.prizes[0].weight -= 65
  render(<ScratchTicketPanel overview={data} csrfToken="csrf" />)

  const drawArea = within(screen.getByRole("region", { name: "刮卡区" }))
  const purchaseArea = within(
    screen.getByRole("region", { name: "购买刮刮卡" })
  )
  expect(drawArea.getByRole("heading", { name: "最近战绩" })).toBeVisible()
  expect(purchaseArea.getByText("1 / 7 天")).toBeVisible()
  expect(purchaseArea.getByText("0.15%")).not.toBeVisible()

  await user.click(purchaseArea.getByText("奖项概率与规则"))
  expect(purchaseArea.getByText("0.15%")).toBeVisible()
  expect(purchaseArea.getByText(/本次仍只消耗 1 张卡/)).toBeVisible()
})
