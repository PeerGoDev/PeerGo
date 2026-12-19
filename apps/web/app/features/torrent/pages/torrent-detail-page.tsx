import * as React from "react"
import { Link, useLocation, useParams } from "react-router"
import {
  CircleAlertIcon,
  CircleCheckIcon,
  CopyIcon,
  EyeOffIcon,
  FileArchiveIcon,
  FileIcon,
  FolderOpenIcon,
  HashIcon,
  RefreshCwIcon,
  WrenchIcon,
  ZapIcon,
} from "lucide-react"

import {
  Alert,
  AlertAction,
  AlertDescription,
  AlertTitle,
} from "~/components/ui/alert"
import { Badge } from "~/components/ui/badge"
import { Button } from "~/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "~/components/ui/card"
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "~/components/ui/empty"
import { Skeleton } from "~/components/ui/skeleton"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "~/components/ui/tooltip"
import { useWebSession } from "~/features/auth/api/session.mutations"
import { useCapabilities } from "~/features/authz/api/capabilities.queries"
import { ContentTipDialog } from "~/features/economy/components/content-tip-dialog"
import { parseTorrentId } from "~/features/torrent/api/torrent.download"
import {
  type TorrentPublicDetail,
  useTorrentDetail,
  useTorrentFiles,
  useTorrentSwarm,
} from "~/features/torrent/api/torrent.queries"
import { TorrentDownloadButton } from "~/features/torrent/components/torrent-download-button"
import {
  TorrentCoverImage,
  torrentCoverFallbackClass,
} from "~/features/torrent/components/torrent-cover-image"
import { TorrentCoverPreview } from "~/features/torrent/components/torrent-cover-preview"
import { torrentPromotionLabel } from "~/features/torrent/components/torrent-promotion"
import { TorrentBookmarkButton } from "~/features/torrent/components/torrent-bookmark-button"
import { TorrentPromotionProductDialog } from "~/features/torrent/components/torrent-promotion-product-dialog"
import { TorrentSticky } from "~/features/torrent/components/torrent-promotion"
import { OffsetPagination } from "~/shared/components/offset-pagination"
import { TorrentCommentsCard } from "~/features/torrent/components/torrent-comments-card"
import { TorrentPeerListCard } from "~/features/torrent/components/torrent-peer-list-card"
import { TorrentSwarmOverview } from "~/features/torrent/components/torrent-swarm-overview"
import { TorrentRichContent } from "~/features/torrent/components/torrent-rich-content"
import { TorrentRelatedVersions } from "~/features/torrent/components/torrent-related-versions"
import { TorrentReportDialog } from "~/features/torrent/components/torrent-report-dialog"
import { TorrentReseedButton } from "~/features/torrent/components/torrent-reseed-button"
import { TorrentReseedReward } from "~/features/torrent/components/torrent-reseed-reward"
import {
  TorrentReseedBounty,
  ZeroSeedRescueAction,
  useReseedBountyList,
} from "~/features/torrent/components/reseed-bounty-actions"

import {
  type TorrentBookmarkControls,
  useTorrentBookmarkControls,
} from "~/features/torrent/hooks/use-torrent-bookmark-controls"
import { formatTorrentSize } from "~/features/torrent/model/format"
import { hasCapability } from "~/features/staff/model/capability"
import { ApiProblemError } from "~/shared/api/problem"
import { PageLayout } from "~/shared/components/page-layout"
import {
  formatCompactDate,
  formatCompactDateTime,
  formatDateTime,
} from "~/shared/formatters/date-time"
import { formatInteger } from "~/shared/formatters/integer"
import { cn } from "~/lib/utils"

const filePageSize = 50

export function TorrentDetailPage() {
  const { torrentId: routeTorrentId } = useParams()
  const location = useLocation()
  const torrentId = parseTorrentId(routeTorrentId)
  const validTorrentId = torrentId !== undefined
  const detail = useTorrentDetail(torrentId ?? 0, validTorrentId)
  const session = useWebSession()
  const bookmarkTorrentIds = React.useMemo(
    () =>
      torrentId === undefined || detail.data?.state !== "published"
        ? []
        : [torrentId],
    [detail.data?.state, torrentId]
  )
  const bookmarkControls = useTorrentBookmarkControls(bookmarkTorrentIds)

  if (!validTorrentId) {
    return (
      <PageLayout>
        <TorrentDetailUnavailable invalidId />
      </PageLayout>
    )
  }
  if (detail.isPending) {
    return (
      <PageLayout>
        <TorrentDetailSkeleton />
      </PageLayout>
    )
  }
  if (detail.isError) {
    return (
      <PageLayout>
        <TorrentDetailUnavailable
          notFound={
            detail.error instanceof ApiProblemError &&
            detail.error.status === 404
          }
          retry={() => void detail.refetch()}
        />
      </PageLayout>
    )
  }
  if (!detail.data) {
    return null
  }

  return (
    <PageLayout className="gap-6">
      {detail.data.state === "pending_review" ? (
        <PendingUploaderNotice
          automaticDownload={pendingUploadDownloadState(
            location.state,
            detail.data.id
          )}
        />
      ) : null}
      <TorrentDetailContent
        detail={detail.data}
        bookmarkControls={bookmarkControls}
        userId={session.data?.user.id}
        csrfToken={session.data?.csrf_token}
      />
      <TorrentRichContent
        torrentId={detail.data.id}
        torrentTitle={detail.data.title}
        torrentSubtitle={detail.data.subtitle}
        torrentSizeBytes={detail.data.total_size_bytes}
        screenshotCount={detail.data.screenshot_count}
      />
      <TorrentFilesCard
        key={detail.data.id}
        torrentId={detail.data.id}
        infoHash={detail.data.info_hash_v1}
      />
      {detail.data.state === "published" ? (
        <>
          <TorrentRelatedVersions torrentId={detail.data.id} />
          <TorrentPeerListCard torrentId={detail.data.id} />
          <TorrentCommentsCard torrentId={detail.data.id} />
        </>
      ) : null}
    </PageLayout>
  )
}

function PendingUploaderNotice({
  automaticDownload,
}: {
  automaticDownload?: "completed" | "failed"
}) {
  const failed = automaticDownload === "failed"
  const completed = automaticDownload === "completed"
  return (
    <Alert variant={failed ? "destructive" : "default"}>
      {failed ? <CircleAlertIcon /> : <CircleCheckIcon />}
      <AlertTitle>
        {failed ? "种子已提交，自动下载未完成" : "种子已提交并进入审核"}
      </AlertTitle>
      <AlertDescription>
        {failed
          ? "当前页面仍可由你私密查看，请点击右侧“下载种子”后立即加入 BT 客户端做种。"
          : completed
            ? "专属种子文件已自动下载。待审核期间仅你和审核人员可查看，你现在就可以加入 BT 客户端开始做种。"
            : "待审核期间仅你和审核人员可查看；你可以使用右侧下载按钮取得专属种子并立即开始做种。"}
      </AlertDescription>
    </Alert>
  )
}

function pendingUploadDownloadState(
  value: unknown,
  torrentId: number
): "completed" | "failed" | undefined {
  if (!value || typeof value !== "object") return undefined
  const submission = (value as Record<string, unknown>).torrentSubmission
  if (!submission || typeof submission !== "object") return undefined
  const candidate = submission as Record<string, unknown>
  if (candidate.id !== torrentId) return undefined
  return candidate.automaticDownload === "completed" ||
    candidate.automaticDownload === "failed"
    ? candidate.automaticDownload
    : undefined
}

function TorrentDetailContent({
  detail,
  bookmarkControls,
  userId,
  csrfToken,
}: {
  detail: TorrentPublicDetail
  bookmarkControls: TorrentBookmarkControls
  userId?: string
  csrfToken?: string
}) {
  const groupedFacets = groupTorrentFacets(detail)
  const inlineFacets = groupedFacets.filter(
    (facet) => facet.values.length === 1
  )
  const tagFacets = groupedFacets.filter((facet) => facet.values.length > 1)
  const rescueList = useReseedBountyList(userId, [detail.id])
  const bountyPolicy = rescueList.data?.policy
  const rescueRows = rescueList.data?.rescues ?? []
  // 与补种中心列表保持同一套判定：只认活跃认领，历史作废/结算记录不算占位。
  const activeRescue = rescueRows.find(
    (item) =>
      item.torrent_id === detail.id &&
      !item.settled_at &&
      !item.cancelled_at &&
      Date.parse(item.month_end) > Date.now()
  )
  const recentRescueCancel = rescueRows.find(
    (item) =>
      item.torrent_id === detail.id && item.mine && Boolean(item.cancelled_at)
  )
  const openReseedOffer = rescueList.data?.items?.find(
    (item) => item.torrent_id === detail.id
  )
  const promotionLabel = torrentPromotionLabel(detail.promotion)
  const published = detail.state === "published"
  const swarm = useTorrentSwarm(detail.id, published)
  const hasNoSeeders =
    published &&
    swarm.isSuccess &&
    swarm.data.confidence === "fresh" &&
    swarm.data.seeders === 0
  const displayedAt = detail.published_at ?? detail.submitted_at

  return (
    <Card className="gap-0 py-0">
      <CardContent className="p-4 sm:p-6">
        <div className="mb-3.5 flex items-start justify-between gap-4">
          <h1 className="min-w-0 flex-1 text-base leading-snug font-semibold tracking-title break-words sm:text-lg">
            {detail.title}
          </h1>
          <div className="flex shrink-0 items-center justify-end gap-1.5">
            {published ? (
              <TorrentBookmarkButton
                torrentId={detail.id}
                torrentName={detail.title}
                controls={bookmarkControls}
                iconVariant="outline"
                iconSize="icon-sm"
                className="aria-pressed:border-warning/40 aria-pressed:text-warning-foreground"
              />
            ) : null}
            <TorrentManageShortcut
              torrentId={detail.id}
              torrentTitle={detail.title}
              userId={userId}
            />
          </div>
        </div>

        <div className="flex min-w-0 gap-4 max-md:flex-wrap sm:gap-[1.125rem]">
          <TorrentCoverPreview
            torrentId={detail.id}
            title={detail.title}
            disabled={detail.screenshot_count === 0}
            triggerClassName={cn(
              "relative w-24 shrink-0 self-start overflow-hidden rounded-lg border bg-muted sm:w-32 md:w-[9.375rem]",
              // Migrated images are intentionally absent. Preserve the same
              // desktop cover slot as PtYes so the statistics rail and the
              // following MediaInfo card do not jump upward for legacy rows.
              detail.screenshot_count === 0 && "h-36 md:h-[13.125rem]"
            )}
          >
            <Badge className="absolute top-1.5 left-1.5 z-10 h-4 rounded-sm px-1.5 text-[0.625rem] font-medium">
              封面
            </Badge>
            <TorrentCoverImage
              torrentId={detail.id}
              title={detail.title}
              available={detail.screenshot_count > 0}
              className="h-auto max-h-56 w-full object-contain max-sm:max-h-40"
              fallbackClassName={cn(
                torrentCoverFallbackClass,
                "px-2 text-center text-xs [&_svg]:size-7"
              )}
              fallbackLabel="暂无封面"
            />
          </TorrentCoverPreview>

          <div className="flex min-w-0 flex-1 flex-col gap-2.5 max-md:basis-[55%]">
            {detail.subtitle ? (
              <p className="text-sm text-muted-foreground">{detail.subtitle}</p>
            ) : null}

            <dl className="flex flex-wrap items-center gap-x-[1.125rem] gap-y-1.5 text-sm">
              <div className="flex min-w-0 items-baseline gap-1">
                <dt className="text-faint">分类:</dt>
                <dd>
                  <Link
                    to={`/torrents?category=${encodeURIComponent(detail.category.id)}`}
                    className="font-medium text-link hover:underline hover:underline-offset-4"
                  >
                    {detail.category.name}
                  </Link>
                </dd>
              </div>
              {inlineFacets.map((facet) => (
                <InlineDetailFact
                  key={facet.id}
                  label={facet.name}
                  value={facet.values[0] ?? "-"}
                />
              ))}
              <InlineDetailFact
                label="大小"
                value={
                  <span className="font-mono tabular-nums">
                    {formatTorrentSize(detail.total_size_bytes)}
                  </span>
                }
              />
            </dl>

            {detail.external_identifiers.length > 0 ? (
              <div className="flex flex-wrap items-center gap-2">
                {sortExternalIdentifiers(detail.external_identifiers).map(
                  (identifier) => {
                    const href = externalIdentifierURL(
                      identifier.provider,
                      identifier.external_id
                    )
                    return href ? (
                      <a
                        key={`${identifier.provider}:${identifier.external_id}`}
                        href={href}
                        target="_blank"
                        rel="noreferrer"
                        className={cn(
                          "inline-flex h-5 items-center gap-1.5 rounded-md px-2 text-2xs font-semibold transition-[filter] hover:brightness-110",
                          externalIdentifierBadgeClass(identifier.provider)
                        )}
                      >
                        {externalIdentifierLabel(identifier.provider)}
                        <span className="font-normal opacity-80">暂无</span>
                      </a>
                    ) : null
                  }
                )}
              </div>
            ) : null}

            {tagFacets.length > 0 ? (
              <dl className="flex flex-col gap-1.5 text-xs">
                {tagFacets.map((facet) => (
                  <div key={facet.id} className="flex items-start gap-1.5">
                    <dt className="shrink-0 leading-[1.125rem] text-faint">
                      {facet.name}:
                    </dt>
                    <dd className="flex flex-wrap gap-1.5">
                      {facet.values.map((value) => (
                        <Badge key={value} variant="secondary">
                          {value}
                        </Badge>
                      ))}
                    </dd>
                  </div>
                ))}
              </dl>
            ) : null}
          </div>

          <div className="grid w-full shrink-0 grid-cols-3 gap-2 self-start *:data-[slot=button]:px-2 md:flex md:w-[9.75rem] md:flex-col md:*:data-[slot=button]:px-4">
            <TorrentDownloadButton
              torrentId={detail.id}
              torrentName={detail.title}
              purchaseAware={published}
              hasNoSeeders={hasNoSeeders}
              showLabel
              showCopyAction
              className="col-span-full h-10 w-full"
            />
            {hasNoSeeders ? (
              <div className="col-span-full grid gap-2">
                <p className="text-xs text-warning-foreground">
                  暂无做种者，内容可能无法下载完成。
                </p>
                {userId && csrfToken ? (
                  <>
                    <TorrentReseedButton
                      key={`${userId}:${detail.id}`}
                      torrentId={detail.id}
                      userId={userId}
                      csrfToken={csrfToken}
                    />
                    {bountyPolicy && bountyPolicy.rescue_enabled ? (
                      activeRescue ? (
                        <div className="grid gap-1">
                          <Button size="sm" variant="outline" disabled>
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
                      ) : openReseedOffer ? (
                        <div className="grid gap-1">
                          <Button size="sm" variant="outline" disabled>
                            已有进行中悬赏
                          </Button>
                          <p className="text-xs text-muted-foreground">
                            {formatInteger(openReseedOffer.amount)} 魔力 ·{" "}
                            <Link
                              className="text-link"
                              to="/torrents/reseed?view=bounty"
                            >
                              去悬赏区接单
                            </Link>
                          </p>
                        </div>
                      ) : recentRescueCancel ? (
                        <div className="grid gap-1">
                          <Button size="sm" variant="outline" disabled>
                            暂不可认领
                          </Button>
                          <p className="text-xs text-muted-foreground">
                            你近期作废过这颗种子，30 天内不能重新认领。
                          </p>
                        </div>
                      ) : (
                        <div className="grid gap-1">
                          <p className="text-xs leading-tight text-muted-foreground">
                            0 种救援：认领后 {bountyPolicy.rescue_window_days}{" "}
                            天窗口，累计做种满 {bountyPolicy.rescue_first_hours}{" "}
                            小时得{" "}
                            {formatInteger(bountyPolicy.rescue_first_magic)}
                            、满 {bountyPolicy.rescue_top_hours} 小时得{" "}
                            {formatInteger(bountyPolicy.rescue_top_magic)}{" "}
                            魔力；{bountyPolicy.rescue_idle_grace_hours}{" "}
                            小时未开始做种自动作废。
                          </p>
                          <ZeroSeedRescueAction
                            torrentId={detail.id}
                            csrfToken={csrfToken}
                            policy={bountyPolicy}
                          />
                        </div>
                      )
                    ) : null}
                  </>
                ) : null}
              </div>
            ) : null}
            {published ? (
              <>
                <TorrentPromotionProductDialog
                  torrentId={detail.id}
                  torrentTitle={detail.title}
                />
                <ContentTipDialog
                  target={{
                    kind: "torrent",
                    torrentId: detail.id,
                    title: detail.title,
                  }}
                  userId={userId}
                  csrfToken={csrfToken}
                  buttonVariant="outline"
                  buttonSize="default"
                  className="w-full"
                />
                <TorrentReportDialog
                  torrentId={detail.id}
                  torrentTitle={detail.title}
                />
                <TorrentReseedBounty
                  torrentId={detail.id}
                  sizeBytes={detail.total_size_bytes}
                />
                {bountyPolicy ? (
                  <p className="col-span-full text-xs leading-tight text-muted-foreground">
                    个人悬赏规则：{bountyPolicy.fee_percent}%
                    入池（结算成功才收），做种 {bountyPolicy.seeding_hours} 小时
                    + 续保 {bountyPolicy.continuation_days} 天，
                    {bountyPolicy.acceptance_days} 天无人接单全额退。
                  </p>
                ) : null}
              </>
            ) : null}
          </div>
        </div>

        {published && swarm.isSuccess && swarm.data.reseed_reward ? (
          <div className="mt-4">
            <TorrentReseedReward reward={swarm.data.reseed_reward} />
          </div>
        ) : null}

        <div className="mt-4 flex flex-wrap items-center gap-x-4 gap-y-3 border-t pt-3.5">
          <div className="flex items-center gap-2">
            {published ? (
              <TorrentSticky stickyUntil={detail.sticky_until} />
            ) : (
              <Badge variant="warning">待审核</Badge>
            )}
            {published && promotionLabel ? (
              <div className="inline-flex h-7 items-center gap-1.5 rounded-md bg-destructive/10 px-3 text-sm font-semibold text-destructive">
                <ZapIcon className="size-3.5" />
                <span>{promotionLabel}</span>
                {detail.promotion_ends_at ? (
                  <span className="text-xs font-normal opacity-75">
                    至{" "}
                    <time dateTime={detail.promotion_ends_at}>
                      {formatCompactDate(detail.promotion_ends_at)}
                    </time>
                  </span>
                ) : null}
              </div>
            ) : null}
          </div>
          {published ? (
            <TorrentSwarmOverview
              swarm={swarm}
              compact
              showFreshness={false}
              className="w-auto"
            />
          ) : null}
          <dl className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs md:ml-auto">
            <InlineDetailFact
              label="上传者"
              value={
                detail.anonymous ? (
                  <span className="inline-flex items-center gap-1 text-muted-foreground">
                    <EyeOffIcon className="size-3.5" />
                    匿名
                  </span>
                ) : (
                  detail.uploader_display_name
                )
              }
            />
            <InlineDetailFact
              label={published ? "发布时间" : "提交时间"}
              value={
                <>
                  <span className="font-mono font-normal text-muted-foreground tabular-nums">
                    {formatCompactDateTime(displayedAt)}
                  </span>
                  <span className="font-normal text-faint">
                    （{formatTimeAgo(displayedAt)}）
                  </span>
                </>
              }
            />
          </dl>
        </div>
      </CardContent>
    </Card>
  )
}

function TorrentManageShortcut({
  torrentId,
  torrentTitle,
  userId,
}: {
  torrentId: number
  torrentTitle: string
  userId?: string
}) {
  const capabilities = useCapabilities(userId)
  if (!hasCapability(capabilities.data, "staff.session.create.self")) {
    return null
  }
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant="outline"
            size="icon-sm"
            nativeButton={false}
            render={
              <Link
                to={`/staff/content/torrents?query=${encodeURIComponent(torrentId)}`}
                aria-label={`管理“${torrentTitle}”`}
              />
            }
          />
        }
      >
        <WrenchIcon />
      </TooltipTrigger>
      <TooltipContent>管理种子</TooltipContent>
    </Tooltip>
  )
}

function InlineDetailFact({
  label,
  value,
}: {
  label: string
  value: React.ReactNode
}) {
  return (
    <div className="flex min-w-0 items-baseline gap-1">
      <dt className="shrink-0 text-faint">{label}:</dt>
      <dd className="font-medium break-words text-foreground">{value}</dd>
    </div>
  )
}

function formatTimeAgo(value: string) {
  const timestamp = Date.parse(value)
  if (!Number.isFinite(timestamp)) return "时间未知"

  const seconds = Math.max(0, Math.floor((Date.now() - timestamp) / 1_000))
  if (seconds < 60) return "刚刚"
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes}分钟前`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours}小时前`
  const days = Math.floor(hours / 24)
  if (days < 30) return `${days}天前`
  const months = Math.floor(days / 30)
  if (months < 12) return `${months}个月前`
  return `${Math.floor(months / 12)}年前`
}

function groupTorrentFacets(detail: TorrentPublicDetail) {
  const grouped = new Map<
    string,
    { id: string; name: string; values: string[] }
  >()
  for (const facet of detail.facets) {
    const current = grouped.get(facet.facet_id)
    if (current) {
      current.values.push(facet.option_label)
      continue
    }
    grouped.set(facet.facet_id, {
      id: facet.facet_id,
      name: facet.facet_name,
      values: [facet.option_label],
    })
  }
  return [...grouped.values()]
}

function externalIdentifierLabel(provider: string) {
  switch (provider) {
    case "imdb":
      return "IMDb"
    case "douban":
      return "豆瓣"
    case "tmdb":
      return "TMDB"
    case "bangumi":
      return "Bangumi"
    case "steam":
      return "Steam"
    default:
      return provider
  }
}

function sortExternalIdentifiers(
  identifiers: TorrentPublicDetail["external_identifiers"]
) {
  const providerOrder = ["imdb", "douban", "tmdb", "bangumi", "steam"]
  const priority = (provider: string) => {
    const index = providerOrder.indexOf(provider)
    return index === -1 ? providerOrder.length : index
  }
  return [...identifiers].sort(
    (left, right) => priority(left.provider) - priority(right.provider)
  )
}

function externalIdentifierBadgeClass(provider: string) {
  switch (provider) {
    case "imdb":
      return "bg-[#f5c518] text-[#1f232b]"
    case "douban":
      return "bg-action-success text-white"
    case "tmdb":
      return "bg-info text-white"
    case "bangumi":
      return "bg-[#f09199] text-[#1f232b]"
    case "steam":
      return "bg-[#1b2838] text-white"
    default:
      return "border bg-secondary text-secondary-foreground"
  }
}

function externalIdentifierURL(provider: string, externalId: string) {
  switch (provider) {
    case "imdb":
      return `https://www.imdb.com/title/${externalId}/`
    case "douban":
      return `https://movie.douban.com/subject/${externalId}/`
    case "bangumi":
      return `https://bgm.tv/subject/${externalId}`
    case "steam":
      return `https://store.steampowered.com/app/${externalId}/`
    default:
      // TMDB IDs are media-type dependent, so the API should not invent a
      // movie or TV route without an explicit type in the persisted metadata.
      return null
  }
}

function TorrentFilesCard({
  torrentId,
  infoHash,
}: {
  torrentId: number
  infoHash: string
}) {
  const [offset, setOffset] = React.useState(0)
  const [expanded, setExpanded] = React.useState(false)
  const [copied, setCopied] = React.useState(false)
  const files = useTorrentFiles(torrentId, filePageSize, offset)
  const visibleFiles = files.data
    ? expanded
      ? files.data.items
      : files.data.items.slice(0, 5)
    : []

  function changeOffset(nextOffset: number) {
    setExpanded(false)
    setOffset(nextOffset)
  }

  async function copyInfoHash() {
    await navigator.clipboard.writeText(infoHash)
    setCopied(true)
    globalThis.setTimeout(() => setCopied(false), 2_000)
  }

  return (
    <Card className="gap-0 py-0" aria-labelledby="torrent-files-title">
      <CardHeader className="p-(--card-spacing) pb-2">
        <CardTitle
          id="torrent-files-title"
          className="flex flex-wrap items-center justify-between gap-2"
        >
          <span className="flex items-center gap-2">
            <FileArchiveIcon className="size-4" />
            文件列表
            {files.data
              ? `（${files.data.total.toLocaleString("zh-CN")} 个文件）`
              : ""}
          </span>
          <span className="flex min-w-0 items-center gap-1.5 text-sm font-normal tracking-normal">
            <HashIcon className="size-3.5 shrink-0 text-faint" />
            <code className="max-w-[140px] truncate font-mono text-2xs text-faint sm:max-w-[220px] md:max-w-xs">
              {infoHash}
            </code>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="text-muted-foreground"
              aria-label="复制 Info Hash"
              onClick={() => void copyInfoHash()}
            >
              {copied ? (
                <CircleCheckIcon className="text-success-foreground" />
              ) : (
                <CopyIcon />
              )}
            </Button>
          </span>
        </CardTitle>
      </CardHeader>
      <CardContent className="px-(--card-spacing) pb-(--card-spacing)">
        {files.isPending && <TorrentFilesSkeleton />}
        {files.isError && (
          <Alert variant="destructive">
            <CircleAlertIcon />
            <AlertTitle>文件清单暂时不可用</AlertTitle>
            <AlertDescription>
              种子可能已停止公开，也可能是服务暂时繁忙，请稍后重试。
            </AlertDescription>
            <AlertAction>
              <Button
                variant="outline"
                size="sm"
                onClick={() => void files.refetch()}
              >
                <RefreshCwIcon data-icon="inline-start" />
                重试
              </Button>
            </AlertAction>
          </Alert>
        )}
        {files.data && files.data.items.length === 0 && (
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <FolderOpenIcon />
              </EmptyMedia>
              <EmptyTitle>这一页没有文件</EmptyTitle>
              <EmptyDescription>返回上一页查看，或稍后重试。</EmptyDescription>
            </EmptyHeader>
          </Empty>
        )}
        {files.data && files.data.items.length > 0 && (
          <>
            <div className="flex flex-col">
              {visibleFiles.map((file) => (
                <div
                  key={file.file_index}
                  className="flex min-h-9 items-center justify-between gap-4 border-t py-2 text-sm first:border-t-0"
                >
                  <div className="flex min-w-0 flex-1 items-center gap-2">
                    <FileIcon className="size-3.5 shrink-0 text-faint" />
                    <span className="truncate" title={file.display_path}>
                      {file.display_path}
                    </span>
                    {file.is_padding ? (
                      <Badge variant="outline">填充</Badge>
                    ) : null}
                  </div>
                  <span className="shrink-0 font-mono text-xs text-faint tabular-nums">
                    {formatTorrentSize(file.size_bytes)}
                  </span>
                </div>
              ))}
            </div>

            {files.data.items.length > 5 ? (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="mt-1 w-full rounded-t-none border-t border-t-border text-xs font-normal text-faint hover:text-foreground"
                onClick={() => setExpanded((current) => !current)}
              >
                {expanded
                  ? "收起文件列表 ▲"
                  : `展开全部 ${files.data.items.length.toLocaleString("zh-CN")} 个文件 ▼`}
              </Button>
            ) : null}

            {files.data.total > files.data.limit ? (
              <OffsetPagination
                total={files.data.total}
                limit={files.data.limit}
                offset={files.data.offset}
                onOffsetChange={changeOffset}
                ariaLabel="种子文件分页"
                summaryLabel="文件"
                buttonVariant="ghost"
                className="mt-3 border-t pt-3"
              />
            ) : null}
          </>
        )}
      </CardContent>
    </Card>
  )
}

function TorrentDetailUnavailable({
  invalidId = false,
  notFound = false,
  retry,
}: {
  invalidId?: boolean
  notFound?: boolean
  retry?: () => void
}) {
  const unavailable = invalidId || notFound
  if (unavailable) {
    return (
      <div className="flex min-h-[calc(100svh-12rem)] items-center justify-center">
        <div className="flex flex-col items-center text-center">
          <span className="mb-4 flex size-12 items-center justify-center rounded-xl border border-destructive/25 bg-destructive/10 text-destructive">
            <CircleAlertIcon className="size-6" />
          </span>
          <p className="mb-1 text-lg font-semibold tracking-title text-destructive">
            种子不存在
          </p>
          <p className="mb-5 text-sm text-muted-foreground">
            链接可能已失效，或种子尚未公开发布。
          </p>
          <Button nativeButton={false} render={<Link to="/" />}>
            返回首页
          </Button>
        </div>
      </div>
    )
  }

  return (
    <div className="flex min-h-[calc(100svh-12rem)] items-center justify-center">
      <div className="flex flex-col items-center text-center">
        <span className="mb-4 flex size-12 items-center justify-center rounded-xl border border-destructive/25 bg-destructive/10 text-destructive">
          <CircleAlertIcon className="size-6" />
        </span>
        <p className="mb-5 text-lg font-semibold tracking-title text-destructive">
          种子暂时无法读取
        </p>
        <div className="flex justify-center gap-2">
          <Button
            variant="outline"
            nativeButton={false}
            render={<Link to="/" />}
          >
            返回首页
          </Button>
          {retry ? (
            <Button onClick={retry}>
              <RefreshCwIcon data-icon="inline-start" />
              重试
            </Button>
          ) : null}
        </div>
      </div>
    </div>
  )
}

function TorrentDetailSkeleton() {
  return (
    <div
      className="flex flex-col gap-5"
      aria-label="正在加载种子详情"
      aria-busy="true"
    >
      <Skeleton className="h-7 w-28" />
      <Card size="sm">
        <CardHeader>
          <CardTitle>
            <Skeleton className="h-7 w-4/5" />
          </CardTitle>
          <CardDescription>
            <Skeleton className="h-4 w-2/5" />
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4 sm:grid-cols-[7rem_minmax(0,1fr)]">
          <Skeleton className="aspect-[2/3] w-24 justify-self-center sm:w-full" />
          <div className="grid content-start gap-4 sm:grid-cols-2 lg:grid-cols-4">
            {Array.from({ length: 4 }, (_, index) => (
              <Skeleton key={index} className="h-10 w-full" />
            ))}
          </div>
        </CardContent>
      </Card>
      <TorrentFilesSkeleton />
    </div>
  )
}

function TorrentFilesSkeleton() {
  return (
    <div
      className="flex flex-col gap-3"
      aria-label="正在加载文件清单"
      aria-busy="true"
    >
      {Array.from({ length: 5 }, (_, index) => (
        <Skeleton key={index} className="h-10 w-full" />
      ))}
    </div>
  )
}
