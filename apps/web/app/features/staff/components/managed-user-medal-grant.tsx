import * as React from "react"
import { useQuery } from "@tanstack/react-query"
import { AwardIcon, CircleAlertIcon, CircleCheckIcon } from "lucide-react"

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

  return (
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
          <p className="text-sm text-muted-foreground">站点已关闭勋章功能。</p>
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
            <Button type="submit" disabled={!canSubmit} className="self-start">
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
  )
}
