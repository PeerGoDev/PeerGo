import { Popover } from "@base-ui/react/popover"
import * as React from "react"
import { Link } from "react-router"
import {
  AwardIcon,
  ChevronDownIcon,
  ChevronUpIcon,
  CircleAlertIcon,
  CoinsIcon,
  DownloadIcon,
  LogInIcon,
  RefreshCwIcon,
  ShoppingBagIcon,
  SparklesIcon,
  UploadIcon,
  UserPlusIcon,
  ZapIcon,
} from "lucide-react"

import {
  Alert,
  AlertAction,
  AlertDescription,
  AlertTitle,
} from "~/components/ui/alert"
import { Badge } from "~/components/ui/badge"
import { Button, buttonVariants } from "~/components/ui/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardFooter,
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
import { Separator } from "~/components/ui/separator"
import { Skeleton } from "~/components/ui/skeleton"
import { Spinner } from "~/components/ui/spinner"
import { ToggleGroup, ToggleGroupItem } from "~/components/ui/toggle-group"
import { useWebSession } from "~/features/auth/api/session.mutations"
import {
  type MemberMedal,
  type MemberMedalOverview,
  useMemberMedals,
  usePurchaseMedal,
  useUpdateMedalPriority,
  useUpdateMedalWearing,
} from "~/features/economy/api/medals.queries"
import { MedalArtwork } from "~/features/economy/components/medal-artwork"
import { cn } from "~/lib/utils"
import { requestErrorDescription } from "~/shared/api/problem"
import { PageLayout } from "~/shared/components/page-layout"
import { formatCompactDateTime } from "~/shared/formatters/date-time"
import { formatInteger } from "~/shared/formatters/integer"

type MedalFilter = "owned" | "wearing" | "shop"

export function MedalsPage() {
  const session = useWebSession()
  const medals = useMemberMedals(session.data?.user.id)
  const purchase = usePurchaseMedal()
  const wearing = useUpdateMedalWearing()
  const priority = useUpdateMedalPriority()
  const [filter, setFilter] = React.useState<MedalFilter>("owned")
  const csrfToken = session.data?.csrf_token ?? ""
  const purchaseRequestIds = React.useRef(new Map<string, string>())
  const mutationError = purchase.error ?? wearing.error ?? priority.error

  if (session.isPending || (session.data && medals.isPending)) {
    return <MedalsPageSkeleton />
  }

  return (
    <PageLayout>
      {session.isError ? (
        <Alert variant="destructive">
          <CircleAlertIcon />
          <AlertTitle>会话状态暂时无法读取</AlertTitle>
          <AlertDescription>
            {requestErrorDescription(session.error, "请稍后刷新页面。")}
          </AlertDescription>
        </Alert>
      ) : null}

      {!session.isError && !session.data ? (
        <Card>
          <CardHeader>
            <CardTitle>需要登录</CardTitle>
            <CardDescription>
              登录后可查看、购买和佩戴自己的勋章。
            </CardDescription>
          </CardHeader>
          <CardContent>
            <Link to="/login" className={buttonVariants()}>
              <LogInIcon data-icon="inline-start" />
              前往登录
            </Link>
          </CardContent>
        </Card>
      ) : null}

      {session.data && medals.isError ? (
        <Alert variant="destructive">
          <CircleAlertIcon />
          <AlertTitle>勋章暂时无法读取</AlertTitle>
          <AlertDescription>
            {requestErrorDescription(medals.error, "请稍后重试。")}
          </AlertDescription>
          <AlertAction>
            <Button
              variant="outline"
              size="sm"
              onClick={() => void medals.refetch()}
            >
              <RefreshCwIcon data-icon="inline-start" />
              重试
            </Button>
          </AlertAction>
        </Alert>
      ) : null}

      {mutationError ? (
        <Alert variant="destructive">
          <CircleAlertIcon />
          <AlertTitle>勋章操作未完成</AlertTitle>
          <AlertDescription>
            {requestErrorDescription(mutationError, "请刷新页面后重试。")}
          </AlertDescription>
        </Alert>
      ) : null}

      {session.data && medals.data ? (
        <MedalCenter
          overview={medals.data}
          filter={filter}
          onFilterChange={setFilter}
          busyMedalId={
            purchase.variables?.medalId ??
            wearing.variables?.medalId ??
            priority.variables?.medalId
          }
          onPurchase={async (medal) => {
            const idempotencyKey =
              purchaseRequestIds.current.get(medal.id) ?? crypto.randomUUID()
            purchaseRequestIds.current.set(medal.id, idempotencyKey)
            await purchase.mutateAsync({
              medalId: Number(medal.id),
              csrfToken,
              idempotencyKey,
            })
            purchaseRequestIds.current.delete(medal.id)
          }}
          onWearing={(medal, nextWearing) =>
            wearing.mutate({
              medalId: Number(medal.id),
              expectedVersion: medal.holding?.version ?? 0,
              wearing: nextWearing,
              csrfToken,
            })
          }
          onPriority={(medal, direction) =>
            priority.mutate({
              medalId: Number(medal.id),
              expectedVersion: medal.holding?.version ?? 0,
              direction,
              csrfToken,
            })
          }
        />
      ) : null}
    </PageLayout>
  )
}

function MedalCenter({
  overview,
  filter,
  onFilterChange,
  busyMedalId,
  onPurchase,
  onWearing,
  onPriority,
}: {
  overview: MemberMedalOverview
  filter: MedalFilter
  onFilterChange: (filter: MedalFilter) => void
  busyMedalId?: number
  onPurchase: (medal: MemberMedal) => Promise<void>
  onWearing: (medal: MemberMedal, wearing: boolean) => void
  onPriority: (medal: MemberMedal, direction: "up" | "down") => void
}) {
  const items = filteredMedals(overview.items, filter)
  const wearingItems = filteredMedals(overview.items, "wearing")
  const sortableItems = wearingItems.filter(
    (item) => !item.is_workgroup && !item.holding?.sicbo_slot
  )

  return (
    <>
      <header className="flex flex-wrap items-end justify-between gap-x-4 gap-y-2 pt-1">
        <div className="flex min-w-0 flex-col gap-1">
          <h1 className="font-heading text-lg leading-tight font-semibold tracking-title">
            勋章中心
          </h1>
          <p className="text-xs text-muted-foreground">
            收集勋章，展示荣誉，获得加成
          </p>
        </div>
        <div className="flex items-baseline gap-2 rounded-lg border bg-card px-3 py-1.5 shadow-card">
          <span className="text-xs text-muted-foreground">当前魔力值</span>
          <span className="font-mono text-md font-semibold text-warning-foreground tabular-nums">
            {formatInteger(overview.magic_balance)}
          </span>
        </div>
      </header>

      <Card>
        <CardHeader>
          <CardTitle className="flex flex-wrap items-center gap-2">
            <ZapIcon aria-hidden="true" />
            当前勋章加成
            <Badge variant="secondary">
              {overview.wearing_count}/{overview.settings.maximum_wear_count}{" "}
              已佩戴
            </Badge>
          </CardTitle>
          <CardDescription>
            工作组勋章和骰宝称号勋章自动生效，不占普通佩戴名额。骰宝日榜、月榜各有一个专属位。下方加成已按站点上限封顶。
          </CardDescription>
        </CardHeader>
        <CardContent className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <BenefitMetric
            icon={UploadIcon}
            label="上传加成"
            value={formatBPS(overview.benefits.upload_bonus_bps, "+")}
          />
          <BenefitMetric
            icon={DownloadIcon}
            label="下载折扣"
            value={formatBPS(overview.benefits.download_discount_bps, "-")}
          />
          <BenefitMetric
            icon={SparklesIcon}
            label="魔力加成"
            value={formatBPS(overview.benefits.magic_bonus_bps, "+")}
          />
          <BenefitMetric
            icon={UserPlusIcon}
            label="邀请加成"
            value={`+${overview.benefits.invite_bonus}`}
          />
        </CardContent>
      </Card>

      <section className="flex flex-col gap-3" aria-label="勋章列表">
        <ToggleGroup
          value={[filter]}
          onValueChange={(values) => {
            const selected = values[0] as MedalFilter | undefined
            if (selected) onFilterChange(selected)
          }}
          variant="segment"
          size="sm"
          spacing={0.5}
          aria-label="切换勋章分类"
        >
          <MedalTab
            value="owned"
            label="我的勋章"
            count={overview.owned_count}
          />
          <MedalTab
            value="wearing"
            label="佩戴中"
            count={String(wearingItems.length)}
          />
          <MedalTab
            value="shop"
            label="勋章商店"
            count={overview.shop_count}
            icon={ShoppingBagIcon}
          />
        </ToggleGroup>

        {items.length === 0 ? (
          <Empty className="min-h-52 border">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <AwardIcon />
              </EmptyMedia>
              <EmptyTitle>这里还没有勋章</EmptyTitle>
              <EmptyDescription>
                {filter === "shop"
                  ? "当前商店暂无展示的勋章。"
                  : "获得勋章后会在这里展示。"}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <div className="grid gap-3 sm:gap-4 md:grid-cols-2">
            {items.map((medal) => {
              const wearingIndex = sortableItems.findIndex(
                (item) => item.id === medal.id
              )
              return (
                <MedalCard
                  key={medal.id}
                  medal={medal}
                  shop={filter === "shop"}
                  busy={busyMedalId === Number(medal.id)}
                  firstWearing={wearingIndex === 0}
                  lastWearing={wearingIndex === sortableItems.length - 1}
                  onPurchase={() => {
                    void onPurchase(medal).catch(() => undefined)
                  }}
                  onWearing={(next) => onWearing(medal, next)}
                  onPriority={(direction) => onPriority(medal, direction)}
                />
              )
            })}
          </div>
        )}
      </section>

      <Card size="sm">
        <CardHeader>
          <CardTitle>加成上限说明</CardTitle>
          <CardDescription>
            多枚有效勋章先相加，再按以下站点设置封顶。
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <Cap
            label="上传加成上限"
            value={formatBPS(overview.settings.maximum_upload_bonus_bps, "+")}
          />
          <Cap
            label="下载折扣上限"
            value={formatBPS(
              overview.settings.maximum_download_discount_bps,
              "-"
            )}
          />
          <Cap
            label="魔力加成上限"
            value={formatBPS(overview.settings.maximum_magic_bonus_bps, "+")}
          />
          <Cap
            label="邀请加成上限"
            value={`+${overview.settings.maximum_invite_bonus}`}
          />
        </CardContent>
      </Card>
    </>
  )
}

function BenefitMetric({
  icon: Icon,
  label,
  value,
}: {
  icon: typeof UploadIcon
  label: string
  value: string
}) {
  return (
    <dl className="flex min-w-0 items-center gap-3 rounded-lg border bg-muted/50 p-3">
      <span
        className="flex size-8 shrink-0 items-center justify-center rounded-md bg-primary/10 text-link [&_svg]:size-4"
        aria-hidden="true"
      >
        <Icon />
      </span>
      <div className="min-w-0">
        <dt className="truncate text-xs text-muted-foreground">{label}</dt>
        <dd className="font-mono text-md font-semibold tabular-nums">
          {value}
        </dd>
      </div>
    </dl>
  )
}

function MedalTab({
  value,
  label,
  count,
  icon: Icon,
}: {
  value: MedalFilter
  label: string
  count: string
  icon?: typeof AwardIcon
}) {
  return (
    <ToggleGroupItem value={value}>
      {Icon ? <Icon data-icon="inline-start" /> : null}
      {label}
      <span className="text-faint tabular-nums">{count}</span>
    </ToggleGroupItem>
  )
}

function MedalCard({
  medal,
  shop,
  busy,
  firstWearing,
  lastWearing,
  onPurchase,
  onWearing,
  onPriority,
}: {
  medal: MemberMedal
  shop: boolean
  busy: boolean
  firstWearing: boolean
  lastWearing: boolean
  onPurchase: () => void
  onWearing: (wearing: boolean) => void
  onPriority: (direction: "up" | "down") => void
}) {
  const holdingActive = isHoldingActive(medal)
  const commemorative = medal.holding?.state === "commemorative"
  const isWearing =
    holdingActive &&
    !commemorative &&
    (medal.is_workgroup || medal.holding?.state === "wearing")
  const image = medal.image_large_path ?? medal.image_small_path
  const displayOnly = shop && medal.acquisition_method !== "purchase"

  return (
    <Card
      className={cn(
        !displayOnly && isWearing && "border-primary/50 ring-1 ring-primary/15"
      )}
    >
      <CardHeader className="grid-cols-[4rem_1fr_auto] gap-x-4 gap-y-1 has-data-[slot=card-action]:grid-cols-[4rem_1fr_auto]">
        <Popover.Root>
          <Popover.Trigger
            openOnHover
            delay={150}
            closeDelay={100}
            aria-label={`查看勋章 ${medal.name} 大图`}
            className="row-span-2 flex size-16 items-center justify-center overflow-hidden rounded-lg border bg-muted focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          >
            <MedalArtwork name={medal.name} image={image} />
          </Popover.Trigger>
          <Popover.Portal>
            <Popover.Positioner sideOffset={8} className="z-50">
              <Popover.Popup className="flex w-56 flex-col items-center gap-2 rounded-xl border bg-popover p-4 text-center text-popover-foreground shadow-dialog outline-none">
                {/* 悬停预览用大图地址；未配置大图时回退到小图 */}
                <MedalArtwork
                  name={medal.name}
                  image={medal.image_large_path ?? medal.image_small_path}
                  className="size-40"
                />
                <Popover.Title className="text-sm font-medium break-words">
                  {medal.name}
                </Popover.Title>
                {medal.description ? (
                  <p className="text-xs leading-snug break-words whitespace-pre-line text-muted-foreground">
                    {medal.description}
                  </p>
                ) : null}
              </Popover.Popup>
            </Popover.Positioner>
          </Popover.Portal>
        </Popover.Root>
        <CardTitle className="col-start-2 row-start-1 min-w-0 break-words">
          {medal.name}
        </CardTitle>
        {displayOnly ? null : (
          <CardAction className="col-start-3 row-span-1">
            <Badge
              variant={
                medal.acquisition_method === "purchase"
                  ? "primary"
                  : "secondary"
              }
            >
              {acquisitionLabel(medal.acquisition_method)}
            </Badge>
          </CardAction>
        )}
        <CardDescription className="col-span-2 col-start-2 row-start-2 break-words whitespace-pre-line">
          {medal.description || (displayOnly ? null : "暂无勋章说明。")}
          {displayOnly ? (
            <span className={cn("block", medal.description && "mt-1")}>
              {showcaseDescription[medal.acquisition_method]}
            </span>
          ) : null}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <div className="flex min-h-5 flex-wrap gap-2">
          <BenefitBadges medal={medal} />
        </div>
        {medal.holding?.expires_at ? (
          <p className="text-xs text-muted-foreground">
            有效期至 {formatCompactDateTime(medal.holding.expires_at)}
          </p>
        ) : null}
        {shop && !displayOnly ? (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="font-medium tabular-nums">
              {formatInteger(medal.price)} 魔力值
              <span className="ml-2 text-xs font-normal text-muted-foreground">
                {medal.duration_days === 0
                  ? "永久"
                  : `${medal.duration_days} 天`}
              </span>
            </p>
            {medal.inventory ? (
              <span className="text-xs text-muted-foreground">
                库存 {medal.inventory}
              </span>
            ) : null}
          </div>
        ) : null}
      </CardContent>
      {displayOnly ? null : (
        <CardFooter className="gap-2">
          {shop ? (
            <Button
              className="flex-1"
              disabled={!medal.purchasable || busy}
              onClick={onPurchase}
            >
              {busy ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <ShoppingBagIcon data-icon="inline-start" />
              )}
              {medal.purchasable
                ? "购买"
                : medal.purchase_unavailable_reason || "暂不可购买"}
            </Button>
          ) : commemorative ? (
            <Button variant="outline" className="flex-1" disabled>
              已收回 · 仅作纪念
            </Button>
          ) : medal.is_workgroup ? (
            <Button variant="outline" className="flex-1" disabled>
              工作组权益自动生效
            </Button>
          ) : medal.holding?.sicbo_slot ? (
            <Button variant="outline" className="flex-1" disabled>
              骰宝{medal.holding.sicbo_slot === "daily" ? "日榜" : "月榜"} ·{" "}
              {!holdingActive
                ? "已过期"
                : medal.holding.state === "wearing"
                  ? "自动佩戴"
                  : "已替换"}
            </Button>
          ) : (
            <>
              <Button
                variant={
                  medal.holding?.state === "wearing" ? "outline" : "default"
                }
                className="flex-1"
                disabled={!holdingActive || busy}
                onClick={() => onWearing(medal.holding?.state !== "wearing")}
              >
                {busy ? <Spinner data-icon="inline-start" /> : null}
                {!holdingActive
                  ? "已过期"
                  : medal.holding?.state === "wearing"
                    ? "取下"
                    : "佩戴"}
              </Button>
              {medal.holding?.state === "wearing" ? (
                <>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label="上移勋章"
                    disabled={firstWearing || busy}
                    onClick={() => onPriority("up")}
                  >
                    <ChevronUpIcon />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label="下移勋章"
                    disabled={lastWearing || busy}
                    onClick={() => onPriority("down")}
                  >
                    <ChevronDownIcon />
                  </Button>
                </>
              ) : null}
            </>
          )}
        </CardFooter>
      )}
    </Card>
  )
}

function BenefitBadges({ medal }: { medal: MemberMedal }) {
  if (medal.holding?.state === "commemorative") {
    return <Badge variant="outline">纪念勋章 · 无加成</Badge>
  }
  const benefits = [
    medal.upload_bonus_bps > 0
      ? `上传 ${formatBPS(medal.upload_bonus_bps, "+")}`
      : null,
    medal.download_discount_bps > 0
      ? `下载 ${formatBPS(medal.download_discount_bps, "-")}`
      : null,
    medal.magic_bonus_bps > 0
      ? `魔力 ${formatBPS(medal.magic_bonus_bps, "+")}`
      : null,
    BigInt(medal.invite_bonus) > 0n ? `邀请 +${medal.invite_bonus}` : null,
  ].filter((value): value is string => Boolean(value))
  if (benefits.length === 0) return <Badge variant="outline">纪念勋章</Badge>
  return benefits.map((benefit) => (
    <Badge key={benefit} variant="secondary">
      {benefit}
    </Badge>
  ))
}

function Cap({ label, value }: { label: string; value: string }) {
  return (
    <dl className="flex items-center justify-between gap-3">
      <dt className="text-sm text-muted-foreground">{label}</dt>
      <dd className="font-semibold tabular-nums">{value}</dd>
    </dl>
  )
}

function filteredMedals(items: MemberMedal[], filter: MedalFilter) {
  if (filter === "shop") {
    return items.filter((item) => item.shop_visible)
  }
  if (filter === "wearing") {
    return items
      .filter(
        (item) =>
          isHoldingActive(item) &&
          item.holding?.state !== "commemorative" &&
          (item.is_workgroup || item.holding?.state === "wearing")
      )
      .sort(
        (left, right) =>
          (right.holding?.priority ?? 0) - (left.holding?.priority ?? 0)
      )
  }
  return items.filter((item) => item.holding)
}

const showcaseDescription: Partial<
  Record<MemberMedal["acquisition_method"], string>
> = {
  grant: "由管理员颁发",
  sponsor: "通过站点赞助获得",
  developer: "由站点授予开发贡献者",
  workgroup: "取得对应工作组成员资格后自动获得",
  scratch: "刮刮乐稀有奖品 · 永久收藏",
}

function isHoldingActive(medal: MemberMedal) {
  if (!medal.holding || medal.holding.state === "commemorative") return false
  return (
    !medal.holding.expires_at ||
    Date.parse(medal.holding.expires_at) > Date.now()
  )
}

function acquisitionLabel(method: MemberMedal["acquisition_method"]) {
  return {
    purchase: "购买",
    grant: "授予",
    sponsor: "赞助",
    workgroup: "工作组",
    developer: "开发者",
    scratch: "刮刮乐专属",
  }[method]
}

function formatBPS(value: number, prefix: "+" | "-") {
  const whole = Math.trunc(value / 100)
  const fraction = value % 100
  return `${prefix}${whole}${fraction ? `.${String(fraction).padStart(2, "0").replace(/0+$/, "")}` : ""}%`
}

function MedalsPageSkeleton() {
  return (
    <PageLayout aria-label="勋章加载中">
      <div className="flex items-start justify-between gap-4">
        <div className="flex flex-col gap-2">
          <Skeleton className="h-9 w-40" />
          <Skeleton className="h-4 w-56" />
        </div>
        <Skeleton className="h-12 w-44" />
      </div>
      <Skeleton className="h-36 w-full" />
      <Separator />
      <div className="grid gap-4 md:grid-cols-2">
        <Skeleton className="h-64 w-full" />
        <Skeleton className="h-64 w-full" />
      </div>
    </PageLayout>
  )
}
