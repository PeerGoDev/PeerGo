import { Link } from "react-router"
import { CalendarCheck2Icon } from "lucide-react"

import { Button } from "~/components/ui/button"
import { Spinner } from "~/components/ui/spinner"
import {
  type AttendanceMode,
  useAttendanceOverview,
  useClaimAttendance,
} from "~/features/economy/api/attendance.queries"

export function HeaderAttendanceButton({
  userId,
  csrfToken,
  enabled,
}: {
  userId: string
  csrfToken: string
  enabled: boolean
}) {
  const query = useAttendanceOverview(userId, enabled)
  const mutation = useClaimAttendance(userId)
  const overview = query.data

  if (
    !enabled ||
    query.isPending ||
    query.isError ||
    !overview?.policy?.settings.enabled
  ) {
    return null
  }
  if (overview.makeup_date && (overview.makeup_cards ?? 0) > 0) {
    return (
      <Button
        render={<Link to="/account/economy?tab=attendance" />}
        nativeButton={false}
        size="sm"
      >
        <CalendarCheck2Icon />
        {overview.claimed_today ? "补签" : "签到与补签"}
      </Button>
    )
  }
  if (overview.claimed_today) {
    return (
      <Button
        render={<Link to="/account/economy?tab=attendance" />}
        nativeButton={false}
        variant="ghost"
        size="sm"
        className="hidden gap-1.5 px-2.5 text-xs text-success-foreground hover:text-success-foreground md:inline-flex"
        title={`已连续签到 ${overview.current_streak} 天`}
      >
        <CalendarCheck2Icon />
        已签到 {overview.current_streak} 天
      </Button>
    )
  }

  const settings = overview.policy.settings
  const mode: AttendanceMode = settings.fixed_enabled ? "fixed" : "random"
  return (
    <Button
      size="sm"
      className="px-3.5"
      disabled={mutation.isPending}
      onClick={() =>
        mutation.mutate({
          csrfToken,
          mode,
          idempotencyKey: globalThis.crypto.randomUUID(),
        })
      }
      title={
        settings.fixed_enabled && settings.random_enabled
          ? "快捷签到使用固定奖励；可在等级与魔力值页面选择随机奖励"
          : undefined
      }
    >
      {mutation.isPending ? <Spinner /> : null}
      {mutation.isPending ? "签到中" : "签到"}
    </Button>
  )
}
