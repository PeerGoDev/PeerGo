import { useState, type FormEvent } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { Button } from "~/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "~/components/ui/card"
import { Field, FieldLabel } from "~/components/ui/field"
import { Input } from "~/components/ui/input"
import { Switch } from "~/components/ui/switch"
import { StaffAccessGate } from "~/features/staff/components/staff-access-gate"
import { StaffPageFrame } from "~/features/staff/components/staff-page-frame"
import { StaffPageHeader } from "~/features/staff/components/staff-page-header"
import { hasCapability } from "~/features/staff/model/capability"
import type { components } from "~/generated/api"
import { apiClient } from "~/shared/api/client"
import { ApiProblemError, requestErrorDescription } from "~/shared/api/problem"
import { formatDateTime } from "~/shared/formatters/date-time"

const policyKey = ["staff", "account-retention"] as const
const header = {
  title: "账号保留",
  description: "配置不活跃提醒、魔力扣费、账号停用与付费保护。",
}

export function StaffAccountRetentionPage() {
  return (
    <StaffAccessGate
      requiredAction="account.retention.manage.read"
      pageHeader={header}
    >
      {({ session, capabilities }) => (
        <Settings
          csrf={session.csrf_token}
          canEdit={hasCapability(capabilities, "account.retention.update")}
        />
      )}
    </StaffAccessGate>
  )
}

function Settings({ csrf, canEdit }: { csrf: string; canEdit: boolean }) {
  const policy = useQuery({
    queryKey: policyKey,
    retry: false,
    queryFn: async () => {
      const { data, error, response } = await apiClient.GET(
        "/api/v1/admin/settings/account-retention"
      )
      if (!response.ok || !data) {
        throw new ApiProblemError(response.status, error)
      }
      return data
    },
  })
  const [saved, setSaved] = useState(false)
  return (
    <StaffPageFrame>
      <StaffPageHeader {...header} />
      {policy.isPending ? <p role="status">正在读取规则…</p> : null}
      {policy.isError ? (
        <div className="flex flex-wrap items-center gap-3">
          <p role="alert">{requestErrorDescription(policy.error)}</p>
          <Button
            variant="outline"
            size="sm"
            onClick={() => void policy.refetch()}
          >
            重试
          </Button>
        </div>
      ) : null}
      {saved ? <p role="status">账号保留规则已保存。</p> : null}
      {policy.data ? (
        <PolicyForm
          key={policy.data.version}
          policy={policy.data}
          csrf={csrf}
          canEdit={canEdit}
          onSaved={() => setSaved(true)}
        />
      ) : null}
    </StaffPageFrame>
  )
}

const numberFields = [
  { name: "reminder_days", label: "未登录多少天后发邮件", min: 1, max: 3649 },
  { name: "penalty_days", label: "未登录多少天后开始扣费", min: 2, max: 3650 },
  { name: "daily_magic", label: "每日扣除魔力", min: 1, max: 1000000000 },
  {
    name: "protection_price",
    label: "购买保护所需魔力",
    min: 0,
    max: 1000000000,
  },
  { name: "protection_days", label: "保护有效天数", min: 1, max: 3650 },
] as const

function PolicyForm({
  policy,
  csrf,
  canEdit,
  onSaved,
}: {
  policy: components["schemas"]["AccountRetentionPolicy"]
  csrf: string
  canEdit: boolean
  onSaved: () => void
}) {
  const [enabled, setEnabled] = useState(policy.enabled)
  const [disableAtZero, setDisableAtZero] = useState(policy.disable_at_zero)
  const client = useQueryClient()
  const save = useMutation({
    mutationFn: async (
      body: components["schemas"]["UpdateAccountRetentionPolicyRequest"]
    ) => {
      const { data, error, response } = await apiClient.PUT(
        "/api/v1/admin/settings/account-retention",
        {
          params: { header: { "X-CSRF-Token": csrf } },
          body,
        }
      )
      if (!response.ok || !data) {
        throw new ApiProblemError(response.status, error)
      }
      return data
    },
    onSuccess: (data) => {
      onSaved()
      client.setQueryData(policyKey, data)
    },
    onError: () => {
      // 保存失败时回滚开关状态到服务端已持久化的值，避免界面停留在「已开启」
      // 而实际未生效、刷新后又被打回关闭，让用户误以为保存成功。
      setEnabled(policy.enabled)
      setDisableAtZero(policy.disable_at_zero)
    },
  })

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    save.mutate({
      expected_version: policy.version,
      enabled,
      disable_at_zero: disableAtZero,
      reminder_days: Number(form.get("reminder_days")),
      penalty_days: Number(form.get("penalty_days")),
      daily_magic: Number(form.get("daily_magic")),
      protection_price: Number(form.get("protection_price")),
      protection_days: Number(form.get("protection_days")),
    })
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>不活跃处理规则</CardTitle>
        <CardDescription>
          {policy.enabled_since
            ? `规则自 ${formatDateTime(policy.enabled_since)} 启用。`
            : "规则尚未启用。"}
          启用时给现有账号完整的提醒和扣费期限。已购买保护按原到期时间生效。
        </CardDescription>
      </CardHeader>
      <CardContent>
        <form onSubmit={submit} className="space-y-5">
          <fieldset disabled={!canEdit || save.isPending} className="space-y-4">
            <label className="flex items-center gap-3 text-sm">
              <Switch checked={enabled} onCheckedChange={setEnabled} />
              启用账号保留规则
            </label>
            <label className="flex items-center gap-3 text-sm">
              <Switch
                checked={disableAtZero}
                onCheckedChange={setDisableAtZero}
              />
              扣费阶段魔力归零后自动停用
            </label>
            <div className="grid max-w-2xl gap-4 sm:grid-cols-2">
              {numberFields.map((field) => (
                <Field key={field.name}>
                  <FieldLabel htmlFor={field.name}>{field.label}</FieldLabel>
                  <Input
                    id={field.name}
                    name={field.name}
                    type="number"
                    min={field.min}
                    max={field.max}
                    defaultValue={policy[field.name]}
                    required
                  />
                </Field>
              ))}
            </div>
          </fieldset>
          {save.isError ? (
            <div className="flex flex-wrap items-center gap-3">
              <p role="alert" className="text-sm text-destructive">
                保存未生效，请重试：{requestErrorDescription(save.error)}
              </p>
              {save.error instanceof ApiProblemError &&
              save.error.status === 409 ? (
                <Button
                  type="button"
                  variant="outline"
                  onClick={() =>
                    void client.invalidateQueries({ queryKey: policyKey })
                  }
                >
                  读取最新规则
                </Button>
              ) : null}
            </div>
          ) : null}
          {canEdit ? (
            <Button disabled={save.isPending}>
              {save.isPending ? "正在保存…" : "保存规则"}
            </Button>
          ) : null}
        </form>
      </CardContent>
    </Card>
  )
}
