import { render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { expect, it, vi } from "vitest"

import type { MagicGamesOverview } from "~/features/economy/api/magic-store.queries"
import { ScratchTicketPanel } from "~/features/economy/components/scratch-ticket-panel"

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
