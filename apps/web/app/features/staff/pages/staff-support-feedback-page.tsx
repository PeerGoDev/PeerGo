import { useState } from "react"
import { useQuery } from "@tanstack/react-query"
import { MessageCircleMoreIcon, RefreshCwIcon } from "lucide-react"

import { Alert, AlertDescription, AlertTitle } from "~/components/ui/alert"
import { Button } from "~/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "~/components/ui/card"
import { Skeleton } from "~/components/ui/skeleton"
import { StaffAccessGate } from "~/features/staff/components/staff-access-gate"
import { StaffPageFrame } from "~/features/staff/components/staff-page-frame"
import { StaffPageHeader } from "~/features/staff/components/staff-page-header"
import { apiClient } from "~/shared/api/client"
import { ApiProblemError, requestErrorDescription } from "~/shared/api/problem"
import { formatDateTime } from "~/shared/formatters/date-time"

const pageSize = 20
const pageHeader = { title: "会员反馈", icon: MessageCircleMoreIcon }

export function StaffSupportFeedbackPage() {
  return (
    <StaffAccessGate
      requiredAction="notification.feedback.read"
      pageHeader={pageHeader}
    >
      {({ session }) => (
        <SupportFeedbackInbox key={session.user.id} userId={session.user.id} />
      )}
    </StaffAccessGate>
  )
}

function SupportFeedbackInbox({ userId }: { userId: string }) {
  const [offset, setOffset] = useState(0)
  const feedback = useQuery({
    queryKey: ["staff", "support-feedback", userId, offset],
    refetchInterval: offset === 0 ? 30_000 : false,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await apiClient.GET(
        "/api/v1/admin/support-feedback",
        {
          params: { query: { limit: pageSize, offset } },
          signal,
        }
      )
      if (!response.ok || !data) {
        throw new ApiProblemError(response.status, error)
      }
      return data
    },
  })

  return (
    <StaffPageFrame>
      <StaffPageHeader
        {...pageHeader}
        description="接收会员从站内消息的「联系管理员」提交的留言。"
      />
      <Card>
        <CardHeader className="flex-row items-center justify-between gap-3">
          <CardTitle className="text-lg">
            收件箱
            {feedback.data
              ? `（${feedback.data.total.toLocaleString("zh-CN")} 条）`
              : ""}
          </CardTitle>
          <Button
            size="sm"
            variant="outline"
            onClick={() => void feedback.refetch()}
            disabled={feedback.isFetching}
          >
            <RefreshCwIcon data-icon="inline-start" />
            刷新
          </Button>
        </CardHeader>
        <CardContent>
          {feedback.isPending ? (
            <Skeleton className="h-40 w-full" />
          ) : feedback.isError ? (
            <Alert variant="destructive">
              <AlertTitle>暂时无法读取会员反馈</AlertTitle>
              <AlertDescription>
                {requestErrorDescription(feedback.error)}
              </AlertDescription>
            </Alert>
          ) : (
            <>
              {feedback.data.items.length === 0 ? (
                <p className="py-6 text-center text-sm text-muted-foreground">
                  暂无会员反馈。
                </p>
              ) : (
                <ul className="divide-y">
                  {feedback.data.items.map((item) => (
                    <li key={item.id}>
                      <details className="py-3">
                        <summary className="cursor-pointer text-sm font-medium break-words">
                          {item.title}
                          <span className="mt-1 block text-xs font-normal text-muted-foreground">
                            {item.sender_username} · UID{" "}
                            {item.sender_numeric_id} ·{" "}
                            {formatDateTime(item.created_at)}
                          </span>
                        </summary>
                        <p className="mt-3 text-sm break-words whitespace-pre-wrap">
                          {item.content}
                        </p>
                      </details>
                    </li>
                  ))}
                </ul>
              )}
              {offset > 0 || feedback.data.total > pageSize ? (
                <div className="mt-4 flex justify-end gap-2">
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={offset === 0}
                    onClick={() => setOffset(offset - pageSize)}
                  >
                    上一页
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={
                      offset + pageSize >= feedback.data.total ||
                      offset + pageSize > 99_999
                    }
                    onClick={() => setOffset(offset + pageSize)}
                  >
                    下一页
                  </Button>
                </div>
              ) : null}
            </>
          )}
        </CardContent>
      </Card>
    </StaffPageFrame>
  )
}
