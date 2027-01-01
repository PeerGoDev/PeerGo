import { expect, test } from "@playwright/test"

import { mockPublicApi, session } from "./support/mock-api"

const { user: player, csrf_token: csrf } = session
const roundId = "0198f20a-6da8-7e51-9c64-222222222222"
const odds = {
  big_small_bps: 18600,
  triple_any_bps: 52000,
  straight_any_bps: 38000,
  number_triple_bps: 95000,
  number_straight_bps: 63000,
  number_other_bps: 58000,
}

test("骰宝使用当期赔率和期号，下注后同步余额且不能重复下注", async ({
  page,
}) => {
  const errors: Error[] = []
  page.on("pageerror", (error) => errors.push(error))
  await mockPublicApi(page)
  await page.route("**/api/v1/session", (route) =>
    route.fulfill({ json: session })
  )
  const start = Date.now()
  const bet = {
    id: "0198f20a-6da8-7e51-9c64-333333333333",
    user_id: player.id,
    username: player.username,
    round_id: roundId,
    round_number: 42,
    bet_type: "big",
    amount: "25",
    odds_bps: odds.big_small_bps,
    placed_at: new Date(start).toISOString(),
  }
  let count = 0
  const games = "**/api/v1/me/magic-games"
  await page.route(games, (route) =>
    route.fulfill({
      json: {
        settings: {
          games_enabled: true,
          sicbo: {
            enabled: true,
            round_seconds: 90,
            lock_seconds: 7,
            minimum_bet: 10,
            maximum_bet: 50,
            daily_bet_limit: 11,
            odds: { ...odds, big_small_bps: 19500 },
            rebate_bps: 0,
            rebate_workgroup_only: false,
          },
        },
        magic_balance: count ? "975" : "1000",
        sicbo_today_bets: count,
        sicbo_current_round: {
          id: roundId,
          round_number: 42,
          status: "open",
          opens_at: new Date(start).toISOString(),
          lock_at: new Date(start + 55000).toISOString(),
          draw_at: new Date(start + 60000).toISOString(),
          odds,
          my_bet: count ? bet : undefined,
        },
        sicbo_recent_bets: count ? [bet] : [],
        sicbo_recent_rounds: [],
        magic_tasks: [],
      },
    })
  )
  await page.route(games + "/sicbo/bets", (route) => {
    count++
    return route.fulfill({
      status: 201,
      json: { bet, balance_after: "975" },
    })
  })

  await page.goto("/games?tab=sicbo")
  await expect(page.getByRole("tab", { name: "骰宝" })).toBeVisible()
  const frame = page.frameLocator('iframe[title="骰宝"]')
  await expect(frame.locator("#roundNo")).toHaveText("#42")
  await expect(frame.locator("#roundTiming")).toContainText("提前 5 秒封盘")
  await expect(frame.locator("#dailyBadge")).toContainText("11")
  await expect(frame.locator("#opts")).toContainText("×1.86")
  const input = frame.getByLabel("投注金额")
  await expect(input).toHaveAttribute("min", "10")
  await expect(input).toHaveAttribute("max", "50")
  const overflow = await frame
    .locator("html")
    .evaluate((root) => root.scrollWidth > root.clientWidth + 1)
  expect(overflow).toBe(false)
  await input.fill("25")
  const request = page.waitForRequest(games + "/sicbo/bets")
  const submit = frame.getByRole("button", { name: "立即投注" })
  await submit.click()
  const posted = await request
  expect(posted.method()).toBe("POST")
  expect(posted.headers()["x-csrf-token"]).toBe(csrf)
  expect(posted.headers()["idempotency-key"]).toMatch(/^[a-f0-9-]{36}$/i)
  expect(posted.postDataJSON()).toEqual({
    round_id: roundId,
    bet_type: "big",
    amount: 25,
  })
  await expect(frame.locator("#magic")).toHaveText("975")
  await expect(page.getByText("975", { exact: true })).toBeVisible()
  await expect(submit).toBeDisabled()
  expect(count).toBe(1)
  expect(errors).toEqual([])
})
