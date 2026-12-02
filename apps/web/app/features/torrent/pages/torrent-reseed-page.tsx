import * as React from "react"
import { useQuery } from "@tanstack/react-query"
import { Link, useSearchParams } from "react-router"
import { CircleAlertIcon, RefreshCwIcon } from "lucide-react"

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
  const showRequests = searchParams.get("view") === "requests"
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
          <h1 className="text-lg font-semibold">登录后查看补种专区</h1>
          <Button nativeButton={false} render={<Link to="/login" />}>
            前往登录
          </Button>
        </Card>
      </PageLayout>
    )
  }

  return (
    <PageLayout>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <PageHeader
          title="补种专区"
          description="还保留完整文件时，可从种子详情获取原种，在客户端校验后继续做种。"
        />
        <TorrentNsfwControl
          hideNsfw={hideNsfw}
          onHideNsfwChange={setHideNsfw}
        />
      </div>
      <nav className="flex flex-wrap gap-2" aria-label="补种专区列表">
        <Link
          to="/torrents/reseed"
          className={buttonVariants({
            variant: showRequests ? "outline" : "default",
            size: "sm",
          })}
          aria-current={showRequests ? undefined : "page"}
        >
          0 做种种子
        </Link>
        <Link
          to="?view=requests"
          className={buttonVariants({
            variant: showRequests ? "default" : "outline",
            size: "sm",
          })}
          aria-current={showRequests ? "page" : undefined}
        >
          会员补种请求
        </Link>
      </nav>
      {!showRequests ? (
        <ZeroSeedDirectory enabled={authenticated} hideNsfw={hideNsfw} />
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
              ariaLabel="补种专区分页"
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
}: {
  enabled: boolean
  hideNsfw: boolean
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

  React.useEffect(() => {
    if (pageOutOfRange) setPage(totalPages)
  }, [pageOutOfRange, totalPages])

  return (
    <section
      className="flex flex-col gap-3"
      aria-label="Tracker 观测到的零做种种子"
    >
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
      ) : directory.data.items.length > 0 ? (
        <>
          <Card className="gap-0 overflow-hidden py-0">
            <Table aria-label="零做种种子">
              <TableHeader>
                <TableRow>
                  <TableHead>ID</TableHead>
                  <TableHead>种子</TableHead>
                  <TableHead>分类</TableHead>
                  <TableHead>体积</TableHead>
                  <TableHead>上传者</TableHead>
                  <TableHead>做种 / 下载</TableHead>
                  <TableHead>断种时长</TableHead>
                  <TableHead>Tracker 更新时间</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {directory.data.items.map((seed) => (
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
                    <TableCell>{seed.category}</TableCell>
                    <TableCell>{formatBytes(seed.size_bytes)}</TableCell>
                    <TableCell>{seed.uploader}</TableCell>
                    <TableCell>
                      {seed.seeders} / {formatInteger(seed.leechers)}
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
                ))}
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
              <EmptyTitle>当前没有观察到零做种种子</EmptyTitle>
            </EmptyHeader>
          </Empty>
        </Card>
      )}
    </section>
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
