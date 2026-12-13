import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { describe, expect, it } from "vitest"

import { sessionKeys } from "~/features/auth/api/session.mutations"
import {
  type MemberMedalOverview,
  medalKeys,
} from "~/features/economy/api/medals.queries"
import { MedalsPage } from "~/features/economy/pages/medals-page"

const userId = "0198f20a-6da8-7e51-9c64-111111111111"

describe("MedalsPage", () => {
  it("presents migrated holdings and shop entries using the Rousi-compatible structure", async () => {
    const user = userEvent.setup()
    const queryClient = medalQueryClient()

    render(
      <MemoryRouter initialEntries={["/medals"]}>
        <QueryClientProvider client={queryClient}>
          <MedalsPage />
        </QueryClientProvider>
      </MemoryRouter>
    )

    expect(
      await screen.findByRole("heading", { name: "勋章中心" })
    ).toBeVisible()
    expect(screen.getByText("10,000")).toBeVisible()
    expect(screen.getByText("2/3 已佩戴")).toBeVisible()
    expect(screen.getByText("转种组")).toBeVisible()
    expect(screen.getByRole("img", { name: "转种组" })).toBeVisible()
    expect(
      screen.getByRole("button", { name: "工作组权益自动生效" })
    ).toBeDisabled()
    expect(screen.getByText("上传 +15%")).toBeVisible()
    expect(screen.getByText("内部纪念章")).toBeVisible()

    await user.click(screen.getByText("勋章商店"))

    expect(screen.getByText("周年纪念章")).toBeVisible()
    expect(screen.getByText("2,500 魔力值")).toBeVisible()
    expect(screen.getByRole("button", { name: "购买" })).toBeEnabled()
    expect(screen.getByText("万里挑一")).toBeVisible()
    expect(screen.getByText("刮刮乐获奖纪念")).toBeVisible()
    expect(screen.getByText("刮刮乐稀有奖品 · 永久收藏")).toBeVisible()
    expect(screen.getByRole("img", { name: "转种组" })).toBeVisible()
    expect(screen.getByText("取得对应工作组成员资格后自动获得")).toBeVisible()
    expect(screen.getByRole("img", { name: "老站贡献者" })).toBeVisible()
    expect(screen.getByText("由管理员颁发")).toBeVisible()
    expect(screen.queryByText("内部纪念章")).not.toBeInTheDocument()
    // 展示型勋章的权益仍应显示（修复：过去 displayOnly 分支会隐藏权益徽章）
    expect(screen.getByText("上传 +15%")).toBeVisible()
    expect(screen.getAllByRole("button", { name: "购买" })).toHaveLength(1)

    await user.click(screen.getByText("我的勋章"))
    expect(screen.getByText("内部纪念章")).toBeVisible()
  })

  it("shows benefit badges on display-only shop medals that carry benefits", async () => {
    const user = userEvent.setup()
    const queryClient = medalQueryClient()

    render(
      <MemoryRouter initialEntries={["/medals"]}>
        <QueryClientProvider client={queryClient}>
          <MedalsPage />
        </QueryClientProvider>
      </MemoryRouter>
    )

    await user.click(await screen.findByText("勋章商店"))

    // 非购买类勋章（grant/scratch/workgroup）在商店中只做展示，
    // 但配置了权益时仍应向用户呈现加成信息。
    expect(screen.getByText("下载 -5%")).toBeVisible()
    expect(screen.getByText("魔力 +10%")).toBeVisible()
    expect(screen.getByText("邀请 +2")).toBeVisible()
  })
})

function medalQueryClient() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  queryClient.setQueryData(sessionKeys.current(), {
    user: {
      id: userId,
      username: "admin",
      display_name: "管理员",
      email_verified: true,
    },
    expires_at: "2026-09-19T01:30:00Z",
    csrf_token: "c".repeat(43),
  })
  queryClient.setQueryData(medalKeys.current(userId), overview)
  return queryClient
}

const overview: MemberMedalOverview = {
  settings: {
    enabled: true,
    maximum_wear_count: 3,
    maximum_upload_bonus_bps: 5000,
    maximum_download_discount_bps: 5000,
    maximum_magic_bonus_bps: 5000,
    maximum_invite_bonus: "10",
    condition_check_day: 1,
    condition_warning_days: 7,
    version: 1,
    updated_at: "2026-08-19T01:00:00Z",
  },
  magic_balance: "10000",
  benefits: {
    upload_bonus_bps: 1500,
    download_discount_bps: 500,
    magic_bonus_bps: 1000,
    invite_bonus: "2",
  },
  owned_count: "3",
  wearing_count: "2",
  shop_count: "4",
  items: [
    {
      id: "1",
      name: "转种组",
      description: "转种工作组成员勋章",
      acquisition_method: "workgroup",
      shop_visible: true,
      price: "0",
      duration_days: 0,
      upload_bonus_bps: 1500,
      download_discount_bps: 0,
      magic_bonus_bps: 0,
      invite_bonus: "0",
      is_workgroup: true,
      holding: {
        id: "101",
        state: "wearing",
        priority: 20,
        acquired_at: "2026-08-01T00:00:00Z",
        version: 1,
      },
      purchasable: false,
      purchase_unavailable_reason: "工作组勋章不能购买",
    },
    {
      id: "2",
      name: "老站贡献者",
      acquisition_method: "grant",
      shop_visible: true,
      price: "0",
      duration_days: 0,
      upload_bonus_bps: 0,
      download_discount_bps: 500,
      magic_bonus_bps: 1000,
      invite_bonus: "2",
      is_workgroup: false,
      holding: {
        id: "102",
        state: "wearing",
        priority: 10,
        acquired_at: "2026-08-01T00:00:00Z",
        version: 1,
      },
      purchasable: false,
    },
    {
      id: "3",
      name: "周年纪念章",
      description: "限时开放购买",
      acquisition_method: "purchase",
      shop_visible: true,
      price: "2500",
      duration_days: 365,
      upload_bonus_bps: 0,
      download_discount_bps: 0,
      magic_bonus_bps: 500,
      invite_bonus: "0",
      is_workgroup: false,
      inventory: "50",
      purchasable: true,
    },
    {
      id: "4",
      name: "万里挑一",
      description: "刮刮乐获奖纪念",
      acquisition_method: "scratch",
      shop_visible: true,
      price: "0",
      duration_days: 0,
      upload_bonus_bps: 0,
      download_discount_bps: 0,
      magic_bonus_bps: 0,
      invite_bonus: "0",
      is_workgroup: false,
      purchasable: false,
    },
    {
      id: "5",
      name: "内部纪念章",
      acquisition_method: "grant",
      shop_visible: false,
      price: "0",
      duration_days: 0,
      upload_bonus_bps: 0,
      download_discount_bps: 0,
      magic_bonus_bps: 0,
      invite_bonus: "0",
      is_workgroup: false,
      holding: {
        id: "103",
        state: "wearing",
        priority: 0,
        acquired_at: "2026-08-01T00:00:00Z",
        version: 1,
      },
      purchasable: false,
    },
  ],
}
