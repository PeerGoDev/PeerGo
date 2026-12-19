import * as React from "react"
import { useQuery } from "@tanstack/react-query"
import { Link, useSearchParams } from "react-router"
import { CircleAlertIcon, InfoIcon, RefreshCwIcon } from "lucide-react"

import {
  Alert,
  AlertAction,
  AlertDescription,
  AlertTitle,
} from "~/components/ui/alert"
import { Button, buttonVariants } from "~/components/ui/button"
import { Card } from "~/components/ui/card"
import {
  Empty,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "~/components/ui/empty"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "~/components/ui/table"
import { useWebSession } from "~/features/auth/api/session.mutations"
import {
  BountySummary,
  ReseedBountyActions,
  ZeroSeedRescueAction,
  useBountySession,
  useReseedBountyList,
} from "~/features/torrent/components/reseed-bounty-actions"
import {
  type OpenTorrentReseedRequest,
  useOpenTorrentReseedRequests,
} from "~/features/torrent/api/torrent.queries"
import { TorrentListSkeleton } from "~/features/torrent/components/torrent-list-state"
import { TorrentTitleLink } from "~/features/torrent/components/torrent-title-link"
import { TorrentNsfwControl } from "~/features/torrent/components/torrent-view-controls"
import { useNsfwFilter } from "~/features/torrent/hooks/use-nsfw-filter"
import { apiClient } from "~/shared/api/client"
import { ApiProblemError, requestErrorDescription } from "~/shared/api/problem"
import { NumberedPagination } from "~/shared/components/numbered-pagination"
import { PageHeader, PageLayout } from "~/shared/components/page-layout"
import { formatBytes } from "~/shared/formatters/bytes"
import { formatCompactDateTime } from "~/shared/formatters/date-time"
import { formatInteger } from "~/shared/formatters/integer"

const pageSize = 20
const maximumPage = Math.floor(1_000_000 / pageSize) + 1

export function TorrentReseedPage() {
  const [searchParams, setSearchParams] = useSearchParams()
  const [hideNsfw, setHideNsfw] = useNsfwFilter()
  const view = searchParams.get("view")
  const showRequests = view === "requests"
  const showMine = view === "mine"
  const directoryMode: "rescue" | "bounty" =
    view === "bounty" ? "bounty" : "rescue"
  const requestedPage = Number(searchParams.get("page") ?? 1)
  const page =
    Number.isSafeInteger(requestedPage) &&
    requestedPage >= 1 &&
    requestedPage <= maximumPage
      ? requestedPage
      : 1
  const session = useWebSession()
  const authenticated = Boolean(session.data)
  const requests = useOpenTorrentReseedRequests(
    { limit: pageSize, offset: (page - 1) * pageSize, excludeNsfw: hideNsfw },
    authenticated && showRequests
  )
  const totalPages = Math.min(
    maximumPage,
    Math.max(1, Math.ceil((requests.data?.total ?? 0) / pageSize))
  )
  const pageOutOfRange = Boolean(requests.data) && page > totalPages

  React.useEffect(() => {
    if (showRequests && pageOutOfRange) {
      setSearchParams(
        {
          view: "requests",
          ...(totalPages === 1 ? {} : { page: String(totalPages) }),
        },
        {
          replace: true,
        }
      )
    }
  }, [pageOutOfRange, setSearchParams, showRequests, totalPages])

  if (!session.isPending && !authenticated) {
    return (
      <PageLayout className="items-center justify-center">
        <Card className="w-full max-w-md items-center p-6 text-center">
          <h1 className="text-lg font-semibold">登录后查看补种中心</h1>
          <Button nativeButton={false} render={<Link to="/login" />}>
            前往登录
          </Button>
        </Card>
      </PageLayout>
    )
  }

  return (
    <PageLayout className="max-w-[1600px] lg:max-w-[1800px] 2xl:max-w-none">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <PageHeader
          title="补种中心"
          description="还保留完整文件时，可从种子详情获取原种，在客户端校验后继续做种。"
        />
        <TorrentNsfwControl
          hideNsfw={hideNsfw}
          onHideNsfwChange={setHideNsfw}
        />
      </div>
      <nav className="flex flex-wrap gap-2" aria-label="补种中心列表">
        <Link
          to="/torrents/reseed"
          className={buttonVariants({
            variant:
              showRequests || showMine || view === "bounty"
                ? "outline"
                : "actionSuccess",
            size: "sm",
          })}
          aria-current={
            !showRequests && !showMine && view !== "bounty" ? "page" : undefined
          }
        >
          0 种救援
        </Link>
        <Link
          to="?view=bounty"
          className={buttonVariants({
            variant: view === "bounty" ? "actionWarning" : "outline",
            size: "sm",
          })}
          aria-current={view === "bounty" ? "page" : undefined}
        >
          悬赏
        </Link>
        <Link
          to="?view=requests"
          className={buttonVariants({
            variant: showRequests ? "default" : "outline",
            size: "sm",
          })}
          aria-current={showRequests ? "page" : undefined}
        >
          补种请求
        </Link>
        <Link
          to="?view=mine"
          className={buttonVariants({
            variant: showMine ? "default" : "outline",
            size: "sm",
          })}
          aria-current={showMine ? "page" : undefined}
        >
          我的悬赏与救援
        </Link>
      </nav>
      {showMine ? (
        <MyBounties
          userId={session.data?.user.id}
          csrfToken={session.data?.csrf_token}
        />
      ) : !showRequests ? (
        <ZeroSeedDirectory
          enabled={authenticated}
          hideNsfw={hideNsfw}
          mode={directoryMode}
        />
      ) : requests.isError ? (
        <Alert variant="destructive">
          <CircleAlertIcon />
          <AlertTitle>补种请求暂时无法读取</AlertTitle>
          <AlertDescription>
            {requestErrorDescription(requests.error, "请稍后重试。")}
          </AlertDescription>
          <AlertAction>
            <Button
              size="sm"
              variant="outline"
              onClick={() => void requests.refetch()}
            >
              重试
            </Button>
          </AlertAction>
        </Alert>
      ) : requests.isPending || pageOutOfRange ? (
        <TorrentListSkeleton />
      ) : requests.data.items.length === 0 ? (
        <Card className="py-0">
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <RefreshCwIcon />
              </EmptyMedia>
              <EmptyTitle>当前暂无待补种的种子</EmptyTitle>
            </EmptyHeader>
          </Empty>
        </Card>
      ) : (
        <>
          <Card className="gap-0 overflow-hidden py-0">
            <Table aria-label="等待补种的种子" className="table-fixed">
              <TableHeader>
                <TableRow>
                  <TableHead scope="col">种子</TableHead>
                  <TableHead
                    scope="col"
                    className="hidden w-24 text-right sm:table-cell"
                  >
                    请求人数
                  </TableHead>
                  <TableHead
                    scope="col"
                    className="hidden w-32 text-right sm:table-cell"
                  >
                    有效做种门槛
                  </TableHead>
                  <TableHead
                    scope="col"
                    className="hidden w-36 text-right sm:table-cell"
                  >
                    预计复活奖励
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {requests.data.items.map((request) => (
                  <ReseedRequestRow
                    key={request.torrent_id}
                    request={request}
                  />
                ))}
              </TableBody>
            </Table>
          </Card>
          {totalPages > 1 ? (
            <NumberedPagination
              ariaLabel="补种中心分页"
              currentPage={page}
              totalPages={totalPages}
              summary={`共 ${formatInteger(requests.data.total)} 个种子等待补种`}
              onPageChange={(next) =>
                setSearchParams({
                  view: "requests",
                  ...(next === 1 ? {} : { page: String(next) }),
                })
              }
            />
          ) : null}
        </>
      )}
    </PageLayout>
  )
}

function ZeroSeedDirectory({
  enabled,
  hideNsfw,
  mode,
}: {
  enabled: boolean
  hideNsfw: boolean
  mode: "rescue" | "bounty"
}) {
  const [sort, setSort] = React.useState<"oldest" | "largest">("oldest")
  const [page, setPage] = React.useState(1)
  const directory = useQuery({
    queryKey: ["zero-seed-torrents", hideNsfw, sort, page],
    queryFn: async () => {
      const { data, error, response } = await apiClient.GET(
        "/api/v1/torrents/reseed-zero",
        {
          params: {
            query: {
              limit: pageSize,
              offset: (page - 1) * pageSize,
              exclude_nsfw: hideNsfw,
              sort,
            },
          },
        }
      )
      if (!response.ok || !data)
        throw new ApiProblemError(response.status, error)
      return data
    },
    enabled,
    retry: false,
    refetchInterval: 60_000,
  })
  const totalPages = Math.min(
    maximumPage,
    Math.max(1, Math.ceil((directory.data?.total ?? 0) / pageSize))
  )
  const pageOutOfRange = Boolean(directory.data) && page > totalPages
  const bountySession = useBountySession()
  const bounties = useReseedBountyList(
    bountySession.userId,
    directory.data?.items.map((item) => item.torrent_id) ?? []
  )
  const policy = bounties.data?.policy
  const rows = React.useMemo(() => {
    if (!directory.data) return []
    if (mode === "rescue") return directory.data.items
    const offerIDs = new Set(
      (bounties.data?.items ?? []).map((item) => item.torrent_id)
    )
    return directory.data.items.filter((seed) => offerIDs.has(seed.torrent_id))
  }, [bounties.data, directory.data, mode])

  React.useEffect(() => {
    if (pageOutOfRange) setPage(totalPages)
  }, [pageOutOfRange, totalPages])

  return (
    <section
      className="flex flex-col gap-3"
      aria-label={
        mode === "bounty" ? "Tracker 观测到的零做种种子悬赏" : "0 种救援认领"
      }
    >
      {mode === "bounty" && bounties.data ? (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-amber-300 bg-amber-50 px-4 py-3 text-amber-950 dark:border-amber-700 dark:bg-amber-950 dark:text-amber-50">
          <div>
            <p className="text-sm font-semibold">官方补种奖金池</p>
            <p className="text-xs opacity-80">
              用于发布官方悬赏，奖励帮助 0 做种种子恢复做种的用户
            </p>
          </div>
          <p className="text-2xl font-bold tabular-nums">
            {formatInteger(bounties.data.pool_balance)}
            <span className="ml-1 text-sm font-medium">魔力</span>
          </p>
        </div>
      ) : null}
      <label className="flex flex-wrap items-center gap-2 text-sm">
        排序
        <select
          className="h-8 rounded-md border bg-background px-2"
          value={sort}
          onChange={(event) => {
            setSort(event.target.value === "largest" ? "largest" : "oldest")
            setPage(1)
          }}
        >
          <option value="oldest">断种最久</option>
          <option value="largest">体积最大</option>
        </select>
      </label>
      <Alert>
        <InfoIcon />
        <AlertTitle>
          {mode === "bounty"
            ? "悬赏由发布者出资，结算时从悬赏额内扣手续费"
            : "没人发悬赏也能参与补种"}
        </AlertTitle>
        <AlertDescription>
          {mode === "bounty"
            ? "这里只列出有人发布了个人或官方悬赏的 0 做种种子。接单后按要求做种即可，到账金额以悬赏额扣除手续费后为准；没人接单的悬赏到期会全额退回发布者。"
            : "认领 0 种救援不需要任何人发悬赏，所有登录用户均可参与，达标后由系统发放魔法值奖励。"}
        </AlertDescription>
      </Alert>
      {directory.isError ? (
        <Alert variant="destructive">
          <CircleAlertIcon />
          <AlertTitle>零做种列表暂时无法读取</AlertTitle>
          <AlertDescription>
            {requestErrorDescription(directory.error, "请稍后重试。")}
          </AlertDescription>
          <AlertAction>
            <Button
              size="sm"
              variant="outline"
              onClick={() => void directory.refetch()}
            >
              重试
            </Button>
          </AlertAction>
        </Alert>
      ) : directory.isPending || pageOutOfRange ? (
        <TorrentListSkeleton />
      ) : rows.length > 0 ? (
        <>
          {policy ? (
            <p className="text-sm text-muted-foreground">
              {mode === "bounty"
                ? `悬赏每人每周最多发布 ${policy.publish_per_week} 个、每人每月最多接 ${policy.accept_per_month} 单，单笔上限 ${formatInteger(policy.maximum_magic)} 魔力。${policy.enabled ? "" : "补种悬赏发布和接单暂未开放。"}`
                : policy.rescue_enabled
                  ? `0 种救援每人 30 天内最多 ${policy.rescue_monthly_limit} 个。认领后 ${policy.rescue_window_days} 天窗口内累计做种满 ${policy.rescue_first_hours} 小时可得 ${formatInteger(policy.rescue_first_magic)} 魔力，满 ${policy.rescue_top_hours} 小时可得 ${formatInteger(policy.rescue_top_magic)} 魔力；${policy.rescue_idle_grace_hours} 小时未开始做种会自动作废。`
                  : "0 种救援认领暂未开放。"}
            </p>
          ) : null}
          <Card className="gap-0 overflow-hidden py-0">
            <Table
              aria-label={
                mode === "bounty" ? "待接单的补种悬赏" : "可认领的 0 种救援种子"
              }
            >
              <TableHeader>
                <TableRow>
                  <TableHead>ID</TableHead>
                  <TableHead>种子</TableHead>
                  <TableHead className="min-w-56">参与方式</TableHead>
                  {mode === "rescue" ? (
                    <>
                      <TableHead>分类</TableHead>
                      <TableHead>体积</TableHead>
                      <TableHead>上传者</TableHead>
                    </>
                  ) : (
                    <>
                      <TableHead>悬赏魔力</TableHead>
                      <TableHead>接单剩余时间</TableHead>
                    </>
                  )}
                  <TableHead>做种 / 下载 / 完成</TableHead>
                  <TableHead>断种时长</TableHead>
                  <TableHead>Tracker 更新时间</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((seed) => {
                  const offer = bounties.data?.items?.find(
                    (task) => task.torrent_id === seed.torrent_id
                  )
                  const rescues = bounties.data?.rescues ?? []
                  // 只把仍在进行中的认领当作名额占用；已作废/已结算/窗口过期的历史
                  // 记录会让列表误显示"已被认领"，必须排除。
                  const activeRescue = rescues.find(
                    (item) =>
                      item.torrent_id === seed.torrent_id &&
                      !item.settled_at &&
                      !item.cancelled_at &&
                      Date.parse(item.month_end) > Date.now()
                  )
                  const recentCancel = rescues.find(
                    (item) =>
                      item.torrent_id === seed.torrent_id &&
                      item.mine &&
                      Boolean(item.cancelled_at)
                  )
                  return (
                    <TableRow key={seed.torrent_id}>
                      <TableCell>{formatInteger(seed.torrent_id)}</TableCell>
                      <TableCell className="min-w-60 whitespace-normal">
                        <Link
                          className="text-link"
                          to={`/torrents/${seed.torrent_id}`}
                        >
                          {seed.title}
                        </Link>
                      </TableCell>
                      <TableCell className="min-w-56 space-y-2 whitespace-normal">
                        {mode === "bounty" ? (
                          policy && bountySession.csrfToken ? (
                            <ReseedBountyActions
                              torrentId={seed.torrent_id}
                              sizeBytes={Number(seed.size_bytes)}
                              policy={policy}
                              offer={offer}
                              csrfToken={bountySession.csrfToken}
                              officialToken={bountySession.officialToken}
                            />
                          ) : null
                        ) : activeRescue ? (
                          <div className="grid gap-1">
                            <Button
                              size="sm"
                              variant="outline"
                              disabled
                              className="w-full"
                            >
                              {activeRescue.mine
                                ? "我已认领救援"
                                : `${activeRescue.claimant_name} 已认领`}
                            </Button>
                            <p className="text-xs text-muted-foreground">
                              {activeRescue.mine
                                ? "你正在救援这颗种子"
                                : "名额已被占用，其他人暂不能认领"}
                              {" · 窗口至 "}
                              {formatCompactDateTime(activeRescue.month_end)}
                            </p>
                          </div>
                        ) : offer ? (
                          <div className="grid gap-1">
                            <Button
                              size="sm"
                              variant="outline"
                              disabled
                              className="w-full"
                            >
                              已有进行中悬赏
                            </Button>
                            <p className="text-xs text-muted-foreground">
                              {formatInteger(offer.amount)} 魔力 ·{" "}
                              <Link
                                className="text-link"
                                to="/torrents/reseed?view=bounty"
                              >
                                去悬赏区接单
                              </Link>
                            </p>
                          </div>
                        ) : recentCancel ? (
                          <div className="grid gap-1">
                            <Button
                              size="sm"
                              variant="outline"
                              disabled
                              className="w-full"
                            >
                              暂不可认领
                            </Button>
                            <p className="text-xs text-muted-foreground">
                              你近期作废过这颗种子，30 天内不能重新认领。
                            </p>
                          </div>
                        ) : policy?.rescue_enabled &&
                          bountySession.csrfToken ? (
                          <ZeroSeedRescueAction
                            torrentId={seed.torrent_id}
                            csrfToken={bountySession.csrfToken}
                            policy={policy}
                          />
                        ) : null}
                      </TableCell>
                      {mode === "rescue" ? (
                        <>
                          <TableCell>{seed.category}</TableCell>
                          <TableCell>{formatBytes(seed.size_bytes)}</TableCell>
                          <TableCell>{seed.uploader}</TableCell>
                        </>
                      ) : (
                        <>
                          <TableCell>
                            {offer ? formatInteger(offer.amount) : "—"}
                          </TableCell>
                          <TableCell>
                            {offer
                              ? Date.parse(offer.accept_until) > Date.now()
                                ? formatZeroSeedDuration(
                                    new Date().toISOString(),
                                    offer.accept_until
                                  )
                                : "已截止接单"
                              : "—"}
                          </TableCell>
                        </>
                      )}
                      <TableCell>
                        {seed.seeders} / {formatInteger(seed.leechers)} /{" "}
                        {formatInteger(seed.completed ?? 0)}
                      </TableCell>
                      <TableCell
                        title={`观测起点 ${formatCompactDateTime(seed.zero_since)}`}
                      >
                        {formatZeroSeedDuration(
                          seed.zero_since,
                          seed.observed_at
                        )}
                      </TableCell>
                      <TableCell>
                        {formatCompactDateTime(seed.observed_at)}
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          </Card>
          {totalPages > 1 ? (
            <NumberedPagination
              ariaLabel="零做种列表分页"
              currentPage={page}
              totalPages={totalPages}
              summary={`共 ${formatInteger(directory.data.total)} 个零做种种子`}
              onPageChange={setPage}
            />
          ) : null}
        </>
      ) : (
        <Card className="py-0">
          <Empty>
            <EmptyHeader>
              <EmptyTitle>
                {mode === "bounty"
                  ? "当前没有可接单的补种悬赏"
                  : "当前没有观察到零做种种子"}
              </EmptyTitle>
            </EmptyHeader>
          </Empty>
        </Card>
      )}
    </section>
  )
}

function MyBounties({
  userId,
  csrfToken,
}: {
  userId?: string
  csrfToken?: string
}) {
  const list = useReseedBountyList(userId)
  if (list.isPending) return <TorrentListSkeleton />
  if (list.isError)
    return <p role="alert">{requestErrorDescription(list.error)}</p>
  const { items, rescues = [], policy } = list.data
  if (!items.length && !rescues.length)
    return <p className="text-muted-foreground">暂无悬赏、接单或救援记录。</p>
  const activeTorrentIDs = new Set(
    rescues
      .filter(
        (rescue) =>
          !rescue.cancelled_at && Date.parse(rescue.month_end) > Date.now()
      )
      .map((rescue) => rescue.torrent_id)
  )
  return (
    <ul className="grid gap-2">
      {rescues.map((rescue) => (
        <li key={rescue.id} className="space-y-1 rounded-md border bg-card p-3">
          <Link
            className="font-medium text-link"
            to={`/torrents/${rescue.torrent_id}`}
          >
            {rescue.title}
          </Link>
          <p className="text-sm text-muted-foreground">
            {rescue.claimed_at.slice(0, 10)} 认领 ·{" "}
            {rescue.cancelled_at
              ? "已作废（超过期限未开始做种）"
              : rescue.settled_at
                ? rescue.reward > 0
                  ? `已发放 ${formatInteger(rescue.reward)} 魔力`
                  : "未达到奖励门槛"
                : Date.parse(rescue.month_end) > Date.now()
                  ? `做种统计中（${rescue.first_hours} / ${rescue.top_hours} 小时档）`
                  : "等待结算"}
          </p>
          {policy.rescue_enabled &&
          csrfToken &&
          !rescue.cancelled_at &&
          !activeTorrentIDs.has(rescue.torrent_id) &&
          Date.parse(rescue.month_end) <= Date.now() ? (
            <ZeroSeedRescueAction
              torrentId={rescue.torrent_id}
              csrfToken={csrfToken}
              policy={policy}
              renew
            />
          ) : null}
        </li>
      ))}
      {items.map((offer) => (
        <li key={offer.id} className="space-y-1 rounded-md border bg-card p-3">
          <Link
            className="font-medium text-link"
            to={`/torrents/${offer.torrent_id}`}
          >
            {offer.title}
          </Link>
          <BountySummary offer={offer} />
        </li>
      ))}
    </ul>
  )
}

function formatZeroSeedDuration(since: string, observedAt: string) {
  const minutes = Math.max(
    0,
    Math.floor((Date.parse(observedAt) - Date.parse(since)) / 60_000)
  )
  if (!Number.isFinite(minutes)) return "未知"
  if (minutes < 1) return "不足 1 分钟"
  if (minutes < 60) return `${minutes} 分钟`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours} 小时`
  return `${Math.floor(hours / 24)} 天 ${hours % 24} 小时`
}

function ReseedRequestRow({ request }: { request: OpenTorrentReseedRequest }) {
  const reward = request.reseed_reward
  const people = `${formatInteger(request.requester_count)} 人`
  const hours = reward ? `${formatInteger(reward.required_hours)} 小时` : "—"
  const amount = reward
    ? `${formatInteger(reward.magic_amount)} 魔力值`
    : "暂无奖励"

  return (
    <TableRow>
      <TableCell className="[overflow-wrap:anywhere] whitespace-normal">
        <TorrentTitleLink
          torrentId={request.torrent_id}
          title={request.torrent_title}
        />
        <p className="mt-1.5 text-xs text-muted-foreground sm:hidden">
          {people}请求补种
          {reward
            ? ` · 有效做种满 ${hours} · 预计奖励 ${amount}`
            : ` · ${amount}`}
        </p>
      </TableCell>
      <TableCell className="hidden text-right tabular-nums sm:table-cell">
        {people}
      </TableCell>
      <TableCell className="hidden text-right tabular-nums sm:table-cell">
        {hours}
      </TableCell>
      <TableCell className="hidden text-right tabular-nums sm:table-cell">
        {reward ? (
          <span className="font-medium text-primary">{amount}</span>
        ) : (
          <span className="text-muted-foreground">{amount}</span>
        )}
      </TableCell>
    </TableRow>
  )
}
