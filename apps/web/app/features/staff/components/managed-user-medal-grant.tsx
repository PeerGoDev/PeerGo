import * as React from "react"
import { useQuery } from "@tanstack/react-query"
import {
  AwardIcon,
  CircleAlertIcon,
  CircleCheckIcon,
  RotateCcwIcon,
  Undo2Icon,
} from "lucide-react"

import { Alert, AlertDescription, AlertTitle } from "~/components/ui/alert"
import { Button } from "~/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "~/components/ui/card"
import { Field, FieldDescription, FieldLabel } from "~/components/ui/field"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "~/components/ui/select"
import { Spinner } from "~/components/ui/spinner"
import { Textarea } from "~/components/ui/textarea"
import { medalDefinitionOverviewQueryOptions } from "~/features/staff/api/medal-administration.queries"
import { useGrantUserMedal } from "~/features/staff/api/user-medal-grants.queries"
import {
  useManagedUserMedalHoldings,
  useReinstateUserMedal,
  useRevokeUserMedal,
} from "~/features/staff/api/user-medal-holdings.queries"
import { requestErrorDescription } from "~/shared/api/problem"
import { formatDateTime } from "~/shared/formatters/date-time"

export function ManagedUserMedalGrant({
  userId,
  csrfToken,
}: {
  userId: string
  csrfToken: string
}) {
  const definitions = useQuery(medalDefinitionOverviewQueryOptions())
  const mutation = useGrantUserMedal(userId)
  const holdings = useManagedUserMedalHoldings(userId)
  const revoke = useRevokeUserMedal(userId)
  const [revokeMedalId, setRevokeMedalId] = React.useState<string | null>(null)
  const [revokeReason, setRevokeReason] = React.useState("")
  const [revokedName, setRevokedName] = React.useState("")
  const revokeRequestId = React.useRef<string | undefined>(undefined)
  const reinstate = useReinstateUserMedal(userId)
  const [reinstateMedalId, setReinstateMedalId] = React.useState<string | null>(
    null
  )
  const [reinstateReason, setReinstateReason] = React.useState("")
  const [reinstatedName, setReinstatedName] = React.useState("")
  const reinstateRequestId = React.useRef<string | undefined>(undefined)
  const [medalId, setMedalId] = React.useState<string | null>(null)
  const [reason, setReason] = React.useState("")
  const [grantedName, setGrantedName] = React.useState("")
  const requestId = React.useRef<string | undefined>(undefined)
  const medals =
    definitions.data?.items.filter(
      (medal) =>
        !medal.is_workgroup &&
        medal.acquisition_method !== "workgroup" &&
        medal.acquisition_method !== "scratch"
    ) ?? []
  const selected = medals.find((medal) => medal.id === medalId)
  const enabled = definitions.data?.settings.enabled === true
  const canSubmit =
    enabled &&
    selected &&
    selected.inventory !== "0" &&
    reason.trim().length > 0 &&
    !mutation.isPending

  function resetResult() {
    requestId.current = undefined
    setGrantedName("")
    mutation.reset()
  }

  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canSubmit || !selected) return
    requestId.current ??= crypto.randomUUID()
    try {
      await mutation.mutateAsync({
        csrfToken,
        idempotencyKey: requestId.current,
        medalId: selected.id,
        reason: reason.trim(),
      })
      setGrantedName(selected.name)
      setMedalId(null)
      setReason("")
      requestId.current = undefined
    } catch {
      // Keep the draft and request ID for an identical retry.
    }
  }

  const revokeTarget = holdings.data?.items.find(
    (item) => item.medal_id === revokeMedalId
  )
  const canRevoke =
    revokeTarget && revokeReason.trim().length >= 10 && !revoke.isPending

  async function submitRevoke() {
    if (!canRevoke || !revokeTarget) return
    revokeRequestId.current ??= crypto.randomUUID()
    try {
      await revoke.mutateAsync({
        csrfToken,
        idempotencyKey: revokeRequestId.current,
        medalId: revokeTarget.medal_id,
        reason: revokeReason.trim(),
      })
      setRevokedName(revokeTarget.name)
      setRevokeMedalId(null)
      setRevokeReason("")
      revokeRequestId.current = undefined
    } catch {
      // Keep the draft and request ID for an identical retry.
    }
  }

  const reinstateTarget = holdings.data?.items.find(
    (item) => item.medal_id === reinstateMedalId
  )
  const canReinstate =
    reinstateTarget &&
    reinstateReason.trim().length >= 10 &&
    !reinstate.isPending

  async function submitReinstate() {
    if (!canReinstate || !reinstateTarget) return
    reinstateRequestId.current ??= crypto.randomUUID()
    try {
      await reinstate.mutateAsync({
        csrfToken,
        idempotencyKey: reinstateRequestId.current,
        medalId: reinstateTarget.medal_id,
        reason: reinstateReason.trim(),
      })
      setReinstatedName(reinstateTarget.name)
      setReinstateMedalId(null)
      setReinstateReason("")
      reinstateRequestId.current = undefined
    } catch {
      // Keep the draft and request ID for an identical retry.
    }
  }

  return (
    <div className="flex flex-col gap-4">
      <Card>
        <CardHeader>
          <CardTitle>发放勋章</CardTitle>
        </CardHeader>
        <CardContent>
          {definitions.isPending ? (
            <Spinner aria-label="正在读取勋章" />
          ) : definitions.isError && !definitions.data ? (
            <Alert variant="destructive">
              <CircleAlertIcon />
              <AlertTitle>无法读取勋章列表</AlertTitle>
              <AlertDescription>
                {requestErrorDescription(
                  definitions.error,
                  "请重试读取勋章列表。"
                )}
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => void definitions.refetch()}
                >
                  重试
                </Button>
              </AlertDescription>
            </Alert>
          ) : !enabled ? (
            <p className="text-sm text-muted-foreground">
              站点已关闭勋章功能。
            </p>
          ) : medals.length === 0 ? (
            <p className="text-sm text-muted-foreground">
              暂无可手动发放的勋章。
            </p>
          ) : (
            <form className="flex flex-col gap-4" onSubmit={submit}>
              <Field>
                <FieldLabel htmlFor="user-medal-grant-medal">勋章</FieldLabel>
                <Select
                  value={medalId}
                  disabled={mutation.isPending}
                  onValueChange={(value) => {
                    setMedalId(value)
                    resetResult()
                  }}
                >
                  <SelectTrigger
                    id="user-medal-grant-medal"
                    className="w-full sm:max-w-96"
                  >
                    <SelectValue placeholder="选择要发放的勋章">
                      {selected?.name}
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent>
                    {medals.map((medal) => (
                      <SelectItem
                        key={medal.id}
                        value={medal.id}
                        disabled={medal.inventory === "0"}
                      >
                        {medal.name}
                        {medal.inventory === "0" ? "（库存已用完）" : ""}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {selected ? (
                  <FieldDescription>
                    {selected.duration_days > 0
                      ? `发放后有效 ${selected.duration_days} 天`
                      : "永久有效"}
                    {selected.inventory != null
                      ? `，剩余库存 ${selected.inventory} 枚`
                      : ""}
                  </FieldDescription>
                ) : null}
              </Field>
              <Field>
                <FieldLabel htmlFor="user-medal-grant-reason">
                  发放原因
                </FieldLabel>
                <Textarea
                  id="user-medal-grant-reason"
                  value={reason}
                  required
                  maxLength={500}
                  rows={3}
                  disabled={mutation.isPending}
                  onChange={(event) => {
                    setReason(event.target.value)
                    resetResult()
                  }}
                />
              </Field>
              {mutation.error ? (
                <Alert variant="destructive">
                  <CircleAlertIcon />
                  <AlertTitle>勋章发放失败</AlertTitle>
                  <AlertDescription>
                    {requestErrorDescription(
                      mutation.error,
                      "请核对勋章和账户后重试。"
                    )}
                  </AlertDescription>
                </Alert>
              ) : null}
              {mutation.data && grantedName ? (
                <Alert role="status">
                  <CircleCheckIcon />
                  <AlertTitle>已发放「{grantedName}」</AlertTitle>
                  <AlertDescription>
                    {mutation.data.expires_at
                      ? `有效期至 ${formatDateTime(mutation.data.expires_at)}。用户可在勋章页佩戴。`
                      : "永久有效。用户可在勋章页佩戴。"}
                  </AlertDescription>
                </Alert>
              ) : null}
              <Button
                type="submit"
                disabled={!canSubmit}
                className="self-start"
              >
                {mutation.isPending ? (
                  <Spinner />
                ) : (
                  <AwardIcon data-icon="inline-start" />
                )}
                发放勋章
              </Button>
            </form>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>持有勋章与收回</CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          {holdings.isPending ? (
            <Spinner aria-label="正在读取用户勋章" />
          ) : holdings.isError && !holdings.data ? (
            <Alert variant="destructive">
              <CircleAlertIcon />
              <AlertTitle>无法读取用户勋章</AlertTitle>
              <AlertDescription>
                {requestErrorDescription(
                  holdings.error,
                  "请重试读取用户勋章列表。"
                )}
              </AlertDescription>
            </Alert>
          ) : holdings.data?.items.length === 0 ? (
            <p className="text-sm text-muted-foreground">
              该用户尚未持有勋章。
            </p>
          ) : (
            <ul className="flex flex-col gap-2">
              {holdings.data?.items.map((item) => {
                const commemorative = item.state === "commemorative"
                return (
                  <li
                    key={item.medal_id}
                    className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2"
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-2 text-sm font-medium">
                        <span>{item.name}</span>
                        {commemorative ? (
                          <span className="rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">
                            纪念
                          </span>
                        ) : null}
                        {item.is_workgroup ? (
                          <span className="rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">
                            工作组
                          </span>
                        ) : null}
                      </div>
                      <p className="text-xs text-muted-foreground">
                        {item.state === "wearing"
                          ? "佩戴中"
                          : item.state === "owned"
                            ? "持有"
                            : "已收回，仅作纪念"}
                        {" · "}获得于 {formatDateTime(item.acquired_at)}
                      </p>
                    </div>
                    {commemorative ? (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={reinstate.isPending}
                        onClick={() => {
                          setReinstateMedalId(
                            reinstateMedalId === item.medal_id
                              ? null
                              : item.medal_id
                          )
                          setReinstateReason("")
                          setReinstatedName("")
                          reinstate.reset()
                        }}
                      >
                        <RotateCcwIcon data-icon="inline-start" />
                        {reinstateMedalId === item.medal_id
                          ? "取消恢复"
                          : "恢复佩戴"}
                      </Button>
                    ) : (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={revoke.isPending}
                        onClick={() => {
                          setRevokeMedalId(
                            revokeMedalId === item.medal_id
                              ? null
                              : item.medal_id
                          )
                          setRevokeReason("")
                          setRevokedName("")
                          revoke.reset()
                        }}
                      >
                        <Undo2Icon data-icon="inline-start" />
                        {revokeMedalId === item.medal_id
                          ? "取消收回"
                          : "收回勋章"}
                      </Button>
                    )}
                  </li>
                )
              })}
            </ul>
          )}

          {revokeTarget ? (
            <div className="flex flex-col gap-3 rounded-md border p-3">
              <p className="text-sm">
                确认收回「{revokeTarget.name}
                」？收回后勋章转为纪念态，用户无法继续佩戴，权益加成同步失效。
              </p>
              <Field>
                <FieldLabel htmlFor="user-medal-revoke-reason">
                  收回原因
                </FieldLabel>
                <Textarea
                  id="user-medal-revoke-reason"
                  value={revokeReason}
                  required
                  minLength={10}
                  maxLength={500}
                  rows={3}
                  disabled={revoke.isPending}
                  onChange={(event) => {
                    setRevokeReason(event.target.value)
                    revokeRequestId.current = undefined
                    revoke.reset()
                  }}
                />
              </Field>
              {revoke.error ? (
                <Alert variant="destructive">
                  <CircleAlertIcon />
                  <AlertTitle>勋章收回失败</AlertTitle>
                  <AlertDescription>
                    {requestErrorDescription(
                      revoke.error,
                      "请核对原因后重试。"
                    )}
                  </AlertDescription>
                </Alert>
              ) : null}
              <Button
                type="button"
                variant="destructive"
                disabled={!canRevoke}
                className="self-start"
                onClick={() => void submitRevoke()}
              >
                {revoke.isPending ? (
                  <Spinner />
                ) : (
                  <Undo2Icon data-icon="inline-start" />
                )}
                确认收回
              </Button>
            </div>
          ) : null}

          {revoke.data && revokedName ? (
            <Alert role="status">
              <CircleCheckIcon />
              <AlertTitle>已收回「{revokedName}」</AlertTitle>
              <AlertDescription>
                勋章已转为纪念态，权益同步清除。
              </AlertDescription>
            </Alert>
          ) : null}

          {reinstateTarget ? (
            <div className="flex flex-col gap-3 rounded-md border p-3">
              <p className="text-sm">
                确认恢复「{reinstateTarget.name}
                」的佩戴资格？恢复后勋章回到「持有」状态，用户可重新佩戴，权益加成同步重算；原获得日期保留。
              </p>
              <Field>
                <FieldLabel htmlFor="user-medal-reinstate-reason">
                  恢复原因
                </FieldLabel>
                <Textarea
                  id="user-medal-reinstate-reason"
                  value={reinstateReason}
                  required
                  minLength={10}
                  maxLength={500}
                  rows={3}
                  disabled={reinstate.isPending}
                  onChange={(event) => {
                    setReinstateReason(event.target.value)
                    reinstateRequestId.current = undefined
                    reinstate.reset()
                  }}
                />
              </Field>
              {reinstate.error ? (
                <Alert variant="destructive">
                  <CircleAlertIcon />
                  <AlertTitle>勋章恢复失败</AlertTitle>
                  <AlertDescription>
                    {requestErrorDescription(
                      reinstate.error,
                      "请核对原因后重试。"
                    )}
                  </AlertDescription>
                </Alert>
              ) : null}
              <Button
                type="button"
                disabled={!canReinstate}
                className="self-start"
                onClick={() => void submitReinstate()}
              >
                {reinstate.isPending ? (
                  <Spinner />
                ) : (
                  <RotateCcwIcon data-icon="inline-start" />
                )}
                确认恢复
              </Button>
            </div>
          ) : null}

          {reinstate.data && reinstatedName ? (
            <Alert role="status">
              <CircleCheckIcon />
              <AlertTitle>已恢复「{reinstatedName}」</AlertTitle>
              <AlertDescription>
                勋章回到有效持有状态，用户可重新佩戴，原获得日期保留。
              </AlertDescription>
            </Alert>
          ) : null}
        </CardContent>
      </Card>
    </div>
  )
}
