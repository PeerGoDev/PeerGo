import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "react-router"

import { Button } from "~/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "~/components/ui/card"
import { Input } from "~/components/ui/input"
import type { components } from "~/generated/api"
import { apiClient } from "~/shared/api/client"
import { ApiProblemError, requestErrorDescription } from "~/shared/api/problem"
import { formatCompactDateTime } from "~/shared/formatters/date-time"
import { formatInteger } from "~/shared/formatters/integer"

function percent(value: number, total: number): string {
  if (total <= 0) return "—"
  return `${Math.round((value / total) * 100)}%`
}

type Policy = components["schemas"]["ReseedBountyPolicy"]
type Overview = components["schemas"]["ReseedBountyAdministration"]
type NumberKey = Exclude<
  keyof Policy,
  "enabled" | "official_bounty_enabled" | "rescue_enabled" | "suggested_amounts"
>
const settingsPath = "/api/v1/admin/settings/reseed-bounties"
const settingsKey = ["staff", "reseed-bounty-settings"]

const fields: Array<[NumberKey, string]> = [
  ["seeding_hours", "个人悬赏：连续做种小时"],
  ["continuation_days", "个人悬赏：续保天数"],
  ["official_seeding_hours", "官方悬赏：连续做种小时"],
  ["official_continuation_days", "官方悬赏：续保天数"],
  ["acceptance_days", "开放接单和接单后开始做种期限（天）"],
  ["fee_percent", "从悬赏额内扣的手续费（%）"],
  ["maximum_magic", "单笔悬赏上限（魔力）"],
  ["publish_per_week", "每人每周发布上限"],
  ["accept_per_month", "每人每月接单上限"],
  ["pool_initial_magic", "一次性启动金（魔力）"],
  ["pool_maximum_magic", "奖金池上限（魔力）"],
  ["trial_months", "试运行月数"],
  ["survival_days", "复活后存活观测天数"],
  ["target_pool_magic", "自动化评估的最低池余额（魔力）"],
  ["target_completion_percent", "自动化评估的最低完成率（%）"],
  ["target_survival_percent", "自动化评估的最低存活率（%）"],
]

const rescueFields: Array<[NumberKey, string]> = [
  ["rescue_monthly_limit", "每人 30 天内认领上限"],
  ["rescue_window_days", "认领窗口天数"],
  ["rescue_idle_grace_hours", "未开始做种作废时限（小时）"],
  ["rescue_first_hours", "第一档累计做种小时"],
  ["rescue_first_magic", "第一档奖励（魔力）"],
  ["rescue_top_hours", "最高档累计做种小时"],
  ["rescue_top_magic", "最高档奖励（魔力）"],
  ["rescue_ban_after_cancels", "作废达几次后暂停认领"],
]

export function ReseedBountySettingsCard({
  csrfToken,
  canIssue,
}: {
  csrfToken: string
  canIssue: boolean
}) {
  const client = useQueryClient()
  const settings = useQuery({
    queryKey: settingsKey,
    queryFn: async () => {
      const { data, response, error } = await apiClient.GET(settingsPath)
      if (!response.ok || !data)
        throw new ApiProblemError(response.status, error)
      return data
    },
    retry: false,
  })
  const update = useMutation({
    mutationFn: async (body: Policy) => {
      const { response, error } = await apiClient.PUT(settingsPath, {
        params: { header: { "X-CSRF-Token": csrfToken } },
        body,
      })
      if (!response.ok) throw new ApiProblemError(response.status, error)
    },
    onSuccess: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: settingsKey }),
        client.invalidateQueries({ queryKey: ["reseed-bounties"] }),
      ])
    },
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>补种悬赏</CardTitle>
        <CardDescription>
          手续费从悬赏额内扣，接单人完成做种和续保后领取扣除手续费后的金额。
        </CardDescription>
      </CardHeader>
      <CardContent className="grid gap-4">
        {settings.isPending ? <p role="status">正在读取悬赏设置…</p> : null}
        {settings.error ? (
          <p role="alert" className="text-destructive">
            {requestErrorDescription(settings.error)}
          </p>
        ) : null}
        {settings.data ? (
          <BountyPolicyForm
            key={settings.dataUpdatedAt}
            data={settings.data}
            disabled={!canIssue || update.isPending}
            save={(policy) => update.mutate(policy)}
          />
        ) : null}
        {update.error ? (
          <p role="alert" className="text-destructive">
            {requestErrorDescription(update.error)}
          </p>
        ) : null}
        {update.isSuccess ? <p role="status">设置已保存。</p> : null}
      </CardContent>
    </Card>
  )
}

function BountyPolicyForm({
  data,
  disabled,
  save,
}: {
  data: Overview
  disabled: boolean
  save: (policy: Policy) => void
}) {
  const [policy, setPolicy] = useState(data.policy)
  return (
    <form
      className="grid gap-4"
      onSubmit={(event) => {
        event.preventDefault()
        save(policy)
      }}
    >
      <div className="grid gap-1 text-sm">
        <p>
          官方奖金池可用 {formatInteger(data.pool_balance)} 魔力，已冻结{" "}
          {formatInteger(data.pool_reserved)} 魔力。
        </p>
        {data.trial_ends_at ? (
          <p>试运行截至 {formatCompactDateTime(data.trial_ends_at)}。</p>
        ) : null}
        <p>
          已有 {data.accepted} 单被领取，已完成 {data.completed} /{" "}
          {data.evaluated} 单（完成率 {percent(data.completed, data.evaluated)}
          ），存活 {data.surviving} / {data.survival_evaluated} 单（存活率{" "}
          {percent(data.surviving, data.survival_evaluated)}）。
        </p>
        <Link className="w-fit text-link" to="/torrents/reseed">
          前往补种中心挑选官方悬赏
        </Link>
      </div>
      <fieldset className="grid gap-4" disabled={disabled}>
        <label className="flex items-center gap-2">
          <input
            type="checkbox"
            checked={policy.enabled}
            onChange={(event) =>
              setPolicy({ ...policy, enabled: event.target.checked })
            }
          />
          开放发布和接单
        </label>
        <p className="text-sm text-muted-foreground">
          首次开启时注入一次性启动金。已发布悬赏按发布时的金额、费率和期限结算。
        </p>
        <label className="flex items-center gap-2">
          <input
            type="checkbox"
            checked={policy.official_bounty_enabled}
            onChange={(event) =>
              setPolicy({
                ...policy,
                official_bounty_enabled: event.target.checked,
              })
            }
          />
          开放官方悬赏（由官方奖金池出资）
        </label>
        <p className="text-sm text-muted-foreground">
          默认关闭。开启后管理员才可在发布弹窗选择由奖金池出资；关闭时所有悬赏均为个人悬赏，8%
          手续费仍注入奖金池。
        </p>
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {fields.map(([key, title]) => (
            <label key={key} className="grid gap-1 text-sm">
              {title}
              <Input
                type="number"
                step={1}
                min={0}
                value={policy[key]}
                required
                disabled={key === "pool_initial_magic" && data.pool_initialized}
                onChange={(event) =>
                  setPolicy({ ...policy, [key]: Number(event.target.value) })
                }
              />
            </label>
          ))}
        </div>
        <fieldset className="grid gap-2 rounded-md border p-3">
          <legend className="px-1 text-sm font-medium">悬赏金额参考档位</legend>
          {policy.suggested_amounts.map((band, index) => (
            <div key={index} className="grid gap-2 sm:grid-cols-3">
              {(["upper_gib", "minimum", "maximum"] as const).map((key) => (
                <label key={key} className="grid gap-1 text-sm">
                  {key === "upper_gib"
                    ? index === 3
                      ? "剩余更大体积"
                      : "档位体积上界（GiB）"
                    : key === "minimum"
                      ? "参考最低魔力"
                      : "参考最高魔力"}
                  {index === 3 && key === "upper_gib" ? null : (
                    <Input
                      type="number"
                      min={1}
                      required
                      value={band[key]}
                      onChange={(event) => {
                        const value = Number(event.target.value)
                        setPolicy({
                          ...policy,
                          suggested_amounts: policy.suggested_amounts.map(
                            (old, bandIndex) =>
                              bandIndex === index
                                ? { ...old, [key]: value }
                                : old
                          ),
                        })
                      }}
                    />
                  )}
                </label>
              ))}
            </div>
          ))}
        </fieldset>
        <fieldset className="grid gap-3 rounded-md border p-3">
          <legend className="px-1 text-sm font-medium">0 种救援</legend>
          <label className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={policy.rescue_enabled}
              onChange={(event) =>
                setPolicy({ ...policy, rescue_enabled: event.target.checked })
              }
            />
            开放救援认领（全体用户可领）
          </label>
          <p className="text-sm text-muted-foreground">
            认领后按滚动窗口累计有效做种时长，窗口结束时按达成的最高档发放一次；窗口内一直没有做种记录会自动作废并退还名额。奖励由系统铸造，关闭此开关可随时停止新增认领。
          </p>
          <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
            {rescueFields.map(([key, title]) => (
              <label key={key} className="grid gap-1 text-sm">
                {title}
                <Input
                  type="number"
                  min={1}
                  step={1}
                  required
                  value={policy[key]}
                  onChange={(event) =>
                    setPolicy({ ...policy, [key]: Number(event.target.value) })
                  }
                />
              </label>
            ))}
          </div>
        </fieldset>
        <Button type="submit" className="w-fit">
          保存补种与救援设置
        </Button>
      </fieldset>
    </form>
  )
}
