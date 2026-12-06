import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { Button } from "~/components/ui/button"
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
    <div className="flex flex-col items-start gap-1.5">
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
              variant="outline"
              disabled={accept.isPending}
              onClick={() => accept.mutate(offer.id)}
            >
              {accept.isPending ? "领取中…" : "接任务"}
            </Button>
          ) : null}
          <span className="text-xs text-muted-foreground">
            {offer.channel === "official" ? "官方悬赏" : "会员悬赏"} · 做种{" "}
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
          <DialogTrigger render={<Button size="sm" variant="outline" />}>
            补种悬赏
          </DialogTrigger>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>发布补种悬赏</DialogTitle>
              <DialogDescription>
                连续做种满 {policy.seeding_hours} 小时
                {policy.continuation_days > 0
                  ? `并续保 ${policy.continuation_days} 天`
                  : ""}
                后结算。发布后 {policy.acceptance_days}{" "}
                天无人接单，冻结金额全额退回。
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
              {officialToken ? (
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
                  由官方奖金池出资
                </label>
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
                  冻结悬赏额 {formatInteger(gross)} 魔力，其中手续费{" "}
                  {formatInteger(fee)} 魔力（{policy.fee_percent}%）
                  从悬赏额内扣，接单人到账 {formatInteger(gross - fee)} 魔力。
                  无人接单时全额退回 {formatInteger(gross)} 魔力。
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
  renew = false,
}: {
  torrentId: number
  csrfToken: string
  renew?: boolean
}) {
  const client = useQueryClient()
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
    onSuccess: () => client.invalidateQueries({ queryKey: bountyKey }),
  })
  return (
    <div className="grid justify-items-start gap-1">
      <Button
        size="sm"
        variant="outline"
        disabled={claim.isPending || claim.isSuccess}
        onClick={() => claim.mutate()}
      >
        {claim.isSuccess
          ? "本月已认领"
          : renew
            ? "续保本月救援"
            : "认领 0 种救援"}
      </Button>
      {claim.error ? (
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
