import { useEffect, useRef, useState } from "react"
import {
  CalendarCheckIcon,
  CrownIcon,
  GiftIcon,
  ScissorsIcon,
  SparklesIcon,
  TicketIcon,
  TrophyIcon,
} from "lucide-react"

import { Button } from "~/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "~/components/ui/card"
import { Spinner } from "~/components/ui/spinner"
import {
  isMagicRequestUncertain,
  type MagicGamesOverview,
  type ScratchCard,
  type ScratchPackQuantity,
  useBuyScratchPack,
  usePlayScratchCard,
} from "~/features/economy/api/magic-store.queries"
import { cn } from "~/lib/utils"
import { requestErrorDescription } from "~/shared/api/problem"
import { formatCompactDateTime } from "~/shared/formatters/date-time"
import { formatInteger } from "~/shared/formatters/integer"

import "./scratch-ticket-panel.css"

const prizeKinds = {
  none: "未中奖",
  magic: "魔力",
  makeup: "补签卡",
  id: "纯色 ID",
  vip: "VIP",
  medal: "永久勋章",
}

export function ScratchTicketPanel({
  overview,
  csrfToken,
}: {
  overview: MagicGamesOverview
  csrfToken: string
}) {
  const pool = overview.settings.scratch
  const packs = overview.scratch_pack_options
  const stockCap = overview.scratch_stock_cap
  const [quantity, setQuantity] = useState<ScratchPackQuantity>(20)
  const pack = packs.find((option) => option.quantity === quantity) ?? packs[0]
  const [result, setResult] = useState<ScratchCard>()
  const [runMode, setRunMode] = useState<"single" | "auto">()
  const [drawRequest, setDrawRequest] = useState<string>()
  const run = useRef<{ stopped: boolean; unmounted: boolean } | null>(null)
  const buying = useRef(false)
  const buy = useBuyScratchPack()
  const play = usePlayScratchCard()
  const stock = overview.scratch_stock ?? 0
  const limit = pool.daily_limit
  const used = overview.scratch_used_today
  const drawBudget = Math.min(stock, Math.max(0, limit - used))
  const enabled = overview.settings.games_enabled && pool.enabled
  const retryBuy =
    buy.isError && isMagicRequestUncertain(buy.error) && buy.variables
  const cost = pack.quantity * pool.price
  const purchaseBlocker =
    stock + pack.quantity + pack.gifted > stockCap
      ? "超过持有上限"
      : BigInt(overview.magic_balance) < BigInt(cost)
        ? "魔力不足"
        : undefined

  useEffect(
    () => () => {
      if (run.current) {
        run.current.stopped = true
        run.current.unmounted = true
      }
    },
    []
  )

  async function purchase() {
    if (
      buying.current ||
      run.current ||
      (!retryBuy && (!enabled || purchaseBlocker || drawRequest))
    )
      return
    buying.current = true
    try {
      await buy.mutateAsync(
        retryBuy || {
          csrfToken,
          quantity: pack.quantity,
          expectedVersion: overview.settings_version,
          idempotencyKey: crypto.randomUUID(),
        }
      )
    } catch {
      // The mutation exposes the server error and keeps the original request for retries.
    } finally {
      buying.current = false
    }
  }

  async function draw(automatic: boolean) {
    if (
      run.current ||
      buying.current ||
      retryBuy ||
      (!drawRequest && (!enabled || drawBudget < 1))
    )
      return
    const current = { stopped: false, unmounted: false }
    run.current = current
    setRunMode(automatic ? "auto" : "single")
    try {
      for (
        let index = 0;
        index < (automatic ? drawBudget : 1) && !current.stopped;
        index++
      ) {
        const idempotencyKey =
          (index === 0 && drawRequest) || crypto.randomUUID()
        try {
          const receipt = await play.mutateAsync({ csrfToken, idempotencyKey })
          if (current.unmounted) break
          setResult(receipt.card)
          setDrawRequest(undefined)
        } catch (error) {
          if (!current.unmounted)
            setDrawRequest(
              isMagicRequestUncertain(error) ? idempotencyKey : undefined
            )
          break
        }
        if (automatic && !current.stopped && index + 1 < drawBudget)
          await new Promise((resolve) => setTimeout(resolve, 700))
      }
    } finally {
      run.current = null
      if (!current.unmounted) setRunMode(undefined)
    }
  }

  const next = overview.scratch_next_pool
  const showHeldPool =
    next && JSON.stringify(next.prizes) !== JSON.stringify(pool.prizes)
  const winWeight = pool.prizes.reduce(
    (total, prize) => total + (prize.kind === "none" ? 0 : prize.weight),
    0
  )
  const magicReturn =
    pool.prizes.reduce(
      (total, prize) =>
        total + (prize.kind === "magic" ? prize.weight * prize.payout : 0),
      0
    ) /
    100 /
    pool.price
  const winnerRows = overview.scratch_winners ?? []
  const repeatWinners = winnerRows.length >= 5

  return (
    <div className="flex flex-col gap-4">
      <div className="grid gap-4 lg:grid-cols-[1.15fr_1fr]">
        <Card className="overflow-hidden border-violet-300/35 bg-gradient-to-br from-indigo-950 via-violet-950 to-[#211134] text-violet-50">
          <CardHeader>
            <div className="flex items-start justify-between gap-3">
              <div>
                <CardTitle className="text-2xl text-amber-200">
                  刮刮乐
                </CardTitle>
                <CardDescription className="mt-1 text-violet-200/85">
                  每次刮开消耗 1 张卡
                </CardDescription>
              </div>
              <SparklesIcon
                className="size-8 text-amber-300"
                aria-hidden="true"
              />
            </div>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <button
              type="button"
              onClick={() => void draw(false)}
              disabled={Boolean(
                runMode ||
                buy.isPending ||
                retryBuy ||
                (!drawRequest && (!enabled || drawBudget < 1))
              )}
              className="flex min-h-40 w-full flex-col items-center justify-center gap-2 rounded-xl border border-amber-200/45 bg-violet-900/45 px-4 py-5 text-center shadow-inner outline-offset-4 transition-colors hover:bg-violet-800/70 focus-visible:outline-2 focus-visible:outline-amber-200 disabled:cursor-default"
            >
              {play.isPending ? (
                <>
                  <Spinner className="size-7 text-amber-200" />
                  <span>开奖中</span>
                </>
              ) : result ? (
                <span
                  key={result.id}
                  className="scratch-result flex flex-col items-center gap-1"
                  role="status"
                >
                  <span className="text-lg font-semibold text-amber-200">
                    {result.prize_label}
                  </span>
                  <span className="text-sm text-violet-100">
                    {rewardDescription(result)}
                  </span>
                </span>
              ) : (
                <>
                  <ScissorsIcon
                    className="size-8 text-amber-200"
                    aria-hidden="true"
                  />
                  <span className="font-medium">
                    {drawBudget > 0 ? "点击刮开" : "购卡后开始刮卡"}
                  </span>
                </>
              )}
            </button>
            <div className="flex justify-between gap-2 text-sm tabular-nums">
              <span>
                今天 {used} / {limit} 张
              </span>
              <span>持有 {stock} 张</span>
            </div>
            <progress
              className="scratch-progress w-full"
              aria-label="今日刮卡进度"
              max={limit}
              value={used}
            />
            <div className="flex flex-wrap gap-2">
              <Button
                className="bg-amber-200 text-violet-950 hover:bg-amber-100"
                onClick={() => void draw(false)}
                disabled={Boolean(
                  runMode ||
                  buy.isPending ||
                  retryBuy ||
                  (!drawRequest && (!enabled || drawBudget < 1))
                )}
              >
                {drawRequest
                  ? "确认上次开奖"
                  : !enabled
                    ? "暂未开放"
                    : used >= limit
                      ? "今日已刮满"
                      : "刮一张"}
              </Button>
              {runMode === "auto" ? (
                <Button
                  className="border-violet-300/40 bg-violet-800/40 text-white hover:bg-violet-800"
                  variant="outline"
                  onClick={() => {
                    if (run.current) run.current.stopped = true
                  }}
                >
                  停止
                </Button>
              ) : (
                <Button
                  className="border-violet-300/40 bg-violet-800/40 text-white hover:bg-violet-800"
                  variant="outline"
                  onClick={() => void draw(true)}
                  disabled={Boolean(
                    runMode ||
                    buy.isPending ||
                    retryBuy ||
                    drawRequest ||
                    !enabled ||
                    drawBudget < 1
                  )}
                >
                  自动刮卡
                </Button>
              )}
            </div>
            {play.error && (
              <p className="text-sm text-rose-200" role="alert">
                {requestErrorDescription(play.error)}
              </p>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>购买刮刮卡</CardTitle>
            <CardDescription>
              余额 {formatInteger(overview.magic_balance)} 魔力 · 库存上限{" "}
              {stockCap} 张
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <div
              className="grid grid-cols-3 gap-2"
              role="group"
              aria-label="购卡档位"
            >
              {packs.map((option) => (
                <button
                  type="button"
                  key={option.quantity}
                  aria-pressed={pack.quantity === option.quantity}
                  disabled={Boolean(buy.isPending || retryBuy)}
                  onClick={() => setQuantity(option.quantity)}
                  className="rounded-lg border px-2 py-3 text-center text-sm aria-pressed:border-violet-500 aria-pressed:bg-violet-500/10"
                >
                  <span className="block font-semibold">
                    {option.quantity} 张
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {option.gifted > 0 ? `赠 ${option.gifted} 张` : "单张"}
                  </span>
                </button>
              ))}
            </div>
            <div className="flex items-end justify-between gap-2 rounded-lg bg-muted px-3 py-3">
              <div className="space-y-1 text-sm">
                <p>实得 {pack.quantity + pack.gifted} 张</p>
                <p className="text-xs text-muted-foreground">
                  每张 {formatInteger(pool.price)} 魔力
                </p>
              </div>
              <p className="text-xl font-semibold tabular-nums">
                {formatInteger(cost)} 魔力
              </p>
            </div>
            <Button
              onClick={() => void purchase()}
              disabled={Boolean(
                runMode ||
                buy.isPending ||
                (!retryBuy && (drawRequest || !enabled || purchaseBlocker))
              )}
            >
              {buy.isPending ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <TicketIcon data-icon="inline-start" />
              )}
              {retryBuy
                ? "确认上次购卡"
                : !enabled
                  ? "暂未开放"
                  : (purchaseBlocker ?? "立即购买")}
            </Button>
            {buy.error && (
              <p className="text-sm text-destructive" role="alert">
                {requestErrorDescription(buy.error)}
              </p>
            )}
            <p className="text-sm text-muted-foreground">
              累计消费 {formatInteger(overview.scratch_total_spent ?? "0")} 魔力
            </p>
          </CardContent>
        </Card>
      </div>

      <div className="grid gap-4 lg:grid-cols-[1.15fr_1fr]">
        <Card>
          <CardHeader>
            <CardTitle>奖项概率</CardTitle>
            <CardDescription>
              综合中奖率 {(winWeight / 100).toFixed(2)}% · 折算返率{" "}
              {(overview.scratch_expected_return_bps / 100).toFixed(2)}% ·
              基础魔力直返 {magicReturn.toFixed(2)}%
            </CardDescription>
          </CardHeader>
          <CardContent>
            <PrizeGrid pool={pool} />
            {showHeldPool ? (
              <details className="mt-3 rounded-lg border p-3">
                <summary className="cursor-pointer text-sm">
                  下一张库存卡的奖池
                </summary>
                <PrizeGrid pool={next} />
              </details>
            ) : null}
            <details className="mt-3 rounded-lg border p-3 text-sm">
              <summary className="cursor-pointer">规则与权益冲突</summary>
              <p className="mt-2 text-muted-foreground">
                赠卡计入每日上限，库存按购卡时的规则从早到晚使用。补签卡满 7
                张、纯色 ID 满 30 天或高阶样式有效、已有永久 VIP
                时，按该奖档折返魔力。已有万里挑一勋章时，从其余奖项重抽一次。
              </p>
            </details>
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>最近战绩</CardTitle>
          </CardHeader>
          <CardContent>
            {overview.recent_scratch_cards.length ? (
              <ul className="divide-y">
                {overview.recent_scratch_cards.slice(0, 6).map((card) => (
                  <li
                    key={card.id}
                    className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 py-2 text-sm"
                  >
                    <span className="font-medium">{card.prize_label}</span>
                    <span className="text-muted-foreground">
                      {rewardDescription(card)} ·{" "}
                      {formatCompactDateTime(card.purchased_at)}
                    </span>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-sm text-muted-foreground">暂无开奖记录。</p>
            )}
          </CardContent>
        </Card>
      </div>

      <Card className="border-amber-500/30">
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <TrophyIcon className="size-5 text-amber-600" />
            往期中奖者
          </CardTitle>
        </CardHeader>
        <CardContent>
          {winnerRows.length ? (
            <div
              className="scratch-winners overflow-x-auto"
              tabIndex={0}
              aria-label="中奖播报"
            >
              <div
                className={cn(
                  "flex w-max",
                  repeatWinners && "scratch-winners-track"
                )}
              >
                {Array.from({ length: repeatWinners ? 2 : 1 }, (_, copy) => (
                  <ul
                    key={copy}
                    className="flex gap-3 pr-3"
                    aria-hidden={copy > 0 || undefined}
                  >
                    {winnerRows.map((winner, index) => (
                      <li
                        key={index}
                        className={cn(
                          "rounded-lg border px-3 py-2 text-sm",
                          winner.reward_kind === "medal" &&
                            "border-amber-500/60 bg-amber-500/10 text-amber-800 dark:text-amber-200"
                        )}
                      >
                        <span className="font-medium">
                          {winner.username} · {winner.prize_label}
                        </span>
                        <span className="ml-2 text-xs text-muted-foreground">
                          {formatCompactDateTime(winner.drawn_at)}
                        </span>
                      </li>
                    ))}
                  </ul>
                ))}
              </div>
            </div>
          ) : (
            <p className="text-sm text-muted-foreground">暂无中奖记录。</p>
          )}
        </CardContent>
      </Card>
    </div>
  )
}

function PrizeGrid({
  pool,
}: {
  pool: MagicGamesOverview["settings"]["scratch"]
}) {
  const sorted = [...pool.prizes].sort(
    (left, right) =>
      Number(left.kind === "none") - Number(right.kind === "none") ||
      right.weight - left.weight
  )
  return (
    <ul className="grid grid-cols-2 gap-2 sm:grid-cols-3">
      {sorted.map((prize, index) => (
        <li
          key={index}
          className={cn(
            "flex min-w-0 flex-col gap-1.5 rounded-lg border border-violet-500/20 bg-violet-500/5 p-3 text-sm",
            prize.kind === "none" &&
              "col-span-full flex-row items-center justify-between border-border bg-muted/20 text-muted-foreground",
            prize.kind === "medal" &&
              "col-span-full items-center border-amber-500/45 bg-gradient-to-r from-amber-500/10 via-violet-500/10 to-amber-500/10 text-center"
          )}
        >
          <span className="font-semibold">{prize.label}</span>
          {prize.kind !== "none" && (
            <span className="inline-flex items-center gap-1">
              {prize.kind === "medal" ? (
                <TrophyIcon className="size-4 text-amber-600" />
              ) : prize.kind === "vip" ? (
                <CrownIcon className="size-4" />
              ) : prize.kind === "makeup" ? (
                <CalendarCheckIcon className="size-4" />
              ) : prize.kind === "id" ? (
                <GiftIcon className="size-4" />
              ) : null}
              {prize.kind === "magic"
                ? `${formatInteger(prize.payout)} 魔力`
                : prize.kind
                  ? `${prizeKinds[prize.kind]}${prize.days ? ` ${prize.days} 天` : ""}`
                  : "—"}
            </span>
          )}
          <span className="font-mono text-xs text-muted-foreground tabular-nums">
            {(prize.weight / 100).toFixed(2)}%
          </span>
        </li>
      ))}
    </ul>
  )
}

function rewardDescription(card: ScratchCard) {
  if (card.prize > 0) return `+${formatInteger(card.prize)} 魔力`
  if (card.reward_until)
    return `有效至 ${formatCompactDateTime(card.reward_until)}`
  if (card.reward_kind === "medal") return "永久勋章已到账"
  if (card.reward_kind === "makeup") return "补签卡已到账"
  return "谢谢参与"
}
