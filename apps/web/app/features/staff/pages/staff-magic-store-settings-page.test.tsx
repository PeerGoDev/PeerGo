import { QueryClientProvider } from "@tanstack/react-query"
import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { afterEach, expect, it, vi } from "vitest"

import { magicStoreKeys } from "~/features/economy/api/magic-store.queries"
import { sicboSettings } from "~/features/economy/test-utils/sicbo-settings"
import { medalAdministrationKeys } from "~/features/staff/api/medal-administration.queries"
import { createStaffPageQueryClient } from "~/features/staff/test-utils/create-staff-page-query-client"
import { apiClient } from "~/shared/api/client"
import { StaffMagicStoreSettingsPage } from "./staff-magic-store-settings-page"

const overview = {
  version: 8,
  updated_at: "2026-12-01T08:00:00Z",
  revisions: [],
  accounts: {
    shop_sink: "0",
    game_house: "0",
    lottery_pool: "0",
    pvp_escrow: "0",
  },
  settings: {
    timezone: "Asia/Shanghai",
    shop_enabled: true,
    invite: {},
    temporary_invite: {},
    vip: {},
    name_color: {},
    makeup_card: {},
    upload_credit: { enabled: false, price: 10000, gib: 1, monthly_limit: 10 },
    games_enabled: true,
    scratch: {
      price: 100,
      prizes: [
        { label: "未中", weight: 1, payout: 0 },
        { label: "中奖", weight: 1, payout: 100 },
      ],
    },
    lottery: { tiers: [] },
    pvp: {},
    sicbo: sicboSettings,
    tasks: [],
  },
}

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function renderSettings(grant: boolean) {
  const client = createStaffPageQueryClient([
    "economy.magicstore.manage.read",
    "economy.magicstore.update",
    "economy.medal.manage.read",
    ...(grant ? ["economy.medal.grant"] : []),
  ])
  client.setQueryData(magicStoreKeys.admin(), overview)
  client.setQueryData(medalAdministrationKeys.overview(), {
    items: [
      {
        id: "15",
        name: "财神",
        acquisition_method: "grant",
        is_workgroup: false,
      },
      {
        id: "16",
        name: "购买类",
        acquisition_method: "purchase",
        is_workgroup: false,
      },
      {
        id: "17",
        name: "工作组",
        acquisition_method: "grant",
        is_workgroup: true,
      },
    ],
  })
  vi.stubGlobal("fetch", async () => Response.json(overview))
  render(
    <MemoryRouter initialEntries={["/staff/settings/magic-store"]}>
      <QueryClientProvider client={client}>
        <StaffMagicStoreSettingsPage />
      </QueryClientProvider>
    </MemoryRouter>
  )
}

it("does not allow changing title medals without the grant permission", () => {
  renderSettings(false)
  expect(screen.getByLabelText("每日财神")).toBeDisabled()
  expect(screen.getByLabelText("押大或押小（倍）")).toBeEnabled()
})

it("saves the exact amount in GB for a TB offer and rejects fractional GB", async () => {
  const put = vi.spyOn(apiClient, "PUT").mockResolvedValue({
    data: { ...overview, version: 9 },
    response: new Response(),
  })
  renderSettings(false)
  const change = (label: string, value: string) =>
    fireEvent.change(screen.getByLabelText(label), { target: { value } })
  change("变更原因", "开放魔力商店按份兑换有效上传量")
  fireEvent.click(screen.getByRole("switch", { name: "开放上传量兑换" }))
  change("每份所需魔力", "76543")
  change("每月兑换上限（份）", "4")
  change("上传量单位", "TB")
  change("每份上传量", "0.1")
  const save = screen.getByRole("button", { name: "保存并立即生效" })
  fireEvent.click(save)
  expect(put).not.toHaveBeenCalled()
  change("每份上传量", "1.5")
  fireEvent.click(save)
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    body: {
      settings: {
        upload_credit: {
          enabled: true,
          price: 76543,
          gib: 1536,
          monthly_limit: 4,
        },
      },
    },
  })
})

it(
  "validates the lock window and saves multipliers, rebate, daily limit and medals",
  { timeout: 15000 },
  async () => {
    const put = vi.spyOn(apiClient, "PUT").mockResolvedValue({
      data: { ...overview, version: 9 },
      response: new Response(),
    })
    renderSettings(true)
    const change = (label: string, value: string) =>
      fireEvent.change(screen.getByLabelText(label), { target: { value } })
    const save = screen.getByRole("button", { name: "保存并立即生效" })
    change("变更原因", "调整骰宝返还及每人每日下注次数上限")
    change("提前封盘（秒）", "59")
    fireEvent.click(save)
    expect(screen.getByText(/至少需要留出 5 秒/)).toBeInTheDocument()
    expect(put).not.toHaveBeenCalled()
    change("提前封盘（秒）", "0")
    change("每日下注次数上限", "25")
    change("押大或押小（倍）", "1.9234")
    change("昨日净亏损返还（%）", "12.34")
    expect(screen.queryByText(/购买类 ·/)).not.toBeInTheDocument()
    expect(screen.queryByText(/工作组 ·/)).not.toBeInTheDocument()
    change("每日财神", "15")
    change("每月财神爷", "15")
    fireEvent.click(save)
    expect(screen.getByText(/不能绑定多个骰宝称号/)).toBeInTheDocument()
    change("每月财神爷", "0")
    fireEvent.click(save)
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(put.mock.calls[0]?.[1]).toMatchObject({
      body: {
        expected_version: 8,
        settings: {
          sicbo: {
            lock_seconds: 0,
            daily_bet_limit: 25,
            odds: { big_small_bps: 19234 },
            rebate_bps: 1234,
            title_medals: { daily_god: 15, monthly_god: 0 },
          },
        },
      },
    })
  }
)
