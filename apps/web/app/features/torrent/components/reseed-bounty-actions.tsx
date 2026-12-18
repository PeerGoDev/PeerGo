import { useState } from "react"
import { CoinsIcon } from "lucide-react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { Button } from "~/components/ui/button"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "~/components/ui/alert-dialog"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "~/components/ui/dialog"
import { Input } from "~/components/ui/input"
import { useWebSession } from "~/features/auth/api/session.mutations"
import { useCapabilities } from "~/features/authz/api/capabilities.queries"
import {
  useStaffCapabilities,
  useStaffSession,
} from "~/features/staff/api/staff-session.mutations"
import { hasCapability } from "~/features/staff/model/capability"
import type { components } from "~/generated/api"
import { apiClient } from "~/shared/api/client"
import { ApiProblemError, requestErrorDescription } from "~/shared/api/problem"
import { formatCompactDateTime } from "~/shared/formatters/date-time"
import { formatInteger } from "~/shared/formatters/integer"

export type Bounty = components["schemas"]["ReseedBountyOffer"]
export type Rescue = components["schemas"]["ZeroSeedRescue"]
type Policy = components["schemas"]["ReseedBountyPolicy"]
const bountyKey = ["reseed-bounties"]

export function useReseedBountyList(
  userId: string | undefined,
  torrentIds?: number[]
) {
  return useQuery({
    queryKey: [...bountyKey, userId, torrentIds ?? null],
    enabled:
      Boolean(userId) && (torrentIds === undefined || torrentIds.length > 0),
    staleTime: 15_000,
    queryFn: async () => {
      const { data, response, error } = await apiClient.GET(
        "/api/v1/me/reseed-bounties",
        {
          params: { query: { torrent_ids: torrentIds } },
        }
      )
      if (!response.ok || !data)
        throw new ApiProblemError(response.status, error)
      return data
    },
  })
}

export function useBountySession() {
  const web = useWebSession()
  const capabilities = useCapabilities(web.data?.user.id)
  const staff = useStaffSession(
    hasCapability(capabilities.data, "staff.session.create.self")
  )
  const staffCapabilities = useStaffCapabilities(staff.data?.user.id)
  return {
    userId: web.data?.user.id,
    csrfToken: web.data?.csrf_token,
    officialToken: hasCapability(
      staffCapabilities.data,
      "economy.seedingreward.policy.issue"
    )
      ? staff.data?.csrf_token
      : undefined,
  }
}

export function TorrentReseedBounty({
  torrentId,
  sizeBytes,
}: {
  torrentId: number
  sizeBytes: number
}) {
  const session = useWebSession()
  const list = useReseedBountyList(session.data?.user.id, [torrentId])
  if (!session.data?.csrf_token || !list.data?.policy) return null
  return (
    <ReseedBountyActions
      torrentId={torrentId}
      sizeBytes={sizeBytes}
      policy={list.data.policy}
      offer={list.data.items[0]}
      csrfToken={session.data.csrf_token}
    />
  )
}

export function ReseedBountyActions({
  torrentId,
  sizeBytes,
  policy,
  offer,
  csrfToken,
  officialToken,
}: {
  torrentId: number
  sizeBytes: number
  policy: Policy
  offer?: Bounty
  csrfToken: string
  officialToken?: string
}) {
  const client = useQueryClient()
  const pool = useQuery({
    queryKey: ["reseed-bounty-pool"],
    enabled: Boolean(officialToken) && policy.official_bounty_enabled,
    staleTime: 15_000,
    retry: false,
    queryFn: async () => {
      const { data, response } = await apiClient.GET(
        "/api/v1/admin/settings/reseed-bounties"
      )
      if (!response.ok || !data) return null
      return data
    },
  })
  const [open, setOpen] = useState(false)
  const [amount, setAmount] = useState("")
  const [official, setOfficial] = useState(false)
  const [requestID, setRequestID] = useState<string>()
  const [message, setMessage] = useState("")
  const gross = Number(amount)
  const fee = Math.floor((gross * policy.fee_percent) / 100)
  const validAmount =
    Number.isSafeInteger(gross) && gross > 0 && gross <= policy.maximum_magic
  const example = policy.suggested_amounts.find(
    (band) => band.upper_gib === 0 || sizeBytes < band.upper_gib * 1024 ** 3
  )
  const selectedSeedingHours = official
    ? policy.official_seeding_hours
    : policy.seeding_hours
  const selectedContinuationDays = official
    ? policy.official_continuation_days
    : policy.continuation_days
  const refresh = () => client.invalidateQueries({ queryKey: bountyKey })
  const publish = useMutation({
    mutationFn: async (id: string) => {
      if (official && !officialToken) {
        throw new ApiProblemError(401, {
          status: 401,
          code: "session_required",
          title: "后台会话已失效",
          detail: "后台会话已失效，请重新登录后台。",
        })
      }
      const body = { request_id: id, torrent_id: torrentId, amount: gross }
      const result =
        official && officialToken
          ? await apiClient.POST("/api/v1/admin/reseed-bounties", {
              params: { header: { "X-CSRF-Token": officialToken } },
              body,
            })
          : await apiClient.POST("/api/v1/me/reseed-bounties", {
              params: { header: { "X-CSRF-Token": csrfToken } },
              body,
            })
      if (!result.response.ok)
        throw new ApiProblemError(result.response.status, result.error)
    },
    onSuccess: async () => {
      setOpen(false)
      setRequestID(undefined)
      setMessage("悬赏已发布，魔力已冻结。")
      await refresh()
    },
  })
  const accept = useMutation({
    mutationFn: async (id: string) => {
      const { response, error } = await apiClient.POST(
        "/api/v1/me/reseed-bounties/{bounty_id}/accept",
        {
          params: {
            path: { bounty_id: id },
            header: { "X-CSRF-Token": csrfToken },
          },
        }
      )
      if (!response.ok) throw new ApiProblemError(response.status, error)
    },
    onSuccess: async () => {
      setMessage("已接单，请开始做种。")
      await refresh()
    },
  })

  return (
    <div className="flex flex-col items-stretch gap-1.5">
      {offer ? (
        <>
          {offer.my_claim === "accepted" ? (
            <span className="text-xs text-muted-foreground">
              已接单 · {offer.my_hours}/
              {offer.seeding_hours + offer.continuation_days * 24} 小时
            </span>
          ) : policy.enabled &&
            offer.state === "open" &&
            !offer.my_claim &&
            Date.parse(offer.accept_until) > Date.now() ? (
            <Button
              size="sm"
              variant="soft"
              className="w-full font-semibold"
              disabled={accept.isPending}
              onClick={() => accept.mutate(offer.id)}
            >
              {accept.isPending ? "领取中…" : "接任务"}
            </Button>
          ) : null}
          <span className="text-xs text-muted-foreground">
            {offer.channel === "official" ? "官方悬赏" : "个人悬赏"} · 做种{" "}
            {offer.seeding_hours} 小时
            {offer.continuation_days > 0
              ? `，续保 ${offer.continuation_days} 天`
              : ""}{" "}
            · 到账 {formatInteger(offer.payout)} 魔力
          </span>
        </>
      ) : policy.enabled ? (
        <Dialog
          open={open}
          onOpenChange={(next) => {
            if (!publish.isPending) setOpen(next)
          }}
        >
          <DialogTrigger
            render={
              <Button
                size="sm"
                variant="outline"
                className="w-full border-warning/40 bg-warning/12 font-semibold text-warning-foreground hover:bg-warning/20"
              />
            }
          >
            <CoinsIcon className="size-4" />
            发布个人悬赏
          </DialogTrigger>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>发布补种悬赏</DialogTitle>
              <DialogDescription>
                连续做种满 {selectedSeedingHours} 小时
                {selectedContinuationDays > 0
                  ? `并续保 ${selectedContinuationDays} 天`
                  : ""}
                后结算。手续费只在结算成功时收取，从悬赏额内扣，优先注入官方补种奖金池，用于给更多
                0 做种种子发布官方悬赏、奖励补种的人；发布后{" "}
                {policy.acceptance_days}{" "}
                天无人接单或保种未达标，冻结金额全额退回，不收手续费。
              </DialogDescription>
            </DialogHeader>
            <form
              className="grid gap-4"
              onSubmit={(event) => {
                event.preventDefault()
                if (!validAmount || publish.isPending) return
                const id = requestID ?? crypto.randomUUID()
                setRequestID(id)
                publish.mutate(id)
              }}
            >
              {officialToken && policy.official_bounty_enabled ? (
                <div className="grid gap-1">
                  <label className="flex items-center gap-2 text-sm">
                    <input
                      type="checkbox"
                      checked={official}
                      disabled={publish.isPending}
                      onChange={(event) => {
                        setOfficial(event.target.checked)
                        setRequestID(undefined)
                      }}
                    />
                    由官方奖金池出资（管理员）
                  </label>
                  {pool.data ? (
                    <p className="text-xs text-muted-foreground">
                      官方奖金池当前可用 {formatInteger(pool.data.pool_balance)}{" "}
                      魔力，已冻结 {formatInteger(pool.data.pool_reserved)}{" "}
                      魔力，上限 {formatInteger(policy.pool_maximum_magic)}{" "}
                      魔力。
                    </p>
                  ) : null}
                </div>
              ) : null}
              <label className="grid gap-1 text-sm">
                悬赏金额（魔力）
                <Input
                  type="number"
                  min={1}
                  max={policy.maximum_magic}
                  required
                  disabled={publish.isPending}
                  value={amount}
                  onChange={(event) => {
                    setAmount(event.target.value)
                    setRequestID(undefined)
                  }}
                />
                {example ? (
                  <span className="text-xs text-muted-foreground">
                    此体积参考 {formatInteger(example.minimum)}–
                    {formatInteger(example.maximum)} 魔力
                  </span>
                ) : null}
              </label>
              {validAmount ? (
                <p className="text-xs text-muted-foreground">
                  {official ? (
                    <>
                      由官方奖金池出资 {formatInteger(gross)}{" "}
                      魔力，你的魔力余额不变。结算成功时接单人实得{" "}
                      {formatInteger(gross - fee)} 魔力，剩余{" "}
                      {formatInteger(fee)} 魔力（{policy.fee_percent}
                      %）留在奖金池继续轮转；奖金池达到上限后的溢出部分销毁。
                    </>
                  ) : (
                    <>
                      发布时全额冻结 {formatInteger(gross)}{" "}
                      魔力。结算成功时，其中手续费 {formatInteger(fee)} 魔力（
                      {policy.fee_percent}
                      %）从悬赏额内扣，优先注入官方补种奖金池，用于给更多 0
                      做种种子发布官方悬赏、奖励补种的人；接单人实得{" "}
                      {formatInteger(gross - fee)}{" "}
                      魔力。奖金池达到上限后的溢出部分销毁。
                      {policy.acceptance_days} 天无人接单或保种未达标，
                      {formatInteger(gross)} 魔力全额退回，不收手续费。
                    </>
                  )}
                </p>
              ) : null}
              {publish.error ? (
                <p role="alert" className="text-sm text-destructive">
                  {requestErrorDescription(publish.error)}
                </p>
              ) : null}
              <DialogFooter>
                <Button
                  type="submit"
                  disabled={
                    !validAmount ||
                    publish.isPending ||
                    (official && !officialToken)
                  }
                >
                  确认发布
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>
      ) : null}
      {message ? (
        <p role="status" className="text-xs">
          {message}
        </p>
      ) : null}
      {accept.error ? (
        <p role="alert" className="text-xs text-destructive">
          {requestErrorDescription(accept.error)}
        </p>
      ) : null}
    </div>
  )
}

export function BountySummary({ offer }: { offer: Bounty }) {
  const status =
    offer.state === "paid"
      ? "已结算"
      : offer.state === "refunded"
        ? "已退款"
        : "进行中"
  return (
    <p className="text-sm text-muted-foreground">
      {status} · {formatInteger(offer.amount)} 魔力 · {offer.claims} 人接单
      {offer.state === "open"
        ? ` · 接单截止 ${formatCompactDateTime(offer.accept_until)}`
        : ""}
      {offer.my_claim === "accepted"
        ? ` · 已核实 ${offer.my_hours}/${offer.seeding_hours + offer.continuation_days * 24} 小时`
        : ""}
      {offer.my_claim === "failed" ? " · 保种未达标" : ""}
      {offer.my_claim === "won"
        ? ` · 已到账 ${formatInteger(offer.payout)} 魔力`
        : ""}
      {offer.self_claim ? " · 自悬自接" : ""}
    </p>
  )
}

export function ZeroSeedRescueAction({
  torrentId,
  csrfToken,
  policy,
  renew = false,
}: {
  torrentId: number
  csrfToken: string
  policy: Policy
  renew?: boolean
}) {
  const client = useQueryClient()
  const [confirmOpen, setConfirmOpen] = useState(false)
  const claim = useMutation({
    mutationFn: async () => {
      const { response, error } = await apiClient.POST(
        "/api/v1/me/zero-seed-rescues/{torrent_id}/claim",
        {
          params: {
            path: { torrent_id: torrentId },
            header: { "X-CSRF-Token": csrfToken },
          },
        }
      )
      if (!response.ok) throw new ApiProblemError(response.status, error)
    },
    onSuccess: () => {
      setConfirmOpen(false)
      client.invalidateQueries({ queryKey: bountyKey })
    },
    onError: (error) => {
      // 竞态：页面打开后别人抢先认领，刷新一次让按钮变成「某人已认领」。
      if (error instanceof ApiProblemError && error.status === 409) {
        client.invalidateQueries({ queryKey: bountyKey })
      }
    },
  })
  const graceDays = Math.round(policy.rescue_idle_grace_hours / 24)
  return (
    <div className="grid gap-1">
      <Button
        size="sm"
        variant="actionSuccess"
        className="w-full"
        disabled={claim.isPending || claim.isSuccess}
        onClick={() => setConfirmOpen(true)}
      >
        {claim.isSuccess
          ? "已认领"
          : renew
            ? "再次认领本种子"
            : "认领 0 种救援"}
      </Button>
      <AlertDialog open={confirmOpen} onOpenChange={setConfirmOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>认领前请确认</AlertDialogTitle>
            <AlertDialogDescription>
              0
              种救援需要你实际下载并持续做种，不是点一下就算完成。请先看清规则。
            </AlertDialogDescription>
          </AlertDialogHeader>

          <div className="grid gap-3 text-sm">
            <div className="grid gap-1">
              <p className="font-medium">怎么做才能拿到奖励</p>
              <p className="text-muted-foreground">
                认领后 {policy.rescue_window_days} 天窗口内，累计做种满{" "}
                {policy.rescue_first_hours} 小时得{" "}
                {formatInteger(policy.rescue_first_magic)} 魔力，满{" "}
                {policy.rescue_top_hours} 小时得{" "}
                {formatInteger(policy.rescue_top_magic)} 魔力，到期自动结算。
              </p>
            </div>

            <div className="rounded-md border border-warning/40 bg-warning/10 p-3">
              <p className="font-medium text-warning-foreground">
                如果一直不做种会怎样
              </p>
              <ul className="mt-1.5 list-disc space-y-1 pl-5 text-muted-foreground">
                <li>
                  认领后 {policy.rescue_idle_grace_hours} 小时（约 {graceDays}{" "}
                  天）内没有任何做种记录，任务会自动作废，本次不发奖励。
                </li>
                <li>作废后这颗种子 30 天内你不能再次认领，其他人可以接手。</li>
                {policy.rescue_ban_after_cancels > 0 ? (
                  <li>
                    30 天内累计作废达 {policy.rescue_ban_after_cancels}{" "}
                    次，将暂停你的救援认领资格。
                  </li>
                ) : null}
              </ul>
            </div>

            <p className="text-xs text-muted-foreground">
              每人 30 天内最多认领 {policy.rescue_monthly_limit} 个 0 种救援
              （保种组等用户组额度更高）。窗口内请保持做种，中途长时间停做可能达不到奖励档位。
            </p>

            {claim.error ? (
              <p
                role="alert"
                title={
                  claim.error instanceof ApiProblemError
                    ? claim.error.requestId
                    : undefined
                }
                className="text-xs whitespace-normal text-destructive"
              >
                {claim.error instanceof ApiProblemError
                  ? claim.error.code === "zero_seed_rescue_claimed"
                    ? "刚被其他用户抢先认领了，刷新页面可查看认领人。"
                    : claim.error.detail?.trim() || claim.error.message
                  : requestErrorDescription(claim.error)}
              </p>
            ) : null}
          </div>

          <AlertDialogFooter>
            <AlertDialogCancel disabled={claim.isPending}>
              再想想
            </AlertDialogCancel>
            <AlertDialogAction
              type="button"
              disabled={claim.isPending}
              onClick={() => claim.mutate()}
            >
              {claim.isPending ? "正在认领…" : "我已了解，确认认领"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      {claim.error && !confirmOpen ? (
        <p
          role="alert"
          className="max-w-64 text-xs whitespace-normal text-destructive"
        >
          {requestErrorDescription(claim.error)}
        </p>
      ) : null}
    </div>
  )
}
