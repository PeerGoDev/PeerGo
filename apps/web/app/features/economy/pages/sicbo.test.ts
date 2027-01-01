import { readFileSync } from "node:fs"
import { afterEach, expect, it, vi } from "vitest"
import {
  emptySicboOverview,
  sicboSettings,
} from "~/features/economy/test-utils/sicbo-settings"

const html = readFileSync("public/sicbo.html", "utf8")
const roundId = "3c2385c0-6b81-451d-9910-6c40495bd4ed"

function gameData() {
  const now = Date.now()
  return {
    ...emptySicboOverview,
    settings: { games_enabled: true, sicbo: structuredClone(sicboSettings) },
    magic_balance: "8000",
    sicbo_current_round: {
      id: roundId,
      round_number: 24,
      opens_at: new Date(now).toISOString(),
      lock_at: new Date(now + 45_000).toISOString(),
      draw_at: new Date(now + 45_000).toISOString(),
      odds: { ...sicboSettings.odds, big_small_bps: 19230 },
    },
    sicbo_today_bets: 3,
    magic_tasks: [
      {
        code: "first",
        title: "<b>第一次</b>",
        description: "<i>下注</i>",
        state: "available",
      },
    ],
  }
}

afterEach(() => {
  vi.restoreAllMocks()
  document.body.replaceChildren()
})

async function boot(data: ReturnType<typeof gameData>) {
  const frame = document.createElement("iframe")
  document.body.append(frame)
  const doc = frame.contentDocument!
  doc.documentElement.innerHTML = html
  Object.defineProperty(doc, "hidden", { value: false, writable: true })
  const fetchMock = vi.fn(async (path: string, options: RequestInit) => {
    if (path === "/api/v1/session")
      return Response.json({
        user: { username: "player", id: "me" },
        csrf_token: "csrf",
      })
    if (options.method === "POST") {
      const bet = {
        ...JSON.parse(String(options.body)),
        user_id: "me",
        round_number: 24,
      }
      Object.assign(data.sicbo_current_round, { my_bet: bet })
      data.magic_balance = "7900"
      return Response.json({ bet, balance_after: data.magic_balance })
    }
    return Response.json(data)
  })
  const interval = vi.fn()
  // Exercise the shipped document script in an isolated DOM without running a real poll timer.
  const start = new Function(
    "document",
    "fetch",
    "setInterval",
    "setTimeout",
    doc.querySelector("script")!.textContent!
  )
  start(doc, fetchMock, interval, vi.fn())
  const element = (id: string) => doc.getElementById(id)!
  await vi.waitFor(() =>
    expect(
      element("gameStatus").hidden ||
        !element("gameStatus").textContent?.includes("正在加载")
    ).toBe(true)
  )
  return {
    doc,
    fetchMock,
    element,
    tick: interval.mock.calls[0]![0] as () => void,
  }
}

it("uses current round rules, sends the displayed round and refuses a second bet", async () => {
  const { doc, fetchMock, element } = await boot(gameData())
  expect(element("roundTiming")).toHaveTextContent("45 秒一期 · 开奖时封盘")
  expect(element("ruleSize")).toHaveTextContent("1.923 倍")
  expect(element("opts")).toHaveTextContent("×1.923")
  expect(element("remainBets")).toHaveTextContent("9")
  expect(element("rebateRate")).toHaveTextContent("25.5%")
  expect(element("rebateGroup")).toHaveAttribute("hidden")
  expect(element("growthTasks")).toHaveTextContent("<b>第一次</b>")
  expect(element("growthTasks").querySelector("b")).toBeNull()
  expect(doc.querySelector('[data-amt="10000"]')).toBeNull()
  const amount = element("amountInput") as HTMLInputElement
  amount.value = "10.5"
  element("btnBet").click()
  expect(fetchMock).toHaveBeenCalledTimes(2)
  amount.value = "100"
  element("btnBet").click()
  element("btnBet").click()
  await vi.waitFor(() => expect(element("myBet")).toHaveTextContent("100"))
  expect(element("btnBet")).toBeDisabled()
  const posts = fetchMock.mock.calls.filter(
    ([, init]) => init.method === "POST"
  )
  expect(posts).toHaveLength(1)
  const [path, init] = posts[0]!
  expect(path).toBe("/api/v1/me/magic-games/sicbo/bets")
  expect(init.headers).toMatchObject({
    "X-CSRF-Token": "csrf",
    "Idempotency-Key": expect.any(String),
  })
  expect(JSON.parse(String(init.body))).toEqual({
    round_id: roundId,
    bet_type: "big",
    amount: 100,
  })
})

it("keeps limits enforced on timer ticks and hides a disabled rebate", async () => {
  const data = gameData()
  data.settings.sicbo.rebate_bps = 0
  data.sicbo_today_bets = data.settings.sicbo.daily_bet_limit
  const { element, tick } = await boot(data)
  tick()
  expect(element("btnBet")).toBeDisabled()
  expect(element("rebateCard")).toHaveAttribute("hidden")
  expect(element("betHint")).toHaveTextContent("已用完")
})

it("keeps the actual claimed amount visible after eligibility or rate changes", async () => {
  const data = gameData()
  data.settings.sicbo.rebate_bps = 0
  data.settings.sicbo.rebate_workgroup_only = true
  data.sicbo_rebate = Object.assign({}, data.sicbo_rebate, {
    eligible: false,
    claimed: true,
    claimed_amount: "315",
  })
  const { element } = await boot(data)
  expect(element("rebateCard")).not.toHaveAttribute("hidden")
  expect(element("btnRebate")).toHaveTextContent("已领取 +315")
  expect(element("btnRebate")).toBeDisabled()
  expect(element("rebateGroup")).toHaveAttribute("hidden")
})

it("blocks betting at lock_at even when the next settings have a different lock window", async () => {
  const data = gameData()
  data.sicbo_current_round.lock_at = new Date(Date.now() - 1000).toISOString()
  const { element } = await boot(data)
  expect(element("btnBet")).toBeDisabled()
  expect(element("bannerWarn")).toHaveTextContent("已封盘")
})

it("does not open the standalone game when disabled", async () => {
  const data = gameData()
  data.settings.sicbo.enabled = false
  const { element, doc } = await boot(data)
  expect(element("gameStatus")).toHaveTextContent("关闭")
  expect(doc.querySelector(".wrap")).toHaveAttribute("hidden")
  expect(element("btnBet")).toBeDisabled()
})

it("pauses polling in the background and coalesces concurrent refreshes", async () => {
  const { doc, fetchMock, tick } = await boot(gameData())
  const now = Date.now()
  const clock = vi.spyOn(Date, "now").mockReturnValue(now + 10_000)
  tick()
  expect(fetchMock).toHaveBeenCalledTimes(2)
  Object.defineProperty(doc, "hidden", { value: true })
  clock.mockReturnValue(now + 16_000)
  tick()
  expect(fetchMock).toHaveBeenCalledTimes(2)
  Object.defineProperty(doc, "hidden", { value: false })
  doc.dispatchEvent(new Event("visibilitychange"))
  tick()
  expect(fetchMock).toHaveBeenCalledTimes(3)
})
