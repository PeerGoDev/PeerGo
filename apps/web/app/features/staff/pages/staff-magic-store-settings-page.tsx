import * as React from "react"
import { useQuery } from "@tanstack/react-query"
import {
  CircleAlertIcon,
  CircleCheckIcon,
  FlameIcon,
  Gamepad2Icon,
  PlusIcon,
  RefreshCwIcon,
  SaveIcon,
  ShieldCheckIcon,
  StoreIcon,
  TicketIcon,
  Trash2Icon,
} from "lucide-react"

import { Alert, AlertDescription, AlertTitle } from "~/components/ui/alert"
import { Button } from "~/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "~/components/ui/card"
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "~/components/ui/field"
import { Input } from "~/components/ui/input"
import { Skeleton } from "~/components/ui/skeleton"
import { Spinner } from "~/components/ui/spinner"
import { Switch } from "~/components/ui/switch"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "~/components/ui/table"
import { Textarea } from "~/components/ui/textarea"
import {
  type MagicStoreAdminOverview,
  type MagicStoreSettings,
  useMagicStoreAdmin,
  useUpdateMagicStoreSettings,
} from "~/features/economy/api/magic-store.queries"
import { medalDefinitionOverviewQueryOptions } from "~/features/staff/api/medal-administration.queries"
import { StaffAccessGate } from "~/features/staff/components/staff-access-gate"
import { StaffPageFrame } from "~/features/staff/components/staff-page-frame"
import { hasCapability } from "~/features/staff/model/capability"
import { requestErrorDescription } from "~/shared/api/problem"
import { MetricCard } from "~/shared/components/metric-card"
import { formatDateTime } from "~/shared/formatters/date-time"
import { formatInteger } from "~/shared/formatters/integer"

type FieldSpec = {
  path: string[]
  label: string
  description?: string
}

type Section = {
  title: string
  description: string
  toggle: string[]
  fields: FieldSpec[]
}

const SHOP_SECTIONS: Section[] = [
  {
    title: "永久邀请名额",
    description: "购买后直接增加永久邀请名额，受成员邀请资格约束。",
    toggle: ["invite", "enabled"],
    fields: [
      { path: ["invite", "price"], label: "价格" },
      {
        path: ["invite", "monthly_limit"],
        label: "每月限购",
        description: "0 表示不限",
      },
    ],
  },
  {
    title: "临时邀请",
    description: "到期作废，生成邀请码时优先消耗。",
    toggle: ["temporary_invite", "enabled"],
    fields: [
      { path: ["temporary_invite", "price"], label: "价格" },
      { path: ["temporary_invite", "valid_days"], label: "有效天数" },
      {
        path: ["temporary_invite", "monthly_limit"],
        label: "每月限购",
        description: "0 表示不限",
      },
    ],
  },
  {
    title: "VIP",
    description: "在现有 VIP 到期时间上顺延，永久 VIP 不可购买。",
    toggle: ["vip", "enabled"],
    fields: [
      { path: ["vip", "price"], label: "价格" },
      { path: ["vip", "duration_days"], label: "天数" },
    ],
  },
  {
    title: "彩色 ID",
    description: "预设色板，纯色与渐变两档定价。",
    toggle: ["name_color", "enabled"],
    fields: [
      { path: ["name_color", "solid_price"], label: "纯色价格" },
      { path: ["name_color", "gradient_price"], label: "渐变价格" },
      { path: ["name_color", "duration_days"], label: "有效天数" },
    ],
  },
  {
    title: "补签卡",
    description: "补签窗口内最早漏签的一天。",
    toggle: ["makeup_card", "enabled"],
    fields: [
      { path: ["makeup_card", "price"], label: "价格" },
      { path: ["makeup_card", "window_days"], label: "可补签天数" },
      { path: ["makeup_card", "maximum_holding"], label: "持有上限" },
    ],
  },
  {
    title: "上传量兑换",
    description:
      "增加计入分享率的有效上传量，不改变实际上传流量。1 TB = 1,024 GB。",
    toggle: ["upload_credit", "enabled"],
    fields: [
      { path: ["upload_credit", "price"], label: "每份所需魔力" },
      {
        path: ["upload_credit", "monthly_limit"],
        label: "每月兑换上限（份）",
        description: "0 表示不限，每人最多可设 100 份",
      },
    ],
  },
]

const GAME_SECTIONS: Section[] = [
  {
    title: "刮刮乐",
    description: "按权重随机抽取奖项，奖金来自游戏庄家账户。",
    toggle: ["scratch", "enabled"],
    fields: [
      { path: ["scratch", "price"], label: "单张价格" },
      { path: ["scratch", "daily_limit"], label: "每人每日上限" },
    ],
  },
  {
    title: "每日彩票",
    description: "每天定时开奖，种子摘要提前公布；无人中奖的奖金滚存。",
    toggle: ["lottery", "enabled"],
    fields: [
      { path: ["lottery", "ticket_price"], label: "单注价格" },
      { path: ["lottery", "maximum_tickets_per_round"], label: "每人每期上限" },
      {
        path: ["lottery", "draw_hour"],
        label: "开奖整点",
        description: "0–23，按站点时区",
      },
      {
        path: ["lottery", "burn_bps"],
        label: "销毁比例（基点）",
        description: "10000 = 100%",
      },
    ],
  },
  {
    title: "擂台",
    description: "两名成员押注对决，平台从奖池抽取手续费。",
    toggle: ["pvp", "enabled"],
    fields: [
      { path: ["pvp", "minimum_stake"], label: "最低押注" },
      { path: ["pvp", "maximum_stake"], label: "最高押注" },
      {
        path: ["pvp", "fee_bps"],
        label: "手续费（基点）",
        description: "最高 5000",
      },
      { path: ["pvp", "maximum_open_per_member"], label: "每人同时开擂数" },
      { path: ["pvp", "expiry_hours"], label: "无人应战过期（小时）" },
    ],
  },
  {
    title: "骰宝",
    description: "每期每人限一注。当前期沿用开局时的时长、封盘时间和赔率。",
    toggle: ["sicbo", "enabled"],
    fields: [
      {
        path: ["sicbo", "round_seconds"],
        label: "每期时长（秒）",
        description: "20–300 秒",
      },
      {
        path: ["sicbo", "lock_seconds"],
        label: "提前封盘（秒）",
        description: "0 表示不提前封盘，至少留 5 秒下注",
      },
      {
        path: ["sicbo", "daily_bet_limit"],
        label: "每日下注次数上限",
        description: "1–1,000 次，按站点时区重置",
      },
      {
        path: ["sicbo", "minimum_bet"],
        label: "最低押注",
        description: "至少 1 魔力",
      },
      {
        path: ["sicbo", "maximum_bet"],
        label: "单注封顶",
        description: "最多 1,000,000 魔力",
      },
    ],
  },
]

export function StaffMagicStoreSettingsPage() {
  return (
    <StaffAccessGate
      requiredAction="economy.magicstore.manage.read"
      pageHeader={{
        title: "魔力商店与游戏",
        description: "设置商店价格、限购和游戏规则。",
      }}
    >
      {({ session, capabilities }) => (
        <MagicStoreSettingsContent
          csrfToken={session.csrf_token}
          canUpdate={hasCapability(capabilities, "economy.magicstore.update")}
          canReadMedals={hasCapability(
            capabilities,
            "economy.medal.manage.read"
          )}
          canGrantMedals={hasCapability(capabilities, "economy.medal.grant")}
        />
      )}
    </StaffAccessGate>
  )
}

function MagicStoreSettingsContent({
  csrfToken,
  canUpdate,
  canReadMedals,
  canGrantMedals,
}: {
  csrfToken: string
  canUpdate: boolean
  canReadMedals: boolean
  canGrantMedals: boolean
}) {
  const overview = useMagicStoreAdmin()
  if (overview.isPending) return <SettingsSkeleton />
  if (overview.isError || !overview.data) {
    return (
      <StaffPageFrame className="gap-4">
        <Alert variant="destructive">
          <CircleAlertIcon />
          <AlertTitle>魔力商店设置暂时无法读取</AlertTitle>
          <AlertDescription>
            {requestErrorDescription(
              overview.error,
              "请检查 Core 与后台会话后重试。"
            )}
          </AlertDescription>
        </Alert>
        <Button
          variant="outline"
          className="w-fit"
          onClick={() => void overview.refetch()}
        >
          <RefreshCwIcon data-icon="inline-start" />
          重试
        </Button>
      </StaffPageFrame>
    )
  }
  return (
    <SettingsEditor
      key={overview.data.version}
      overview={overview.data}
      csrfToken={csrfToken}
      canUpdate={canUpdate}
      canReadMedals={canReadMedals}
      canGrantMedals={canGrantMedals}
    />
  )
}

function SettingsEditor({
  overview,
  csrfToken,
  canUpdate,
  canReadMedals,
  canGrantMedals,
}: {
  overview: MagicStoreAdminOverview
  csrfToken: string
  canUpdate: boolean
  canReadMedals: boolean
  canGrantMedals: boolean
}) {
  const update = useUpdateMagicStoreSettings()
  const [draft, setDraft] = React.useState<MagicStoreSettings>(() =>
    structuredClone(overview.settings)
  )
  const [reason, setReason] = React.useState("")
  const [validationError, setValidationError] = React.useState("")
  const disabled = !canUpdate || update.isPending
  const expectedReturn = scratchReturnBPS(draft)

  const setPath = (path: string[], value: unknown) =>
    setDraft((current) => {
      const next = structuredClone(current) as unknown as Record<
        string,
        unknown
      >
      let cursor = next
      for (const key of path.slice(0, -1))
        cursor = cursor[key] as Record<string, unknown>
      cursor[path[path.length - 1]!] = value
      return next as unknown as MagicStoreSettings
    })

  const submit = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    update.reset()
    const error = validateSettings(draft, reason)
    setValidationError(error)
    if (error) return
    update.mutate({
      csrfToken,
      settings: draft,
      expectedVersion: overview.version,
      reason: reason.trim(),
    })
  }

  return (
    <StaffPageFrame className="gap-4">
      <header>
        <h1 className="font-heading text-lg font-semibold tracking-title">
          魔力商店与游戏
        </h1>
        <p className="mt-1 text-xs text-muted-foreground">
          当前版本 v{overview.version}，更新于{" "}
          {formatDateTime(overview.updated_at)}
          。所有改动立即生效并保留修订记录。
        </p>
      </header>

      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <MetricCard
          title="商店回收"
          value={formatInteger(overview.accounts.shop_sink)}
          description="商店消耗的魔力值总额"
          icon={<StoreIcon />}
          tone="primary"
        />
        <MetricCard
          title="游戏庄家"
          value={formatInteger(overview.accounts.game_house)}
          description="刮刮乐、擂台手续费与骰宝净额"
          icon={<FlameIcon />}
          tone="muted"
        />
        <MetricCard
          title="彩票奖池"
          value={formatInteger(overview.accounts.lottery_pool)}
          description="含本期销售与滚存"
          icon={<TicketIcon />}
          tone="positive"
        />
        <MetricCard
          title="擂台托管"
          value={formatInteger(overview.accounts.pvp_escrow)}
          description="进行中擂台冻结的押注"
          icon={<Gamepad2Icon />}
          tone="muted"
        />
      </div>

      <form
        id="magic-store-settings"
        onSubmit={submit}
        noValidate
        className="flex flex-col gap-4"
      >
        <Card>
          <CardHeader>
            <CardTitle>总开关</CardTitle>
            <CardDescription>
              关闭后成员仍可查看页面与历史记录，但不能购买或参与。
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-3 md:grid-cols-3">
            <ToggleField
              id="shop-enabled"
              label="开放魔力商店"
              checked={draft.shop_enabled}
              disabled={disabled}
              onChange={(value) => setPath(["shop_enabled"], value)}
            />
            <ToggleField
              id="games-enabled"
              label="开放游戏中心"
              checked={draft.games_enabled}
              disabled={disabled}
              onChange={(value) => setPath(["games_enabled"], value)}
            />
            <Field>
              <FieldLabel htmlFor="magic-timezone">站点时区</FieldLabel>
              <Input
                id="magic-timezone"
                value={draft.timezone}
                disabled={disabled}
                onChange={(event) =>
                  setPath(["timezone"], event.target.value.trim())
                }
              />
              <FieldDescription>
                用于限购月份、每日次数与开奖时间。
              </FieldDescription>
            </Field>
          </CardContent>
        </Card>

        <div className="grid gap-4 xl:grid-cols-2">
          {SHOP_SECTIONS.map((section) => (
            <SectionCard
              key={section.title}
              section={section}
              draft={draft}
              disabled={disabled}
              setPath={setPath}
            >
              {section.toggle[0] === "upload_credit" ? (
                <UploadAmountField
                  credit={draft.upload_credit}
                  disabled={disabled}
                  onChange={(value) => setPath(["upload_credit", "gib"], value)}
                />
              ) : null}
            </SectionCard>
          ))}
        </div>

        <div className="grid gap-4 xl:grid-cols-2">
          {GAME_SECTIONS.map((section) => (
            <SectionCard
              key={section.title}
              section={section}
              draft={draft}
              disabled={disabled}
              setPath={setPath}
            >
              {section.toggle[0] === "scratch" ? (
                <RowsEditor
                  title={`奖项（理论返还率 ${(expectedReturn / 100).toFixed(2)}%）`}
                  columns={[
                    { key: "label", label: "名称", text: true },
                    {
                      key: "payout",
                      label: draft.scratch.ticket_mode ? "奖金／折算" : "奖金",
                    },
                    { key: "weight", label: "权重" },
                    ...(draft.scratch.ticket_mode
                      ? [
                          {
                            key: "kind" as const,
                            label: "奖励类型",
                            options: scratchRewardOptions,
                          },
                          { key: "days" as const, label: "天数" },
                        ]
                      : []),
                  ]}
                  rows={draft.scratch.prizes}
                  disabled={disabled}
                  maxRows={12}
                  blank={
                    draft.scratch.ticket_mode
                      ? { label: "新奖项", payout: 0, weight: 0, kind: "none" }
                      : { label: "新奖项", payout: 0, weight: 1 }
                  }
                  onChange={(rows) => setPath(["scratch", "prizes"], rows)}
                />
              ) : section.toggle[0] === "lottery" ? (
                <RowsEditor
                  title="奖级（占比合计不得超过 100%）"
                  columns={[
                    { key: "label", label: "名称", text: true },
                    { key: "winners", label: "名额" },
                    { key: "share_bps", label: "占比（基点）" },
                  ]}
                  rows={draft.lottery.tiers}
                  disabled={disabled}
                  maxRows={10}
                  blank={{ label: "新奖级", winners: 1, share_bps: 100 }}
                  onChange={(rows) => setPath(["lottery", "tiers"], rows)}
                />
              ) : null}
            </SectionCard>
          ))}
        </div>

        <SicboRewards
          sicbo={draft.sicbo}
          disabled={disabled}
          canReadMedals={canReadMedals}
          canGrantMedals={canGrantMedals}
          setPath={setPath}
        />
        <Card>
          <CardHeader>
            <CardTitle>骰宝成长任务</CardTitle>
            <CardDescription>
              所有成员均可接取，接取后开始统计。连胜遇到未中奖即归零。每月任务在每月
              1 日重置，一次性任务只能领取一次。保留任务标识以延续进度。最多 20
              个，清空后隐藏成长任务。
            </CardDescription>
          </CardHeader>
          <CardContent>
            <RowsEditor
              title={`任务列表（当前 ${(draft.tasks ?? []).length} 个）`}
              columns={[
                {
                  key: "icon",
                  label: "图标",
                  text: true,
                  maxLength: 4,
                  className: "min-w-14",
                },
                {
                  key: "code",
                  label: "标识（a-z0-9-）",
                  text: true,
                  maxLength: 32,
                  className: "min-w-32",
                },
                {
                  key: "title",
                  label: "名称",
                  text: true,
                  maxLength: 20,
                  className: "min-w-32",
                },
                {
                  key: "description",
                  label: "描述",
                  text: true,
                  maxLength: 60,
                  className: "min-w-56",
                },
                {
                  key: "metric",
                  label: "统计口径",
                  options: taskMetricOptions,
                },
                { key: "target", label: "目标值", className: "min-w-24" },
                { key: "reward", label: "奖励魔力", className: "min-w-24" },
                {
                  key: "cycle",
                  label: "周期",
                  options: taskCycleOptions,
                },
              ]}
              rows={draft.tasks ?? []}
              disabled={disabled}
              maxRows={20}
              minRows={0}
              blank={{
                code: nextTaskCode(draft.tasks ?? []),
                icon: "任",
                title: "新任务",
                description: "完成任务说明",
                metric: "sicbo_bets",
                target: 1,
                reward: 100,
                cycle: "monthly",
              }}
              onChange={(rows) => setPath(["tasks"], rows)}
            />
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>保存</CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            {canUpdate ? (
              <Field data-invalid={Boolean(validationError)}>
                <FieldLabel htmlFor="magic-store-reason">变更原因</FieldLabel>
                <Textarea
                  id="magic-store-reason"
                  value={reason}
                  rows={3}
                  maxLength={500}
                  disabled={disabled}
                  onChange={(event) => setReason(event.target.value)}
                  placeholder="10–500 字，会记录在修订历史中"
                />
                <FieldError>{validationError}</FieldError>
              </Field>
            ) : (
              <Alert>
                <ShieldCheckIcon />
                <AlertTitle>当前权限为只读</AlertTitle>
                <AlertDescription>
                  只有拥有魔力商店更新权限的管理员可以保存。
                </AlertDescription>
              </Alert>
            )}
            {update.isSuccess ? (
              <Alert>
                <CircleCheckIcon />
                <AlertTitle>设置已生效</AlertTitle>
                <AlertDescription>
                  新的价格与规则已立即对成员生效。
                </AlertDescription>
              </Alert>
            ) : null}
            {update.isError ? (
              <Alert variant="destructive">
                <CircleAlertIcon />
                <AlertTitle>设置未保存</AlertTitle>
                <AlertDescription>
                  {requestErrorDescription(update.error, "请刷新页面后重试。")}
                </AlertDescription>
              </Alert>
            ) : null}
          </CardContent>
          {canUpdate ? (
            <CardFooter className="justify-end">
              <Button
                type="submit"
                form="magic-store-settings"
                disabled={update.isPending}
              >
                {update.isPending ? (
                  <Spinner data-icon="inline-start" />
                ) : (
                  <SaveIcon data-icon="inline-start" />
                )}
                {update.isPending ? "保存中…" : "保存并立即生效"}
              </Button>
            </CardFooter>
          ) : null}
        </Card>
      </form>

      <Card>
        <CardHeader>
          <CardTitle>修订记录</CardTitle>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>版本</TableHead>
                <TableHead>操作人</TableHead>
                <TableHead>原因</TableHead>
                <TableHead className="text-right">时间</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {overview.revisions.map((revision) => (
                <TableRow key={revision.version}>
                  <TableCell className="tabular-nums">
                    v{revision.version}
                  </TableCell>
                  <TableCell>{revision.actor_username ?? "系统"}</TableCell>
                  <TableCell className="max-w-96 truncate text-muted-foreground">
                    {revision.reason}
                  </TableCell>
                  <TableCell className="text-right text-xs whitespace-nowrap text-muted-foreground">
                    {formatDateTime(revision.occurred_at)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
    </StaffPageFrame>
  )
}

const sicboOdds = [
  ["big_small_bps", "押大或押小"],
  ["triple_any_bps", "押豹子"],
  ["straight_any_bps", "押顺子"],
  ["number_triple_bps", "押数字 · 豹子"],
  ["number_straight_bps", "押数字 · 顺子"],
  ["number_other_bps", "押数字 · 其他"],
] as const

const sicboTitles = [
  ["daily_god", "每日财神"],
  ["daily_charity", "每日散财童子"],
  ["monthly_god", "每月财神爷"],
  ["monthly_charity", "每月散财星君"],
] as const

function SicboRateInput({
  id,
  bps,
  percent = false,
  disabled,
  onChange,
}: {
  id: string
  bps: number
  percent?: boolean
  disabled: boolean
  onChange: (bps: number) => void
}) {
  const scale = percent ? 100 : 10_000
  const [text, setText] = React.useState(() => String(bps / scale))
  return (
    <Input
      id={id}
      type="number"
      inputMode="decimal"
      min={percent ? 0 : 1}
      max={percent ? 100 : 10}
      step={1 / scale}
      required
      value={text}
      disabled={disabled}
      onChange={({ currentTarget }) => {
        setText(currentTarget.value)
        onChange(
          currentTarget.validity.valid
            ? Math.round(currentTarget.valueAsNumber * scale)
            : NaN
        )
      }}
    />
  )
}

function SicboRewards({
  sicbo,
  disabled,
  canReadMedals,
  canGrantMedals,
  setPath,
}: {
  sicbo: MagicStoreSettings["sicbo"]
  disabled: boolean
  canReadMedals: boolean
  canGrantMedals: boolean
  setPath: (path: string[], value: unknown) => void
}) {
  const definitions = useQuery({
    ...medalDefinitionOverviewQueryOptions(),
    enabled: canReadMedals,
  })
  const available =
    definitions.data?.items.filter(
      (medal) =>
        !medal.is_workgroup &&
        medal.acquisition_method === "grant" &&
        Number.isSafeInteger(Number(medal.id))
    ) ?? []

  return (
    <Card>
      <CardHeader>
        <CardTitle>骰宝赔率与奖励</CardTitle>
        <CardDescription>
          中奖返还含本金。每项可设为 1–10 倍，最多 4 位小数。例如 1.95
          倍时，押中 100 魔力可得 195 魔力。
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {sicboOdds.map(([key, label]) => (
            <Field key={key}>
              <FieldLabel htmlFor={key}>{label}（倍）</FieldLabel>
              <SicboRateInput
                id={key}
                bps={sicbo.odds[key]}
                disabled={disabled}
                onChange={(value) => setPath(["sicbo", "odds", key], value)}
              />
            </Field>
          ))}
        </div>
        <div className="grid items-start gap-3 border-t pt-4 sm:grid-cols-2">
          <Field>
            <FieldLabel htmlFor="sicbo-rebate">昨日净亏损返还（%）</FieldLabel>
            <SicboRateInput
              id="sicbo-rebate"
              bps={sicbo.rebate_bps}
              percent
              disabled={disabled}
              onChange={(value) => setPath(["sicbo", "rebate_bps"], value)}
            />
            <FieldDescription>
              0–100%，保留两位小数。设为 0 即关闭每日返还。
            </FieldDescription>
          </Field>
          <ToggleField
            id="sicbo-workgroup"
            label="仅工作组成员可领取返还"
            checked={sicbo.rebate_workgroup_only}
            disabled={disabled || !sicbo.rebate_bps}
            onChange={(value) =>
              setPath(["sicbo", "rebate_workgroup_only"], value)
            }
          />
        </div>
        <div className="space-y-1 border-t pt-4">
          <h3 className="text-sm font-medium">称号勋章</h3>
          <p className="text-xs text-muted-foreground">
            每个称号可绑定一枚独立的授予类勋章。选择「不发放」可单独关闭该奖励。
            {!canReadMedals || !canGrantMedals
              ? " 修改绑定需要勋章查看和授予权限。"
              : null}
            {definitions.isError ? " 勋章列表加载失败，保留现有绑定。" : null}
          </p>
        </div>
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
          {sicboTitles.map(([key, label]) => {
            const id = String(sicbo.title_medals[key])
            return (
              <Field key={key}>
                <FieldLabel htmlFor={key}>{label}</FieldLabel>
                <select
                  id={key}
                  className="h-9 w-full min-w-0 rounded-md border bg-background px-2 text-sm disabled:opacity-60"
                  value={id}
                  disabled={
                    disabled ||
                    !canReadMedals ||
                    !canGrantMedals ||
                    !definitions.data
                  }
                  onChange={(event) =>
                    setPath(
                      ["sicbo", "title_medals", key],
                      Number(event.target.value)
                    )
                  }
                >
                  <option value="0">不发放</option>
                  {id !== "0" && !available.some((medal) => medal.id === id) ? (
                    <option value={id}>勋章 #{id}</option>
                  ) : null}
                  {available.map((medal) => (
                    <option key={medal.id} value={medal.id}>
                      {medal.name} · #{medal.id}
                    </option>
                  ))}
                </select>
              </Field>
            )
          })}
        </div>
      </CardContent>
    </Card>
  )
}

function nextTaskCode(tasks: { code: string }[]) {
  let index = 1
  while (tasks.some((task) => task.code === `task-${index}`)) index++
  return `task-${index}`
}

function UploadAmountField({
  credit,
  disabled,
  onChange,
}: {
  credit: MagicStoreSettings["upload_credit"]
  disabled: boolean
  onChange: (gib: number) => void
}) {
  const [unit, setUnit] = React.useState(credit.gib % 1024 === 0 ? "TB" : "GB")
  const [amount, setAmount] = React.useState(
    String(credit.gib / (unit === "TB" ? 1024 : 1))
  )
  function change(value: string, nextUnit: string) {
    if (!/^\d{0,7}(?:\.\d{0,10})?$/.test(value)) return
    setAmount(value)
    setUnit(nextUnit)
    onChange(Number(value) * (nextUnit === "TB" ? 1024 : 1))
  }
  return (
    <Field>
      <FieldLabel htmlFor="upload-credit-amount">每份上传量</FieldLabel>
      <div className="flex gap-2">
        <Input
          id="upload-credit-amount"
          value={amount}
          inputMode="decimal"
          disabled={disabled}
          onChange={(event) => change(event.target.value, unit)}
        />
        <select
          className="h-9 rounded-md border bg-background px-3 text-sm"
          aria-label="上传量单位"
          disabled={disabled}
          value={unit}
          onChange={(event) => change(amount, event.target.value)}
        >
          <option value="GB">GB</option>
          <option value="TB">TB</option>
        </select>
      </div>
      <FieldDescription>
        {Number.isInteger(credit.gib) && credit.gib > 0 && credit.gib <= 1048576
          ? `${formatInteger(credit.price)} 魔力可换 ${formatInteger(credit.gib)} GB 有效上传量。`
          : "每份须折合为整数 GB，范围 1 GB 至 1,024 TB。"}
      </FieldDescription>
    </Field>
  )
}

function SectionCard({
  section,
  draft,
  disabled,
  setPath,
  children,
}: {
  section: Section
  draft: MagicStoreSettings
  disabled: boolean
  setPath: (path: string[], value: unknown) => void
  children?: React.ReactNode
}) {
  const id = section.toggle.join("-")
  return (
    <Card>
      <CardHeader>
        <CardTitle>{section.title}</CardTitle>
        <CardDescription>{section.description}</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <ToggleField
          id={id}
          label={`开放${section.title}`}
          checked={Boolean(readPath(draft, section.toggle))}
          disabled={disabled}
          onChange={(value) => setPath(section.toggle, value)}
        />
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {section.fields.map((field) => {
            const fieldId = field.path.join("-")
            return (
              <Field key={fieldId}>
                <FieldLabel htmlFor={fieldId}>{field.label}</FieldLabel>
                <Input
                  id={fieldId}
                  inputMode="numeric"
                  value={String(readPath(draft, field.path) ?? "")}
                  disabled={disabled}
                  onChange={(event) => {
                    const value = event.target.value.trim()
                    if (/^\d{0,12}$/.test(value))
                      setPath(field.path, Number(value || 0))
                  }}
                />
                {field.description ? (
                  <FieldDescription>{field.description}</FieldDescription>
                ) : null}
              </Field>
            )
          })}
        </div>
        {children}
      </CardContent>
    </Card>
  )
}

function ToggleField({
  id,
  label,
  checked,
  disabled,
  onChange,
}: {
  id: string
  label: string
  checked: boolean
  disabled: boolean
  onChange: (value: boolean) => void
}) {
  return (
    <Field
      orientation="horizontal"
      className="rounded-lg border bg-muted/15 p-3"
      data-disabled={disabled}
    >
      <FieldContent>
        <FieldLabel htmlFor={id}>{label}</FieldLabel>
      </FieldContent>
      <Switch
        id={id}
        checked={checked}
        onCheckedChange={onChange}
        disabled={disabled}
      />
    </Field>
  )
}

const taskMetricOptions = [
  { value: "sicbo_bets", label: "累计下注次数" },
  { value: "sicbo_stake", label: "累计下注魔力" },
  { value: "sicbo_wins", label: "连续中奖次数" },
]

const taskCycleOptions = [
  { value: "monthly", label: "每月一次" },
  { value: "once", label: "一次性" },
]

const scratchRewardOptions = [
  { value: "none", label: "未中奖" },
  { value: "magic", label: "魔力" },
  { value: "makeup", label: "补签卡" },
  { value: "id", label: "纯色 ID" },
  { value: "vip", label: "VIP" },
  { value: "medal", label: "万里挑一勋章" },
]

type Row = Record<string, string | number | undefined>

function RowsEditor<T extends Row>({
  title,
  columns,
  rows,
  disabled,
  maxRows,
  minRows = 1,
  blank,
  onChange,
}: {
  title: string
  columns: {
    key: keyof T & string
    label: string
    text?: boolean
    maxLength?: number
    className?: string
    options?: { value: string; label: string }[]
  }[]
  rows: T[]
  disabled: boolean
  maxRows: number
  minRows?: number
  blank: T
  onChange: (rows: T[]) => void
}) {
  const patch = (index: number, key: string, value: string | number) =>
    onChange(
      rows.map((row, current) =>
        current === index ? { ...row, [key]: value } : row
      )
    )
  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-sm font-medium">{title}</h3>
        <Button
          type="button"
          variant="outline"
          size="xs"
          disabled={disabled || rows.length >= maxRows}
          onClick={() => onChange([...rows, { ...blank }])}
        >
          <PlusIcon data-icon="inline-start" />
          添加
        </Button>
      </div>
      <Table>
        <TableHeader>
          <TableRow>
            {columns.map((column) => (
              <TableHead key={column.key}>{column.label}</TableHead>
            ))}
            <TableHead className="w-10" />
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((row, index) => (
            <TableRow key={index}>
              {columns.map((column) => (
                <TableCell key={column.key} className="py-1">
                  {column.options ? (
                    <select
                      aria-label={`${column.label} ${index + 1}`}
                      className="h-9 rounded-md border bg-background px-2 text-sm"
                      value={row[column.key] ?? ""}
                      disabled={disabled}
                      onChange={(event) =>
                        patch(index, column.key, event.target.value)
                      }
                    >
                      {column.options.map((item) => (
                        <option key={item.value} value={item.value}>
                          {item.label}
                        </option>
                      ))}
                    </select>
                  ) : (
                    <Input
                      aria-label={`${column.label} ${index + 1}`}
                      className={column.className}
                      value={String(row[column.key] ?? "")}
                      disabled={disabled}
                      inputMode={column.text ? undefined : "numeric"}
                      maxLength={column.maxLength ?? (column.text ? 20 : 12)}
                      onChange={(event) => {
                        const value = event.target.value
                        if (column.text) patch(index, column.key, value)
                        else if (/^\d{0,12}$/.test(value.trim()))
                          patch(index, column.key, Number(value.trim() || 0))
                      }}
                    />
                  )}
                </TableCell>
              ))}
              <TableCell className="py-1">
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={`删除第 ${index + 1} 行`}
                  disabled={disabled || rows.length <= minRows}
                  onClick={() =>
                    onChange(rows.filter((_, current) => current !== index))
                  }
                >
                  <Trash2Icon />
                </Button>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}

function readPath(settings: MagicStoreSettings, path: string[]) {
  let cursor: unknown = settings
  for (const key of path) cursor = (cursor as Record<string, unknown>)[key]
  return cursor as number | boolean | string | undefined
}

function scratchReturnBPS(settings: MagicStoreSettings) {
  const total = settings.scratch.prizes.reduce(
    (sum, prize) => sum + prize.weight,
    0
  )
  if (total <= 0 || settings.scratch.price <= 0) return 0
  const expected = settings.scratch.prizes.reduce(
    (sum, prize) => sum + prize.payout * prize.weight,
    0
  )
  return Math.floor((expected * 10000) / total / settings.scratch.price)
}

function validateSettings(settings: MagicStoreSettings, reason: string) {
  const length = [...reason.trim()].length
  if (length < 10 || length > 500) return "变更原因需要 10–500 个字符。"
  const credit = settings.upload_credit
  if (
    !Number.isInteger(credit.price) ||
    credit.price < 1 ||
    credit.price > 100_000_000
  )
    return "每份上传量所需魔力须为 1–100,000,000 的整数。"
  if (!Number.isInteger(credit.gib) || credit.gib < 1 || credit.gib > 1_048_576)
    return "每份上传量须折合为整数 GB，范围 1 GB 至 1,024 TB。"
  if (
    !Number.isInteger(credit.monthly_limit) ||
    credit.monthly_limit < 0 ||
    credit.monthly_limit > 100
  )
    return "每月兑换上限须为 0–100 的整数。"
  if (settings.pvp.minimum_stake > settings.pvp.maximum_stake)
    return "擂台最低押注不能大于最高押注。"
  const { sicbo } = settings
  if (sicbo.round_seconds < 20 || sicbo.round_seconds > 300)
    return "骰宝每期时长须为 20–300 秒。"
  if (sicbo.lock_seconds < 0 || sicbo.lock_seconds > sicbo.round_seconds - 5)
    return "骰宝至少需要留出 5 秒下注时间。"
  if (
    sicbo.minimum_bet < 1 ||
    sicbo.minimum_bet > sicbo.maximum_bet ||
    sicbo.maximum_bet > 1_000_000
  )
    return "骰宝押注范围须在 1–1,000,000 魔力内，最低押注不能大于单注封顶。"
  if (sicbo.daily_bet_limit < 1 || sicbo.daily_bet_limit > 1_000)
    return "骰宝每人每日上限须为 1–1,000 次。"
  for (const [key, label] of sicboOdds) {
    const value = sicbo.odds[key]
    if (!Number.isInteger(value) || value < 10_000 || value > 100_000)
      return `骰宝「${label}」赔率须为 1–10 倍，最多 4 位小数。`
  }
  if (
    !Number.isInteger(sicbo.rebate_bps) ||
    sicbo.rebate_bps < 0 ||
    sicbo.rebate_bps > 10_000
  )
    return "骰宝昨日净亏损返还须为 0–100%，最多两位小数。"
  const medalIds = Object.values(sicbo.title_medals).filter(Boolean)
  if (medalIds.length !== new Set(medalIds).size)
    return "同一枚勋章不能绑定多个骰宝称号。"
  if (
    settings.lottery.tiers.reduce((sum, tier) => sum + tier.share_bps, 0) >
    10000
  )
    return "彩票奖级占比合计不能超过 10000 基点。"
  if (settings.scratch.prizes.length < 2) return "刮刮乐至少需要两个奖项。"
  if (settings.scratch.prizes.some((prize) => !prize.label.trim()))
    return "刮刮乐奖项名称不能为空。"
  if (settings.scratch.ticket_mode) {
    const prizes = settings.scratch.prizes
    if (
      settings.makeup_card.window_days !== 7 ||
      settings.makeup_card.maximum_holding !== 7
    )
      return "刮刮乐产出的补签卡最多持有 7 张，可补签最近 7 天。"
    if (prizes.reduce((sum, prize) => sum + prize.weight, 0) !== 10_000)
      return "刮刮乐奖项权重合计必须等于 10,000。"
    if (settings.scratch.daily_limit > 20) return "每日刮卡上限不能超过 20 张。"
    if (prizes.filter((prize) => prize.kind === "medal").length > 1)
      return "奖池最多配置一个永久勋章档。"
    if (
      prizes.some(
        (prize) =>
          !prize.kind ||
          (prize.kind === "none" ? prize.payout !== 0 : prize.payout <= 0) ||
          (prize.kind === "id"
            ? prize.days !== 1 && prize.days !== 7
            : prize.kind === "vip"
              ? prize.days !== 1
              : Boolean(prize.days))
      )
    )
      return "请核对奖励类型、折算金额和天数。纯色 ID 仅支持 1 或 7 天，VIP 为 1 天。"
    const affordablePool = (pool: typeof prizes) =>
      pool.some((prize) => prize.weight > 0) &&
      pool.reduce((sum, prize) => sum + prize.weight * prize.payout, 0) * 53 <=
        settings.scratch.price *
          50 *
          pool.reduce((sum, prize) => sum + prize.weight, 0)
    if (
      !affordablePool(prizes) ||
      !affordablePool(prizes.filter((prize) => prize.kind !== "medal"))
    )
      return "含赠卡时的折算返率不能超过实付金额，勋章重抽后也适用。"
  }
  if (settings.lottery.tiers.some((tier) => !tier.label.trim()))
    return "彩票奖级名称不能为空。"
  if (scratchReturnBPS(settings) > 10000)
    return "刮刮乐理论返还率不能超过 100%。"
  const tasks = settings.tasks ?? []
  if (tasks.length > 20) return "成长任务最多配置 20 个。"
  const taskCodes = new Set<string>()
  for (const task of tasks) {
    const code = task.code.trim().toLowerCase()
    if (!/^[a-z0-9-]{2,32}$/.test(code))
      return "任务标识只能用小写字母、数字和连字符，长度 2–32。"
    if (taskCodes.has(code)) return `任务标识重复：${code}`
    taskCodes.add(code)
    if (!task.icon.trim() || !task.title.trim() || !task.description.trim())
      return "任务的图标、名称和描述都不能为空。"
    if (
      !Number.isInteger(task.target) ||
      task.target < 1 ||
      task.target > 100_000_000
    )
      return "任务目标值必须是 1–100,000,000 的整数。"
    if (
      !Number.isInteger(task.reward) ||
      task.reward < 1 ||
      task.reward > 100_000_000
    )
      return "任务奖励必须是 1–100,000,000 的整数魔力。"
  }
  return ""
}

function SettingsSkeleton() {
  return (
    <StaffPageFrame aria-label="正在加载魔力商店设置">
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        {Array.from({ length: 4 }, (_, index) => (
          <Skeleton key={index} className="h-32 rounded-lg" />
        ))}
      </div>
      <Skeleton className="h-[32rem] rounded-lg" />
    </StaffPageFrame>
  )
}
