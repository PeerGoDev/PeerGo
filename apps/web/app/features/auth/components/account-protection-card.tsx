import { useRef, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "~/components/ui/alert-dialog"
import { Button } from "~/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "~/components/ui/card"
import { economyKeys } from "~/features/economy/api/economy.queries"
import { apiClient } from "~/shared/api/client"
import { ApiProblemError, requestErrorDescription } from "~/shared/api/problem"
import { formatDateTime } from "~/shared/formatters/date-time"
import { formatInteger } from "~/shared/formatters/integer"

export const accountRetentionStatusKey = (userId: string) =>
  ["account-retention", userId] as const

export function AccountProtectionCard({
  userId,
  csrfToken,
}: {
  userId: string
  csrfToken: string
}) {
  const client = useQueryClient()
  const queryKey = accountRetentionStatusKey(userId)
  const [open, setOpen] = useState(false)
  const requestId = useRef<string | undefined>(undefined)
  const status = useQuery({
    queryKey,
    retry: false,
    queryFn: async () => {
      const { data, error, response } = await apiClient.GET(
        "/api/v1/me/account-retention"
      )
      if (!response.ok || !data) {
        throw new ApiProblemError(response.status, error)
      }
      return data
    },
  })
  const purchase = useMutation({
    mutationFn: async (version: number) => {
      requestId.current ??= crypto.randomUUID()
      const { data, error, response } = await apiClient.POST(
        "/api/v1/me/account-retention/protection",
        {
          params: {
            header: {
              "X-CSRF-Token": csrfToken,
              "Idempotency-Key": requestId.current,
            },
          },
          body: { expected_version: version },
        }
      )
      if (!response.ok || !data) {
        throw new ApiProblemError(response.status, error)
      }
      return data
    },
    onSuccess: async () => {
      requestId.current = undefined
      setOpen(false)
      await Promise.all([
        client.invalidateQueries({ queryKey }),
        client.invalidateQueries({ queryKey: economyKeys.current(userId) }),
      ])
    },
    onError: (error) => {
      if (error instanceof ApiProblemError && error.status < 500) {
        requestId.current = undefined
        void client.invalidateQueries({ queryKey })
      }
    },
  })

  const data = status.data
  const policy = data?.policy
  const canPurchase = Boolean(policy?.enabled && !data?.protected_until)
  const price = policy ? formatInteger(policy.protection_price) : ""
  const insufficient =
    policy &&
    data &&
    policy.protection_price > 0 &&
    BigInt(data.magic_balance) < BigInt(policy.protection_price)

  return (
    <Card>
      <CardHeader>
        <CardTitle>账号保留与不活跃保护</CardTitle>
        <CardDescription>
          以登录及已登录的网页活动计算。BT 客户端做种会继续统计做种时长。
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3 text-sm">
        {status.isPending ? <p role="status">正在读取账号保留状态…</p> : null}
        {status.isError ? (
          <div className="flex flex-wrap items-center gap-3">
            <p role="alert">{requestErrorDescription(status.error)}</p>
            <Button
              variant="outline"
              size="sm"
              onClick={() => void status.refetch()}
            >
              重试
            </Button>
          </div>
        ) : null}
        {data && policy ? (
          <>
            {policy.enabled ? (
              <>
                <p>
                  连续 {policy.reminder_days} 天未登录后发送邮件提醒，
                  {policy.penalty_days} 天后每 24 小时扣{" "}
                  {formatInteger(policy.daily_magic)} 魔力。
                </p>
                {policy.disable_at_zero ? (
                  <p>进入扣费阶段后，魔力耗尽会停用账号。</p>
                ) : null}
                {data.next_penalty_at ? (
                  <p className="text-muted-foreground">
                    从现在起持续不登录，预计最早在{" "}
                    {formatDateTime(data.next_penalty_at)} 扣费。
                  </p>
                ) : null}
              </>
            ) : (
              <p>站点当前暂停不活跃提醒与扣费。</p>
            )}
            {data.protected_until ? (
              <p role="status" className="font-medium">
                保护生效至 {formatDateTime(data.protected_until)}。
              </p>
            ) : null}
            {canPurchase ? (
              <div className="flex flex-wrap items-center gap-3">
                <p>
                  当前魔力 {formatInteger(data.magic_balance)}。购买{" "}
                  {policy.protection_days} 天保护需要 {price} 魔力。
                </p>
                <AlertDialog open={open} onOpenChange={setOpen}>
                  <AlertDialogTrigger
                    render={
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={Boolean(insufficient)}
                      />
                    }
                  >
                    购买保护
                  </AlertDialogTrigger>
                  <AlertDialogContent>
                    <AlertDialogHeader>
                      <AlertDialogTitle>
                        购买 {policy.protection_days} 天不活跃保护
                      </AlertDialogTitle>
                      <AlertDialogDescription>
                        确认后立即扣除 {price}{" "}
                        魔力。保护期间免扣不活跃费用，账号也不会因此停用。到期后按站点规则处理。
                      </AlertDialogDescription>
                    </AlertDialogHeader>
                    {purchase.isError ? (
                      <p role="alert" className="text-sm text-destructive">
                        {requestErrorDescription(purchase.error)}
                      </p>
                    ) : null}
                    <AlertDialogFooter>
                      <AlertDialogCancel disabled={purchase.isPending}>
                        取消
                      </AlertDialogCancel>
                      <Button
                        onClick={() => purchase.mutate(policy.version)}
                        disabled={purchase.isPending}
                      >
                        {purchase.isPending ? "正在购买…" : "确认购买"}
                      </Button>
                    </AlertDialogFooter>
                  </AlertDialogContent>
                </AlertDialog>
                {insufficient ? (
                  <p className="text-muted-foreground">魔力余额不足</p>
                ) : null}
              </div>
            ) : null}
          </>
        ) : null}
      </CardContent>
    </Card>
  )
}
