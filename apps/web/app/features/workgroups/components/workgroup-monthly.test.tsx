import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, describe, expect, it, vi } from "vitest"

import {
  RetentionChoiceList,
  WorkgroupPayrollPanel,
  WorkgroupPayrollSettings,
} from "~/features/workgroups/components/workgroup-monthly"
import type { components } from "~/generated/api"

const member: components["schemas"]["WorkgroupMembership"] = {
  id: "0198f200-6da8-7e51-9c64-111111111111",
  user_id: "0198f200-6da8-7e51-9c64-222222222222",
  user_numeric_id: 12368,
  username: "member",
  display_name: "成员",
  group_kind: "retention",
  status: "active",
  source: "staff",
  version: 1,
  started_at: "2026-08-01T00:00:00Z",
  updated_at: "2026-08-01T00:00:00Z",
}

it("recognizes online seeds in one request and reports the ones that are full", async () => {
  const user = userEvent.setup()
  const fetchMock = vi.fn((request: Request) =>
    Promise.resolve(
      request.method === "POST"
        ? Response.json({
            claimed: 102,
            already_claimed: 3,
            outside_policy: 2,
            at_capacity: [{ torrent_id: 42, title: "已有两人保种" }],
            tracker_truncated: false,
            seeding_count: 108,
            seeding_bytes: "2199023255552",
          })
        : Response.json({
            items: [],
            required_hours: 168,
            slot_limit: 2,
            minimum_count: 1,
            minimum_bytes: "4096",
          })
    )
  )
  vi.stubGlobal("fetch", fetchMock)
  try {
    render(
      <MemoryRouter>
        <QueryClientProvider client={new QueryClient()}>
          <RetentionChoiceList userKey="member" csrfToken="csrf" />
        </QueryClientProvider>
      </MemoryRouter>
    )
    await screen.findByText(/每种有效做种满 168 小时/)
    await user.click(
      screen.getByRole("button", { name: "一键认领正在做种的种子" })
    )
    expect(
      await screen.findByText(/新认领 102 个.*名额已满 1 个/)
    ).toBeVisible()
    expect(screen.getByText("总做种数 108 个")).toBeVisible()
    expect(screen.getByText(/总做种体积 2.*[Tt]/)).toBeVisible()
    await user.click(screen.getByText("查看名额已满的种子，请另选种子"))
    expect(
      screen.getByRole("link", { name: "#42 已有两人保种" })
    ).toHaveAttribute("href", "/torrents/42")
    const imports = fetchMock.mock.calls.filter(
      ([request]) => request.method === "POST"
    )
    expect(imports).toHaveLength(1)
    expect(imports[0][0].url).toMatch(/\/retention\/choices\/import$/)
    expect(imports[0][0].headers.get("x-csrf-token")).toBe("csrf")
  } finally {
    vi.unstubAllGlobals()
  }
})

const configuredPolicy = {
  group_kind: member.group_kind,
  effective_month: "2026-10",
  amount: 500000,
  minimum_count: 10,
  minimum_bytes: "2199023255552",
}

const unconfiguredPolicy = {
  group_kind: member.group_kind,
  amount: 0,
  minimum_count: 0,
  minimum_bytes: "0",
}

const eligiblePreview = {
  month: "2026-10",
  username: member.username,
  group_kind: member.group_kind,
  amount: 500000,
  state: "eligible",
  contribution: 12,
  target: 10,
  qualified_bytes: "2199023255552",
  pending_count: 0,
  missing_hours: 0,
  preview_digest: "a".repeat(64),
}

describe("WorkgroupPayrollPanel", () => {
  afterEach(() => vi.unstubAllGlobals())

  it("sends the preview fingerprint only after explicit confirmation", async () => {
    const user = userEvent.setup()
    const preview = { ...eligiblePreview, missing_hours: 5 }
    const fetchMock = vi
      .fn()
      .mockImplementationOnce(() => Response.json(unconfiguredPolicy))
      .mockImplementationOnce(() => Response.json(preview))
      .mockImplementationOnce(() =>
        Response.json({
          ...preview,
          state: "paid",
          paid_at: "2026-11-27T00:00:00Z",
        })
      )
    vi.stubGlobal("fetch", fetchMock)
    render(
      <QueryClientProvider client={new QueryClient()}>
        <WorkgroupPayrollPanel
          membership={member}
          userKey="staff"
          csrfToken={"s".repeat(43)}
          canPay
        />
      </QueryClientProvider>
    )
    await user.type(
      await screen.findByRole("spinbutton", { name: "应发魔力" }),
      "500000"
    )
    await user.click(screen.getByRole("button", { name: "预览工资" }))

    const confirmation = await screen.findByRole("button", {
      name: "确认发放 500,000 魔力",
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    const previewRequest = fetchMock.mock.calls[1][0] as Request
    expect(previewRequest.url).toMatch(/\/payroll\/preview$/)
    expect(await previewRequest.json()).not.toHaveProperty("preview_digest")

    await user.click(confirmation)
    expect(await screen.findByText(/member · 已发放/)).toBeVisible()
    const issueRequest = fetchMock.mock.calls[2][0] as Request
    expect(issueRequest.url).toMatch(/\/payroll\/issue$/)
    expect(await issueRequest.json()).toMatchObject({
      amount: 500000,
      preview_digest: preview.preview_digest,
    })
  })

  it("shows the group terms and omits the manual issue control for automatic months", async () => {
    const user = userEvent.setup()
    const fetchMock = vi
      .fn()
      .mockImplementationOnce(() => Response.json(configuredPolicy))
      .mockImplementationOnce(() => Response.json(eligiblePreview))
    vi.stubGlobal("fetch", fetchMock)
    render(
      <QueryClientProvider client={new QueryClient()}>
        <WorkgroupPayrollPanel
          membership={member}
          userKey="staff"
          csrfToken={"s".repeat(43)}
          canPay
        />
      </QueryClientProvider>
    )

    expect(await screen.findByText("统一月薪 500,000 魔力")).toBeVisible()
    expect(
      screen.queryByRole("spinbutton", { name: "应发魔力" })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "预览工资" }))
    expect(await screen.findByText(/达标，待自动发放/)).toBeVisible()
    expect(
      screen.queryByRole("button", { name: /确认发放/ })
    ).not.toBeInTheDocument()
    const previewRequest = fetchMock.mock.calls[1][0] as Request
    expect(await previewRequest.json()).toMatchObject({
      amount: 500000,
      minimum_count: 10,
      minimum_bytes: "2199023255552",
    })
  })

  it("saves next month's retention salary and thresholds separately", async () => {
    const user = userEvent.setup()
    const now = new Date()
    const current = now.toISOString().slice(0, 7)
    const next = new Date(
      Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 1)
    )
      .toISOString()
      .slice(0, 7)
    let nextPolicy = { ...unconfiguredPolicy, effective_month: current }
    const fetchMock = vi.fn((request: Request) => {
      if (request.method === "PUT") {
        nextPolicy = { ...configuredPolicy, effective_month: next }
        return Response.json(nextPolicy)
      }
      return Response.json(
        new URL(request.url).searchParams.get("month") === next
          ? nextPolicy
          : unconfiguredPolicy
      )
    })
    vi.stubGlobal("fetch", fetchMock)
    render(
      <QueryClientProvider client={new QueryClient()}>
        <WorkgroupPayrollSettings
          group="retention"
          userKey="staff"
          csrfToken={"s".repeat(43)}
          canPay
        />
      </QueryClientProvider>
    )
    await user.selectOptions(
      screen.getByRole("combobox", { name: "工资生效月份（UTC）" }),
      next
    )
    expect(
      await screen.findByText(`当前沿用 ${current} 的设置。`)
    ).toBeVisible()
    for (const [name, value] of [
      ["统一月薪（魔力，0 为暂停）", "500000"],
      ["最低达标种数", "10"],
      ["最低达标体积（GiB）", "2048"],
    ] as const) {
      const field = await screen.findByRole("spinbutton", { name })
      await user.clear(field)
      await user.type(field, value)
    }
    await user.click(screen.getByRole("button", { name: "保存工资规则" }))
    expect(await screen.findByText(`${next} 工资规则已保存。`)).toBeVisible()
    const update = fetchMock.mock.calls.find(
      ([request]) => request.method === "PUT"
    )?.[0]
    expect(update?.url).toMatch(/\/retention\/payroll\/policy$/)
    expect(await update?.json()).toEqual({
      month: next,
      amount: 500000,
      minimum_count: 10,
      minimum_bytes: "2199023255552",
    })
    await user.selectOptions(
      screen.getByRole("combobox", { name: "工资生效月份（UTC）" }),
      current
    )
    expect(
      await screen.findByRole("spinbutton", {
        name: "统一月薪（魔力，0 为暂停）",
      })
    ).toHaveValue(0)
  })
})
