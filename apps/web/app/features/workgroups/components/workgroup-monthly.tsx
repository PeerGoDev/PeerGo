import { useState } from "react"
import {
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query"
import { Link } from "react-router"

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "~/components/ui/alert-dialog"
import { Button } from "~/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "~/components/ui/card"
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "~/components/ui/dialog"
import { Input } from "~/components/ui/input"
import { Textarea } from "~/components/ui/textarea"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "~/components/ui/table"
import type { components } from "~/generated/api"
import { apiClient } from "~/shared/api/client"
import { ApiProblemError, requestErrorDescription } from "~/shared/api/problem"
import { formatBytes } from "~/shared/formatters/bytes"
import { formatDateTime } from "~/shared/formatters/date-time"
import { formatInteger } from "~/shared/formatters/integer"

type RetentionProgress = components["schemas"]["RetentionProgress"]
type Membership = components["schemas"]["WorkgroupMembership"]
type PayrollRequest = components["schemas"]["WorkgroupPayrollRequest"]
type PayrollPolicyInput =
  components["schemas"]["SaveWorkgroupPayrollPolicyRequest"]
type WorkgroupKind = Membership["group_kind"]

const pageSize = 25
const bytesPerGiB = 1_073_741_824n
const retentionVolume = (value: string) => {
  const bytes = BigInt(value)
  return bytes % bytesPerGiB === 0n
    ? `${formatInteger(bytes / bytesPerGiB)} GiB`
    : formatBytes(value)
}
const currentMonth = () => new Date().toISOString().slice(0, 7)
const nextMonth = () => {
  const now = new Date()
  return new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 1))
    .toISOString()
    .slice(0, 7)
}
const previousMonth = () => {
  const now = new Date()
  return new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, 1))
    .toISOString()
    .slice(0, 7)
}

function read<T>(result: { data?: T; error?: unknown; response: Response }): T {
  if (result.data === undefined || !result.response.ok) {
    throw new ApiProblemError(result.response.status, result.error)
  }
  return result.data
}

function completed(result: { error?: unknown; response: Response }) {
  if (!result.response.ok)
    throw new ApiProblemError(result.response.status, result.error)
}

function ErrorMessage({ error }: { error: unknown }) {
  return error ? (
    <p role="alert" className="text-sm text-destructive">
      {requestErrorDescription(error)}
    </p>
  ) : null
}

function MonthField({
  month,
  onChange,
  disabled,
}: {
  month: string
  onChange: (value: string) => void
  disabled?: boolean
}) {
  return (
    <label className="flex items-center gap-2 text-sm">
      月份（UTC）
      <Input
        type="month"
        className="w-auto"
        value={month}
        max={currentMonth()}
        disabled={disabled}
        onChange={(event) => {
          if (event.target.value) onChange(event.target.value)
        }}
      />
    </label>
  )
}

function PageButtons({
  offset,
  next,
  setOffset,
}: {
  offset: number
  next: boolean
  setOffset: (value: number) => void
}) {
  if (offset === 0 && !next) return null
  return (
    <div className="flex items-center justify-end gap-2">
      <Button
        variant="outline"
        size="sm"
        disabled={offset === 0}
        onClick={() => setOffset(offset - pageSize)}
      >
        上一页
      </Button>
      <span className="text-sm tabular-nums">{offset / pageSize + 1}</span>
      <Button
        variant="outline"
        size="sm"
        disabled={!next}
        onClick={() => setOffset(offset + pageSize)}
      >
        下一页
      </Button>
    </div>
  )
}

export function RetentionChoiceList({
  csrfToken,
  userKey,
}: {
  csrfToken: string
  userKey: string
}) {
  const client = useQueryClient()
  const [offset, setOffset] = useState(0)
  const [search, setSearch] = useState("")
  const [filter, setFilter] = useState("")
  const [release, setRelease] =
    useState<components["schemas"]["RetentionChoice"]>()
  const torrentId = /^[1-9]\d*$/.test(filter) ? Number(filter) : undefined
  const exactId = Number.isSafeInteger(torrentId) ? torrentId : undefined
  const list = useQuery({
    queryKey: [
      "workgroup-monthly",
      "retention",
      userKey,
      "choices",
      filter,
      offset,
    ],
    queryFn: async () =>
      read(
        await apiClient.GET("/api/v1/me/workgroups/retention/choices", {
          params: {
            query: {
              limit: pageSize,
              offset,
              torrent_id: exactId,
              title: exactId === undefined ? filter || undefined : undefined,
            },
          },
        })
      ),
    retry: false,
  })
  const mutation = useMutation({
    mutationFn: async (
      body: components["schemas"]["ChangeRetentionChoiceRequest"]
    ) =>
      completed(
        await apiClient.POST("/api/v1/me/workgroups/retention/choices", {
          params: { header: { "X-CSRF-Token": csrfToken } },
          body,
        })
      ),
    onSettled: async () => {
      await client.invalidateQueries({
        queryKey: ["workgroup-monthly", "retention"],
      })
    },
  })
  const importChoices = useMutation({
    mutationFn: async () =>
      read(
        await apiClient.POST("/api/v1/me/workgroups/retention/choices/import", {
          params: { header: { "X-CSRF-Token": csrfToken } },
        })
      ),
    onSuccess: async () => {
      setSearch("")
      setFilter("")
      setOffset(0)
      await client.invalidateQueries({
        queryKey: ["workgroup-monthly", "retention"],
      })
    },
  })
  const choices = list.data
  const choicesBusy = mutation.isPending || importChoices.isPending
  const imported = importChoices.data
  return (
    <Card>
      <CardHeader>
        <CardTitle>自选保种</CardTitle>
        {choices ? (
          <CardDescription>
            按 UTC 自然月计，每种有效做种满 {choices.required_hours} 小时， 至少{" "}
            {formatInteger(choices.minimum_count)} 个达标种子， 合计{" "}
            {retentionVolume(choices.minimum_bytes)}。 每种 {choices.slot_limit}{" "}
            个计薪名额，优先推荐做种人数少的种子。
            选种跨月保留，有效时长每月重新累计。
          </CardDescription>
        ) : null}
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            disabled={!choices || choicesBusy}
            onClick={() => importChoices.mutate()}
          >
            {importChoices.isPending
              ? "正在读取 Tracker 并认领…"
              : "一键认领正在做种的种子"}
          </Button>
          <span className="text-sm text-muted-foreground">
            按 Tracker 在线状态认领，名额已满的种子会跳过。
          </span>
          <Link to="/torrents/reseed" className="text-sm text-link">
            0 种救援与补种悬赏
          </Link>
        </div>
        {imported ? (
          <div className="space-y-2 rounded-md border p-3 text-sm">
            {imported.seeding_count !== undefined &&
            imported.seeding_bytes !== undefined ? (
              <p className="flex flex-wrap gap-x-4 tabular-nums">
                <span>总做种数 {formatInteger(imported.seeding_count)} 个</span>
                <span>总做种体积 {formatBytes(imported.seeding_bytes)}</span>
              </p>
            ) : (
              <p className="text-muted-foreground">
                暂时无法读取 Tracker 做种总量。
              </p>
            )}
            <p role="status">
              新认领 {formatInteger(imported.claimed)} 个，已认领{" "}
              {formatInteger(imported.already_claimed)} 个， 名额已满{" "}
              {formatInteger(imported.at_capacity.length)} 个，超出范围或已下架{" "}
              {formatInteger(imported.outside_policy)} 个。
            </p>
            {imported.tracker_truncated ? (
              <p className="text-muted-foreground">
                Tracker 这次只返回了部分在线任务。其余种子仍可手动搜索认领。
              </p>
            ) : null}
            {imported.at_capacity.length ? (
              <details>
                <summary className="cursor-pointer">
                  查看名额已满的种子，请另选种子
                </summary>
                <ul className="mt-2 space-y-1">
                  {imported.at_capacity.map((seed) => (
                    <li key={seed.torrent_id}>
                      <Link
                        className="text-link"
                        to={`/torrents/${seed.torrent_id}`}
                      >
                        #{seed.torrent_id} {seed.title}
                      </Link>
                    </li>
                  ))}
                </ul>
              </details>
            ) : null}
          </div>
        ) : null}
        <form
          className="flex items-end gap-2"
          onSubmit={(event) => {
            event.preventDefault()
            setFilter(search.trim())
            setOffset(0)
          }}
        >
          <label className="grid gap-1 text-sm">
            搜索种子标题或 ID
            <Input
              value={search}
              maxLength={80}
              type="search"
              onChange={(event) => setSearch(event.target.value)}
            />
          </label>
          <Button type="submit" variant="outline">
            搜索
          </Button>
        </form>
        <ErrorMessage
          error={list.error ?? importChoices.error ?? mutation.error}
        />
        {list.isPending ? <p role="status">正在读取种子…</p> : null}
        {list.isError ? (
          <Button
            type="button"
            variant="outline"
            onClick={() => void list.refetch()}
          >
            重试
          </Button>
        ) : null}
        {choices?.items.length ? (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>种子</TableHead>
                <TableHead>体积</TableHead>
                <TableHead>当前做种数</TableHead>
                <TableHead>剩余名额</TableHead>
                <TableHead>操作</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {choices.items.map((item) => (
                <TableRow key={item.torrent_id}>
                  <TableCell className="max-w-96 whitespace-normal">
                    <Link
                      className="text-link"
                      to={`/torrents/${item.torrent_id}`}
                    >
                      {item.title}
                    </Link>
                  </TableCell>
                  <TableCell>{formatBytes(item.size_bytes)}</TableCell>
                  <TableCell>{item.seeders ?? "暂无数据"}</TableCell>
                  <TableCell>
                    {item.remaining} / {choices.slot_limit}
                  </TableCell>
                  <TableCell>
                    {item.selection_id ? (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={choicesBusy}
                        onClick={() => setRelease(item)}
                      >
                        释放
                      </Button>
                    ) : (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={!item.available || choicesBusy}
                        onClick={() =>
                          mutation.mutate({ torrent_id: item.torrent_id })
                        }
                      >
                        {item.available ? "选择保种" : "计薪名额已满"}
                      </Button>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        ) : choices ? (
          <p className="text-sm text-muted-foreground">
            没有找到符合条件的种子。
          </p>
        ) : null}
        <PageButtons
          offset={offset}
          next={choices?.items.length === pageSize}
          setOffset={setOffset}
        />
        <AlertDialog
          open={release !== undefined}
          onOpenChange={(open) => {
            if (!open) setRelease(undefined)
          }}
        >
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>释放这个种子？</AlertDialogTitle>
              <AlertDialogDescription>
                未达标时释放会清除该种本月累计时长，并立即腾出名额。
                已达标的贡献和名额会保留至本月结束。
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>取消</AlertDialogCancel>
              <AlertDialogAction
                disabled={!release?.selection_id || mutation.isPending}
                onClick={() => {
                  if (!release?.selection_id) return
                  mutation.mutate({
                    torrent_id: release.torrent_id,
                    selection_id: release.selection_id,
                  })
                  setRelease(undefined)
                }}
              >
                确认释放
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </CardContent>
    </Card>
  )
}

function RetentionProgressTable({ value }: { value: RetentionProgress }) {
  return (
    <>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
        <span>达标种数 {formatInteger(value.qualified_count)}</span>
        <span>达标体积 {formatBytes(value.qualified_bytes)}</span>
        <span>
          完整证据 {value.complete_hours} / {value.expected_hours} 小时
        </span>
      </div>
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>种子</TableHead>
            <TableHead>体积</TableHead>
            <TableHead>有效时长</TableHead>
            <TableHead>状态</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {value.items.map((item) => (
            <TableRow key={item.torrent_id}>
              <TableCell className="max-w-96 whitespace-normal">
                <Link className="text-link" to={`/torrents/${item.torrent_id}`}>
                  {item.title}
                </Link>
              </TableCell>
              <TableCell>{formatBytes(item.size_bytes)}</TableCell>
              <TableCell>
                {Math.floor(item.active_seconds / 3600)} 小时{" "}
                {Math.floor((item.active_seconds % 3600) / 60)} 分 /{" "}
                {item.required_hours} 小时
              </TableCell>
              <TableCell>
                {item.qualified
                  ? "达标"
                  : value.complete_hours < value.expected_hours
                    ? "证据待补齐"
                    : "低于门槛"}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {!value.items.length ? (
        <p className="text-sm text-muted-foreground">
          该月还没有计薪保种记录。
        </p>
      ) : null}
    </>
  )
}

export function RetentionProgressPanel({
  userKey,
  membershipId,
}: {
  userKey: string
  membershipId?: string
}) {
  const [month, setMonth] = useState(currentMonth)
  const progress = useQuery({
    queryKey: [
      "workgroup-monthly",
      "retention",
      userKey,
      "progress",
      membershipId,
      month,
    ],
    queryFn: async () =>
      membershipId
        ? read(
            await apiClient.GET(
              "/api/v1/admin/workgroups/retention/memberships/{membership_id}/claims",
              {
                params: {
                  path: { membership_id: membershipId },
                  query: { month },
                },
              }
            )
          )
        : read(
            await apiClient.GET("/api/v1/me/workgroups/retention/progress", {
              params: { query: { month } },
            })
          ),
    retry: false,
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>逐种保种进度</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <MonthField month={month} onChange={setMonth} />
        <ErrorMessage error={progress.error} />
        {progress.data ? (
          <RetentionProgressTable value={progress.data} />
        ) : progress.isPending ? (
          <p role="status">正在读取进度…</p>
        ) : null}
      </CardContent>
    </Card>
  )
}

const resolutionLabels: Record<string, string> = {
  trusted_workgroup: "可信直发",
  staff: "管理员审核",
  review_round: "种审组审核",
}
const reasonLabels: Record<string, string> = {
  duplicate_or_superseded: "重复或已有更合适的版本",
  content_policy_violation: "违反内容规则",
  metadata_incomplete: "种子资料不完整",
  quality_requirements_not_met: "未达到质量要求",
  uploader_action_required: "待发布者整改",
  meets_requirements: "通过后已下架或撤回",
  other: "其他审核原因",
}

export function ReseedPublicationPanel({
  membershipId,
}: {
  membershipId: string
}) {
  const [month, setMonth] = useState(currentMonth)
  const [offset, setOffset] = useState(0)
  const detail = useQuery({
    queryKey: ["workgroup-monthly", "reseed", membershipId, month, offset],
    queryFn: async () =>
      read(
        await apiClient.GET(
          "/api/v1/admin/workgroups/reseed/memberships/{membership_id}/publications",
          {
            params: {
              path: { membership_id: membershipId },
              query: { month, limit: pageSize, offset },
            },
          }
        )
      ),
    retry: false,
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>转种贡献明细</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <MonthField
          month={month}
          onChange={(value) => {
            setMonth(value)
            setOffset(0)
          }}
        />
        <ErrorMessage error={detail.error} />
        {detail.data ? (
          <>
            <p className="text-sm">
              已计入 {detail.data.counted} · 待审核 {detail.data.pending} ·
              未计入{" "}
              {detail.data.total - detail.data.pending - detail.data.counted}
            </p>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>种子</TableHead>
                  <TableHead>提交时间</TableHead>
                  <TableHead>审核来源</TableHead>
                  <TableHead>结果</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {detail.data.items.map((item) => (
                  <TableRow key={item.torrent_id}>
                    <TableCell className="max-w-72 whitespace-normal">
                      {item.status === "counted" ? (
                        <Link
                          className="text-link"
                          to={`/torrents/${item.torrent_id}`}
                        >
                          {item.title}
                        </Link>
                      ) : (
                        item.title
                      )}
                      <p className="text-xs text-muted-foreground">
                        #{item.torrent_id} · {item.category}
                      </p>
                    </TableCell>
                    <TableCell>{formatDateTime(item.submitted_at)}</TableCell>
                    <TableCell>
                      {resolutionLabels[item.resolution_source] ?? "—"}
                    </TableCell>
                    <TableCell>
                      {item.status === "counted"
                        ? "已计入"
                        : item.status === "pending"
                          ? "待审核"
                          : (reasonLabels[item.reason] ??
                            "当前没有合规发布记录")}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
            {!detail.data.total ? (
              <p className="text-sm text-muted-foreground">
                这个月没有在组期间提交的种子。
              </p>
            ) : null}
            <PageButtons
              offset={offset}
              next={offset + pageSize < detail.data.total}
              setOffset={setOffset}
            />
          </>
        ) : detail.isPending ? (
          <p role="status">正在读取贡献…</p>
        ) : null}
      </CardContent>
    </Card>
  )
}

const payrollPolicyKey = (userKey: string, group: WorkgroupKind) =>
  ["workgroup-payroll-policy", userKey, group] as const

function payrollPolicyQueryOptions(
  userKey: string,
  group: WorkgroupKind,
  month: string
) {
  return queryOptions({
    queryKey: [...payrollPolicyKey(userKey, group), month],
    queryFn: async () =>
      read(
        await apiClient.GET(
          "/api/v1/admin/workgroups/{group_kind}/payroll/policy",
          {
            params: { path: { group_kind: group }, query: { month } },
          }
        )
      ),
    retry: false,
  })
}

export function WorkgroupPayrollSettings({
  group,
  userKey,
  csrfToken,
  canPay,
}: {
  group: WorkgroupKind
  userKey: string
  csrfToken: string
  canPay: boolean
}) {
  const client = useQueryClient()
  const [month, setMonth] = useState(currentMonth)
  const current = currentMonth()
  const next = nextMonth()
  const options = payrollPolicyQueryOptions(userKey, group, month)
  const policy = useQuery(options)
  const mutation = useMutation({
    mutationFn: async (body: PayrollPolicyInput) =>
      read(
        await apiClient.PUT(
          "/api/v1/admin/workgroups/{group_kind}/payroll/policy",
          {
            params: {
              header: { "X-CSRF-Token": csrfToken },
              path: { group_kind: group },
            },
            body,
          }
        )
      ),
    onSuccess: async (saved, submitted) => {
      client.setQueryData(
        payrollPolicyQueryOptions(userKey, group, submitted.month ?? month)
          .queryKey,
        saved
      )
      await client.invalidateQueries({
        queryKey: payrollPolicyKey(userKey, group),
      })
    },
  })
  const terms = policy.data

  return (
    <Card>
      <CardHeader>
        <CardTitle>自动结算工资</CardTitle>
        <CardDescription>
          按 UTC 自然月结算。本月与下月可以分别配置，待审核或缺证时自动重查。
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <label className="flex flex-wrap items-center gap-2 text-sm">
          工资生效月份（UTC）
          <select
            className="h-(--control-h) rounded-lg border border-input bg-card px-3 text-sm"
            value={month}
            disabled={mutation.isPending}
            onChange={(event) => {
              setMonth(event.target.value)
              mutation.reset()
            }}
          >
            {month < current ? <option value={month}>{month}</option> : null}
            <option value={current}>本月 · {current}</option>
            <option value={next}>下月 · {next}</option>
          </select>
        </label>
        <ErrorMessage error={policy.error ?? mutation.error} />
        {policy.isPending ? (
          <p role="status" className="text-sm">
            正在读取工资规则…
          </p>
        ) : null}
        {policy.isError ? (
          <Button
            type="button"
            variant="outline"
            onClick={() => void policy.refetch()}
          >
            重试
          </Button>
        ) : null}
        {terms ? (
          <>
            <p className="text-sm">
              {terms.amount > 0
                ? `${month} 每人月薪 ${formatInteger(terms.amount)} 魔力`
                : terms.effective_month
                  ? `${month} 自动发放已暂停`
                  : `${month} 尚未设置统一月薪`}
              {group === "retention" &&
              (terms.amount > 0 || terms.self_selected)
                ? ` · 至少 ${formatInteger(terms.minimum_count)} 个达标种子，合计 ${retentionVolume(terms.minimum_bytes)}`
                : null}
              {terms.self_selected
                ? ` · 每种 ${terms.retention_hours} 小时，${terms.retention_slots} 个名额`
                : null}
            </p>
            {terms.effective_month && terms.effective_month !== month ? (
              <p className="text-sm text-muted-foreground">
                当前沿用 {terms.effective_month} 的设置。
              </p>
            ) : null}
            {canPay && month >= current ? (
              <form
                key={`${month}:${JSON.stringify(terms)}`}
                className="flex flex-wrap items-end gap-3"
                onSubmit={(event) => {
                  event.preventDefault()
                  const form = new FormData(event.currentTarget)
                  const minimumGiB = Number(form.get("minimum_gib"))
                  const lowerGiB = BigInt(terms.minimum_bytes) / bytesPerGiB
                  mutation.mutate({
                    month,
                    amount: Number(form.get("amount")),
                    minimum_count: Number(form.get("minimum_count")),
                    minimum_bytes:
                      group === "retention" && BigInt(minimumGiB) === lowerGiB
                        ? terms.minimum_bytes
                        : (BigInt(minimumGiB) * bytesPerGiB).toString(),
                    ...(terms.self_selected
                      ? {
                          retention_hours: Number(form.get("retention_hours")),
                          retention_slots: Number(form.get("retention_slots")),
                          retention_first_id: Number(
                            form.get("retention_first_id")
                          ),
                          retention_last_id: Number(
                            form.get("retention_last_id")
                          ),
                        }
                      : {}),
                  })
                }}
              >
                <label className="grid gap-1 text-sm">
                  统一月薪（魔力，0 为暂停）
                  <Input
                    name="amount"
                    type="number"
                    required
                    min={0}
                    max={1000000}
                    defaultValue={terms.amount}
                    disabled={mutation.isPending}
                  />
                </label>
                {group === "retention" ? (
                  <>
                    <label className="grid gap-1 text-sm">
                      最低达标种数
                      <Input
                        name="minimum_count"
                        type="number"
                        required
                        min={1}
                        max={100000}
                        defaultValue={terms.minimum_count || 1}
                        disabled={mutation.isPending}
                      />
                    </label>
                    <label className="grid gap-1 text-sm">
                      最低达标体积（GiB）
                      <Input
                        name="minimum_gib"
                        type="number"
                        required
                        min={0}
                        max={8589934591}
                        defaultValue={(
                          BigInt(terms.minimum_bytes) / bytesPerGiB
                        ).toString()}
                        disabled={mutation.isPending}
                      />
                    </label>
                  </>
                ) : null}
                {terms.self_selected ? (
                  <>
                    <label className="grid gap-1 text-sm">
                      单种月有效时长（小时）
                      <Input
                        name="retention_hours"
                        type="number"
                        required
                        min={1}
                        max={744}
                        defaultValue={terms.retention_hours}
                        disabled={mutation.isPending}
                      />
                    </label>
                    <label className="grid gap-1 text-sm">
                      每种计薪名额
                      <Input
                        name="retention_slots"
                        type="number"
                        required
                        min={1}
                        max={20}
                        defaultValue={terms.retention_slots}
                        disabled={mutation.isPending}
                      />
                    </label>
                    <label className="grid gap-1 text-sm">
                      自选起始种子 ID（选填）
                      <Input
                        name="retention_first_id"
                        type="number"
                        min={1}
                        max={Number.MAX_SAFE_INTEGER}
                        defaultValue={terms.retention_first_id || ""}
                        disabled={mutation.isPending}
                      />
                    </label>
                    <label className="grid gap-1 text-sm">
                      自选截止种子 ID（选填）
                      <Input
                        name="retention_last_id"
                        type="number"
                        min={1}
                        max={Number.MAX_SAFE_INTEGER}
                        defaultValue={terms.retention_last_id || ""}
                        disabled={mutation.isPending}
                      />
                    </label>
                  </>
                ) : null}
                <Button type="submit" disabled={mutation.isPending}>
                  保存工资规则
                </Button>
              </form>
            ) : null}
            {mutation.isSuccess ? (
              <p role="status" className="text-sm">
                {month} 工资规则已保存。
              </p>
            ) : null}
          </>
        ) : null}
      </CardContent>
    </Card>
  )
}

export function WorkgroupPayrollPanel({
  membership,
  userKey,
  csrfToken,
  canPay,
  canAuditReview = false,
}: {
  membership: Membership
  userKey: string
  csrfToken: string
  canPay: boolean
  canAuditReview?: boolean
}) {
  const retention = membership.group_kind === "retention"
  const review = membership.group_kind === "review"
  const [month, setMonth] = useState(retention ? currentMonth : previousMonth)
  const [amount, setAmount] = useState("")
  const [minimumCount, setMinimumCount] = useState("1")
  const [minimumGiB, setMinimumGiB] = useState("0")
  const [preview, setPreview] =
    useState<components["schemas"]["WorkgroupPayrollPreview"]>()
  const policy = useQuery(
    payrollPolicyQueryOptions(userKey, membership.group_kind, month)
  )
  const automatic =
    policy.data && policy.data.amount > 0 ? policy.data : undefined
  const selfSelected = policy.data?.self_selected ? policy.data : undefined
  const terms =
    automatic ??
    selfSelected ??
    (review && policy.data?.effective_month ? policy.data : undefined)
  const paused = Boolean(
    !automatic && (policy.data?.effective_month || selfSelected)
  )
  const manual = policy.isSuccess && !terms && !paused
  const showPreview = !paused || Boolean(selfSelected) || review
  const canPreview = policy.isSuccess && showPreview
  const params = {
    header: { "X-CSRF-Token": csrfToken },
    path: { group_kind: membership.group_kind, membership_id: membership.id },
  }
  const input: PayrollRequest = {
    month,
    amount: terms?.amount ?? Number(amount),
    minimum_count:
      terms?.minimum_count ?? (retention ? Number(minimumCount) : 0),
    minimum_bytes:
      terms?.minimum_bytes ??
      (retention && /^\d+$/.test(minimumGiB)
        ? (BigInt(minimumGiB) * bytesPerGiB).toString()
        : "0"),
  }
  const mutation = useMutation({
    mutationFn: async ({
      body,
      digest,
    }: {
      body: PayrollRequest
      digest?: string
    }) =>
      digest
        ? read(
            await apiClient.POST(
              "/api/v1/admin/workgroups/{group_kind}/memberships/{membership_id}/payroll/issue",
              { params, body: { ...body, preview_digest: digest } }
            )
          )
        : read(
            await apiClient.POST(
              "/api/v1/admin/workgroups/{group_kind}/memberships/{membership_id}/payroll/preview",
              { params, body }
            )
          ),
    onSuccess: setPreview,
  })
  const update = (setter: (value: string) => void) => (value: string) => {
    setPreview(undefined)
    mutation.reset()
    setter(value)
  }
  const state = {
    paid: "已发放",
    eligible: automatic
      ? "达标，待自动发放"
      : paused
        ? "达标，发放已暂停"
        : "达标，待确认发放",
    pending_evidence: "待审核或补证",
    below_target: "低于目标",
    in_progress: "月份进行中",
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle>工作组月结工资</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <form
          className="grid gap-3"
          onSubmit={(event) => {
            event.preventDefault()
            if (!canPreview) return
            setPreview(undefined)
            mutation.mutate({ body: input })
          }}
        >
          <div className="flex flex-wrap items-end gap-3">
            <MonthField
              month={month}
              onChange={update(setMonth)}
              disabled={mutation.isPending}
            />
            {automatic ? (
              <p className="text-sm">
                统一月薪 {formatInteger(automatic.amount)} 魔力
              </p>
            ) : null}
            {paused ? <p className="text-sm">该月工资已暂停</p> : null}
            {manual ? (
              <label className="grid gap-1 text-sm">
                应发魔力
                <Input
                  className="w-32"
                  required
                  type="number"
                  min={1}
                  max={1000000}
                  value={amount}
                  onChange={(event) => update(setAmount)(event.target.value)}
                  disabled={mutation.isPending}
                />
              </label>
            ) : null}
            {manual && retention ? (
              <>
                <label className="grid gap-1 text-sm">
                  最低达标种数
                  <Input
                    className="w-28"
                    required
                    type="number"
                    min={1}
                    max={100000}
                    value={minimumCount}
                    onChange={(event) =>
                      update(setMinimumCount)(event.target.value)
                    }
                    disabled={mutation.isPending}
                  />
                </label>
                <label className="grid gap-1 text-sm">
                  最低达标体积（GiB）
                  <Input
                    className="w-28"
                    required
                    type="number"
                    min={0}
                    max={10000000}
                    value={minimumGiB}
                    onChange={(event) =>
                      update(setMinimumGiB)(event.target.value)
                    }
                    disabled={mutation.isPending}
                  />
                </label>
              </>
            ) : null}
            {showPreview ? (
              <Button
                type="submit"
                variant="outline"
                disabled={mutation.isPending || !canPreview}
              >
                预览工资
              </Button>
            ) : null}
          </div>
        </form>
        <ErrorMessage error={policy.error ?? mutation.error} />
        {policy.isError ? (
          <Button
            type="button"
            variant="outline"
            onClick={() => void policy.refetch()}
          >
            重试
          </Button>
        ) : null}
        {preview ? (
          <div className="grid gap-2 rounded-md border p-3 text-sm">
            <p className="font-medium">
              {preview.month} · {preview.username} · {state[preview.state]}
            </p>
            <p>
              贡献 {preview.contribution} / {preview.target}
              {retention
                ? ` · 达标体积 ${formatBytes(preview.qualified_bytes)}`
                : ""}
            </p>
            {preview.review_quality ? (
              <ReviewPayrollQualitySummary quality={preview.review_quality} />
            ) : preview.pending_count || preview.missing_hours ? (
              <p>
                待审核 {preview.pending_count} 个 · 缺证 {preview.missing_hours}{" "}
                小时
              </p>
            ) : null}
            <p>
              {formatInteger(preview.amount)} 魔力
              {preview.paid_at ? ` · ${formatDateTime(preview.paid_at)}` : ""}
            </p>
            {canPay && manual && preview.state === "eligible" ? (
              <Button
                className="justify-self-start"
                disabled={mutation.isPending}
                onClick={() =>
                  mutation.mutate({
                    body: input,
                    digest: preview.preview_digest,
                  })
                }
              >
                确认发放 {formatInteger(preview.amount)} 魔力
              </Button>
            ) : null}
          </div>
        ) : null}
        {review ? (
          <ReviewPayrollAuditPanel
            key={month}
            membershipId={membership.id}
            month={month}
            csrfToken={csrfToken}
            canAudit={canAuditReview}
            onSaved={() => setPreview(undefined)}
          />
        ) : null}
      </CardContent>
    </Card>
  )
}

function ReviewPayrollQualitySummary({
  quality,
}: {
  quality: components["schemas"]["WorkgroupReviewPayrollQuality"]
}) {
  const percent = quality.evaluated
    ? ((100 * quality.correct) / quality.evaluated).toLocaleString("zh-CN", {
        maximumFractionDigits: 2,
      })
    : undefined
  return (
    <div className="grid gap-1">
      <p>
        准确率{" "}
        {percent === undefined
          ? "暂无可判定票"
          : `${percent}%（${quality.correct}/${quality.evaluated} 票）`}
        {" · "}门槛 {quality.required_percent}%
      </p>
      <p>
        待复核 {quality.pending} 票 · 无法核实 {quality.unverifiable} 票
      </p>
      <p>
        超额奖励 {quality.bonus_votes} / 50 票 ·{" "}
        {formatInteger(quality.bonus_amount)} 魔力
      </p>
    </div>
  )
}

const reviewVerdictLabels: Record<string, string> = {
  approve: "应通过",
  reject: "应拒绝",
  unverifiable: "无法核实",
}

function ReviewPayrollAuditPanel({
  membershipId,
  month,
  csrfToken,
  canAudit,
  onSaved,
}: {
  membershipId: string
  month: string
  csrfToken: string
  canAudit: boolean
  onSaved: () => void
}) {
  type Audit = components["schemas"]["WorkgroupReviewPayrollAudit"]
  type Verdict =
    components["schemas"]["SaveWorkgroupReviewPayrollAuditRequest"]["verdict"]
  const client = useQueryClient()
  const [open, setOpen] = useState(false)
  const [offset, setOffset] = useState(0)
  const [target, setTarget] = useState<Audit>()
  const [verdict, setVerdict] = useState<Verdict | "">("")
  const [reason, setReason] = useState("")
  const route =
    "/api/v1/admin/workgroups/review-payroll/memberships/{membership_id}/audits"
  const key = ["workgroup-monthly", "review-audits", membershipId, month]
  const path = { membership_id: membershipId }
  const audits = useQuery({
    queryKey: [...key, offset],
    queryFn: async () =>
      read(
        await apiClient.GET(route, {
          params: { path, query: { month, limit: pageSize, offset } },
        })
      ),
    enabled: open,
    retry: false,
  })
  const mutation = useMutation({
    mutationFn: async (
      body: components["schemas"]["SaveWorkgroupReviewPayrollAuditRequest"]
    ) =>
      completed(
        await apiClient.POST(route, {
          params: {
            path,
            query: { month },
            header: { "X-CSRF-Token": csrfToken },
          },
          body,
        })
      ),
    onSuccess: async () => {
      setTarget(undefined)
      setOffset(0)
      onSaved()
      await client.invalidateQueries({ queryKey: key })
    },
  })
  const begin = (item: Audit) => {
    setTarget(item)
    setReason("")
    setVerdict("")
    mutation.reset()
  }
  return (
    <section aria-label="种审计薪复核" className="grid gap-2">
      <Button
        className="justify-self-start"
        type="button"
        variant="outline"
        size="sm"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        {open ? "收起种审计薪复核" : "查看种审计薪复核"}
      </Button>
      {open ? (
        <>
          <p className="text-sm text-muted-foreground">
            独立终审可直接作为复核结论。其余已结束的轮次可补录，同一轮的复核会用于该轮全部投票。
          </p>
          <ErrorMessage error={audits.error} />
          {audits.isPending ? (
            <p role="status" className="text-sm">
              正在读取复核记录…
            </p>
          ) : null}
          {audits.data?.items.map((item) => (
            <div
              className="grid gap-1 rounded-md border p-3 text-sm"
              key={item.round_id}
            >
              <Link
                className="break-all text-link"
                target="_blank"
                rel="noopener"
                to={
                  item.state === "published"
                    ? `/torrents/${item.torrent_id}`
                    : `/staff/content/torrents?query=${item.torrent_id}`
                }
              >
                {item.title}
              </Link>
              <p className="text-muted-foreground">
                {formatDateTime(item.voted_at)}
              </p>
              {item.verdict ? (
                <p>
                  投票{item.vote === "approve" ? "通过" : "拒绝"} · 复核
                  {reviewVerdictLabels[item.verdict]}
                  {item.reason ? `（${item.reason}）` : ""}
                </p>
              ) : item.can_record && canAudit ? (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="justify-self-start"
                  onClick={() => begin(item)}
                >
                  录入独立复核
                </Button>
              ) : (
                <p>{item.can_record ? "待独立复核" : "等待审核结束"}</p>
              )}
            </div>
          ))}
          {audits.data?.items.length === 0 ? (
            <p className="text-sm">该月没有种审票。</p>
          ) : null}
          <PageButtons
            offset={offset}
            next={audits.data?.items.length === pageSize}
            setOffset={setOffset}
          />
        </>
      ) : null}
      <Dialog
        open={Boolean(target)}
        onOpenChange={(value) => {
          if (!value) setTarget(undefined)
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>录入种审独立复核</DialogTitle>
            <DialogDescription>
              {target?.title}
              {target?.has_original
                ? null
                : " · 送审版本已变化。缺少原资料时请选择无法核实。"}
            </DialogDescription>
          </DialogHeader>
          <form
            className="grid gap-3"
            onSubmit={(event) => {
              event.preventDefault()
              if (target && verdict && [...reason.trim()].length >= 10) {
                mutation.mutate({
                  round_id: target.round_id,
                  verdict,
                  reason: reason.trim(),
                })
              }
            }}
          >
            <label className="grid gap-1 text-sm">
              复核结论
              <select
                className="rounded-md border bg-background p-2"
                required
                value={verdict}
                onChange={(event) =>
                  setVerdict(event.target.value as Verdict | "")
                }
              >
                <option value="" disabled>
                  请选择结论
                </option>
                <option value="approve">应通过</option>
                <option value="reject">应拒绝</option>
                <option value="unverifiable">无法核实</option>
              </select>
            </label>
            <label className="grid gap-1 text-sm">
              理由（至少 10 个字符）
              <Textarea
                required
                minLength={10}
                maxLength={1000}
                value={reason}
                onChange={(event) => setReason(event.target.value)}
              />
            </label>
            <ErrorMessage error={mutation.error} />
            <DialogFooter>
              <DialogClose render={<Button type="button" variant="outline" />}>
                取消
              </DialogClose>
              <Button
                type="submit"
                disabled={
                  mutation.isPending ||
                  !verdict ||
                  [...reason.trim()].length < 10
                }
              >
                保存复核
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </section>
  )
}
