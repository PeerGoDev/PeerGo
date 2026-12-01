import { useEffect, useRef, useState } from "react"
import { AwardIcon, CrownIcon } from "lucide-react"

import { Button } from "~/components/ui/button"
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
  const drawBlocked = Boolean(
    runMode ||
    buy.isPending ||
    retryBuy ||
    (!drawRequest && (!enabled || drawBudget < 1))
  )

  return (
    <div className="scratch-board">
      <div className="scratch-layout">
        <section className="scratch-card" aria-labelledby="scratch-draw-title">
          <header className="scratch-heading">
            <h2 id="scratch-draw-title">刮卡区</h2>
            <p>点击刮卡区域刮开涂层 · 每次消耗 1 张刮刮卡</p>
          </header>

          <button
            type="button"
            className="scratch-stage"
            disabled={drawBlocked}
            onClick={() => void draw(false)}
          >
            <span className="scratch-ticket">
              {play.isPending ? (
                <span className="scratch-ticket-content">
                  <Spinner className="size-6" />
                  开奖中
                </span>
              ) : result ? (
                <span
                  key={result.id}
                  className="scratch-ticket-content scratch-result"
                  role="status"
                >
                  <strong>{result.prize_label}</strong>
                  <span>{rewardDescription(result)}</span>
                </span>
              ) : (
                <span className="scratch-cover">
                  <strong aria-hidden="true">SCRATCH</strong>
                  <span>{drawRequest ? "确认上次开奖" : "点击刮开"}</span>
                </span>
              )}
            </span>
            <span className="scratch-stage-count">
              当前有 {stock} 张卡 · 今日已刮 {used}/{limit}
            </span>
          </button>

          <div className="scratch-progress-caption">
            <span>
              今日进度 <strong>{used}</strong> / {limit} 张
            </span>
            <span>
              持有刮刮卡 <strong>{stock}</strong> 张
            </span>
          </div>
          <progress
            className="scratch-progress"
            aria-label="今日刮卡进度"
            max={limit}
            value={used}
          />
          <div className="scratch-controls">
            <Button
              variant="outline"
              className="scratch-primary"
              onClick={() => void draw(false)}
              disabled={drawBlocked}
            >
              {drawRequest
                ? "确认上次开奖"
                : !enabled
                  ? "暂未开放"
                  : used >= limit
                    ? "今日已刮满"
                    : "刮一张"}
            </Button>
            <Button
              variant="outline"
              className="scratch-secondary"
              onClick={() => void draw(true)}
              disabled={drawBlocked || Boolean(drawRequest)}
            >
              自动刮卡
            </Button>
            <Button
              variant="outline"
              className="scratch-secondary"
              disabled={runMode !== "auto"}
              onClick={() => {
                if (run.current) run.current.stopped = true
              }}
            >
              停止
            </Button>
          </div>
          {play.error && (
            <p className="scratch-error" role="alert">
              {requestErrorDescription(play.error)}
            </p>
          )}

          <div className="scratch-section">
            <h3>最近战绩</h3>
            {overview.recent_scratch_cards.length ? (
              <ul className="scratch-history">
                {overview.recent_scratch_cards.slice(0, 6).map((card) => (
                  <li
                    key={card.id}
                    title={formatCompactDateTime(card.purchased_at)}
                  >
                    <strong>{card.prize_label}</strong> ·{" "}
                    {rewardDescription(card)}
                  </li>
                ))}
              </ul>
            ) : (
              <p className="scratch-empty">暂无开奖记录</p>
            )}
          </div>
        </section>

        <section
          className="scratch-card scratch-purchase"
          aria-labelledby="scratch-buy-title"
        >
          <header className="scratch-heading">
            <h2 id="scratch-buy-title">购买刮刮卡</h2>
            <p>
              单价 {formatInteger(pool.price)} 魔力/张 · 每日限刮 {limit}{" "}
              张（含赠卡）
            </p>
          </header>
          <div className="scratch-packs" role="group" aria-label="购卡档位">
            {packs.map((option) => (
              <button
                type="button"
                key={option.quantity}
                aria-pressed={pack.quantity === option.quantity}
                disabled={Boolean(buy.isPending || retryBuy)}
                onClick={() => setQuantity(option.quantity)}
              >
                <strong>{option.quantity} 张</strong>
                <span>
                  {option.gifted > 0 ? "赠 " + option.gifted + " 张" : "无赠送"}
                </span>
              </button>
            ))}
          </div>
          <div className="scratch-quote">
            <div>
              <p>应付魔力</p>
              <p>实得 {pack.quantity + pack.gifted} 张</p>
            </div>
            <strong>{formatInteger(cost)} 魔力</strong>
          </div>
          <Button
            variant="outline"
            className="scratch-primary scratch-buy"
            onClick={() => void purchase()}
            disabled={Boolean(
              runMode ||
              buy.isPending ||
              (!retryBuy && (drawRequest || !enabled || purchaseBlocker))
            )}
          >
            {buy.isPending && <Spinner data-icon="inline-start" />}
            {retryBuy
              ? "确认上次购卡"
              : !enabled
                ? "暂未开放"
                : (purchaseBlocker ?? "立即购买")}
          </Button>
          {buy.error && (
            <p className="scratch-error" role="alert">
              {requestErrorDescription(buy.error)}
            </p>
          )}
          <p className="scratch-wallet">
            累计消费{" "}
            <strong>
              {formatInteger(overview.scratch_total_spent ?? "0")}
            </strong>{" "}
            魔力
          </p>

          <div className="scratch-section">
            <h3>奖品一览</h3>
            <PrizePreview prizes={pool.prizes} />
          </div>

          <details className="scratch-rules">
            <summary>奖项概率与规则</summary>
            <div className="scratch-rule-content">
              <p>
                综合中奖率 {(winWeight / 100).toFixed(2)}% · 折算返率{" "}
                {(overview.scratch_expected_return_bps / 100).toFixed(2)}% ·
                魔力直返 {magicReturn.toFixed(2)}%
              </p>
              <PrizeOdds prizes={pool.prizes} />
              {showHeldPool && (
                <details className="scratch-held">
                  <summary>下一张库存卡的奖池</summary>
                  <PrizeOdds prizes={next.prizes} />
                </details>
              )}
              <p>
                最多持有 {stockCap}{" "}
                张卡。赠卡计入每日上限，库存按购卡时的规则从早到晚使用。
                补签卡满 7 张、纯色 ID 满 30 天或高阶样式有效、已有永久 VIP
                时，按该奖档折返魔力。
                已有万里挑一勋章又抽中时，系统会从其余奖项中重抽一次，本次仍只消耗
                1 张卡。
              </p>
            </div>
          </details>
        </section>
      </div>

      <section
        className="scratch-winner-section"
        aria-labelledby="scratch-winner-title"
      >
        <header>
          <h3 id="scratch-winner-title">往期中奖者</h3>
          {repeatWinners && <p className="scratch-motion-note">悬停暂停</p>}
        </header>
        {winnerRows.length ? (
          <div className="scratch-winners" tabIndex={0} aria-label="中奖播报">
            <div
              className={cn(
                "scratch-winner-track",
                repeatWinners && "is-scrolling"
              )}
            >
              {Array.from({ length: repeatWinners ? 2 : 1 }, (_, copy) => (
                <ul key={copy} aria-hidden={copy > 0 || undefined}>
                  {winnerRows.map((winner, index) => (
                    <li
                      key={index}
                      data-kind={winner.reward_kind}
                      title={formatCompactDateTime(winner.drawn_at)}
                    >
                      <span
                        className="scratch-winner-avatar"
                        aria-hidden="true"
                      >
                        {Array.from(winner.username)[0]}
                      </span>
                      <span>
                        <strong>{winner.username}</strong>
                        <small>
                          抽中 <b>{winner.prize_label}</b>
                        </small>
                      </span>
                    </li>
                  ))}
                </ul>
              ))}
            </div>
          </div>
        ) : (
          <p className="scratch-empty">暂无中奖记录</p>
        )}
      </section>
    </div>
  )
}

type ScratchPrize = MagicGamesOverview["settings"]["scratch"]["prizes"][number]

const prizeSymbols: Record<string, string> = {
  保底: "保",
  小赚: "赚",
  丰收: "丰",
  暴击: "击",
}

function PrizePreview({ prizes }: { prizes: ScratchPrize[] }) {
  const rewards = prizes.filter(
    (prize) => prize.kind !== "none" && prize.weight > 0
  )
  const ids = rewards.filter((prize) => prize.kind === "id")
  const idDays = [
    ...new Set(ids.flatMap((prize) => (prize.days ? [prize.days] : []))),
  ].sort((left, right) => left - right)
  const displayed = rewards.filter(
    (prize) => prize.kind !== "id" || prize === ids[0]
  )

  return (
    <ul className="scratch-prizes">
      {displayed.map((prize, index) => (
        <li key={index} data-kind={prize.kind} data-prize={prize.label}>
          <span className="scratch-prize-icon" aria-hidden="true">
            {prize.kind === "medal" ? (
              <AwardIcon />
            ) : prize.kind === "vip" ? (
              <CrownIcon />
            ) : prize.kind === "makeup" ? (
              "签"
            ) : prize.kind === "id" ? (
              "色"
            ) : (
              (prizeSymbols[prize.label] ?? Array.from(prize.label)[0])
            )}
          </span>
          <span>
            <strong>{prize.kind === "id" ? "纯色 ID" : prize.label}</strong>
            <small>
              {prize.kind === "magic"
                ? formatInteger(prize.payout) + " 魔力"
                : prize.kind === "medal"
                  ? "永久勋章"
                  : prize.kind === "makeup"
                    ? "上限 7 张"
                    : prize.kind === "id" && idDays.length
                      ? idDays.join(" / ") + " 天"
                      : prize.kind === "vip"
                        ? "VIP 权益"
                        : null}
            </small>
          </span>
        </li>
      ))}
    </ul>
  )
}

function PrizeOdds({ prizes }: { prizes: ScratchPrize[] }) {
  const sorted = [...prizes].sort(
    (left, right) =>
      Number(left.kind === "none") - Number(right.kind === "none") ||
      right.weight - left.weight
  )
  return (
    <ul className="scratch-odds">
      {sorted.map((prize, index) => (
        <li key={index} data-kind={prize.kind}>
          <span>
            <strong>{prize.label}</strong>
            {prize.kind !== "none" && (
              <small>
                {prize.kind === "magic"
                  ? formatInteger(prize.payout) + " 魔力"
                  : prize.kind
                    ? `${prizeKinds[prize.kind]}${prize.days ? ` ${prize.days} 天` : ""}`
                    : "—"}
              </small>
            )}
          </span>
          <span>{(prize.weight / 100).toFixed(2)}%</span>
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
