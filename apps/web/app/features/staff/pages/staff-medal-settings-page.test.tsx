import { QueryClientProvider } from "@tanstack/react-query"
import { render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { describe, expect, it, vi } from "vitest"

import {
  type MedalDefinition,
  type MedalDefinitionOverview,
  medalDefinitionOverviewQueryOptions,
} from "~/features/staff/api/medal-administration.queries"
import { StaffMedalSettingsPage } from "~/features/staff/pages/staff-medal-settings-page"
import { MedalDefinitionDialog } from "~/features/staff/components/medal-definition-dialog"
import { createStaffPageQueryClient } from "~/features/staff/test-utils/create-staff-page-query-client"
import { apiClient } from "~/shared/api/client"

describe("StaffMedalSettingsPage", () => {
  it("fills the image address after uploading small artwork", async () => {
    const user = userEvent.setup()
    const csrfToken = "s".repeat(43)
    const path = "/api/v1/medal-artwork/" + "a".repeat(64) + ".png"
    const upload = vi.spyOn(apiClient, "POST").mockResolvedValue({
      data: { path },
      response: new Response(null, { status: 201 }),
    })
    try {
      render(
        <QueryClientProvider client={createStaffPageQueryClient([])}>
          <MedalDefinitionDialog
            open
            onOpenChange={() => {}}
            csrfToken={csrfToken}
          />
        </QueryClientProvider>
      )
      const file = new File(["image"], "medal.png", { type: "image/png" })
      await user.upload(screen.getByLabelText("上传小图"), file)
      await waitFor(() =>
        expect(screen.getByLabelText("小图地址")).toHaveValue(path)
      )
      expect(screen.getByAltText("勋章图片预览")).toHaveAttribute("src", path)
      expect(upload).toHaveBeenCalledWith(
        "/api/v1/admin/settings/medals/artwork",
        expect.objectContaining({
          params: {
            query: { mode: "create" },
            header: { "X-CSRF-Token": csrfToken },
          },
          headers: { "Content-Type": "application/octet-stream" },
        })
      )
      const options = upload.mock.calls[0]?.[1] as unknown as {
        bodySerializer: () => File
      }
      expect(options.bodySerializer()).toBe(file)
    } finally {
      upload.mockRestore()
    }
  })

  it("renders imported definitions, holdings and missing-image status", async () => {
    const queryClient = createStaffPageQueryClient([
      "economy.medal.manage.read",
      "economy.medal.create",
      "economy.medal.update",
      "workgroup.manage.read",
    ])
    queryClient.setQueryData(
      medalDefinitionOverviewQueryOptions().queryKey,
      medalOverviewFixture(
        [
          medalFixture({
            id: "1",
            name: "种审组",
            acquisition_method: "workgroup",
            holder_count: "25",
            active_holder_count: "24",
            wearing_count: "24",
            magic_bonus_bps: 1500,
            conditions_count: "1",
            privileges_count: "2",
          }),
          medalFixture({
            id: "2",
            name: "站点贡献者",
            acquisition_method: "sponsor",
            holder_count: "40438",
            active_holder_count: "40000",
            wearing_count: "1024",
            image_small_path: "/uploads/medals/supporter.webp",
          }),
        ],
        "20"
      )
    )

    render(
      <MemoryRouter initialEntries={["/staff/settings/medals"]}>
        <QueryClientProvider client={queryClient}>
          <StaffMedalSettingsPage />
        </QueryClientProvider>
      </MemoryRouter>
    )

    expect(
      await screen.findByRole("heading", { name: "勋章管理" })
    ).toBeVisible()
    expect(screen.getByText("40,463")).toBeVisible()
    expect(screen.getByText("种审组")).toBeVisible()
    expect(screen.getByText("工作组")).toBeVisible()
    expect(screen.getByText("魔力 +15%")).toBeVisible()
    expect(screen.getByText("旧站勋章图片尚未全部绑定")).toBeVisible()
    expect(screen.getByText("旧站条件已归档，工作组目标独立管理")).toBeVisible()
    expect(
      screen.getByRole("link", { name: "前往工作组目标" })
    ).toHaveAttribute("href", "/staff/workgroups")
    expect(screen.getByRole("button", { name: "新增勋章" })).toBeEnabled()
    expect(screen.getByRole("button", { name: "编辑规则" })).toBeEnabled()
    expect(screen.getByRole("button", { name: "编辑 种审组" })).toBeEnabled()
  })

  it("reloads conflicting medal settings without losing edits or uploading artwork again", async () => {
    const user = userEvent.setup()
    const queryClient = createStaffPageQueryClient([
      "economy.medal.manage.read",
      "economy.medal.update",
    ])
    const original = medalFixture({
      id: "24",
      name: "三周年纪念勋章",
      description: "原有说明",
      price: "266666",
      version: 5,
    })
    const latest = {
      ...original,
      description: "后台的新说明",
      price: "300000",
      image_large_path: "/uploads/medals/latest-large.webp",
      version: 6,
    }
    const overview = medalOverviewFixture([latest])
    queryClient.setQueryData(
      medalDefinitionOverviewQueryOptions().queryKey,
      medalOverviewFixture([original])
    )
    const path = "/api/v1/medal-artwork/" + "b".repeat(64) + ".webp"
    const upload = vi.spyOn(apiClient, "POST").mockResolvedValue({
      data: { path },
      response: new Response(null, { status: 201 }),
    })
    const save = vi
      .spyOn(apiClient, "PUT")
      .mockResolvedValueOnce({
        error: {
          status: 409,
          code: "medal_version_conflict",
          title: "勋章版本已经变化",
          detail: "当前编辑基于旧版本，请重新载入后再提交。",
          type: "about:blank",
          request_id: "11111111-1111-4111-8111-111111111111",
        },
        response: new Response(null, { status: 409 }),
      })
      .mockResolvedValue({
        data: { ...latest, version: 7 },
        response: new Response(null, { status: 200 }),
      })
    const get = vi
      .spyOn(apiClient, "GET")
      .mockResolvedValueOnce({
        error: {
          status: 503,
          code: "unavailable",
          title: "最新设置暂时无法读取",
          type: "about:blank",
          request_id: "22222222-2222-4222-8222-222222222222",
        },
        response: new Response(null, { status: 503 }),
      })
      .mockResolvedValue({
        data: overview,
        response: new Response(null, { status: 200 }),
      } as never)
    try {
      render(
        <MemoryRouter initialEntries={["/staff/settings/medals"]}>
          <QueryClientProvider client={queryClient}>
            <StaffMedalSettingsPage />
          </QueryClientProvider>
        </MemoryRouter>
      )
      await user.click(
        screen.getByRole("button", { name: "编辑 三周年纪念勋章" })
      )
      const description = screen.getByLabelText("说明", { exact: true })
      await user.clear(description)
      await user.type(description, "我的说明")
      await user.upload(
        screen.getByLabelText("上传小图"),
        new File(["image"], "medal.webp", { type: "image/webp" })
      )
      await waitFor(() =>
        expect(screen.getByLabelText("小图地址")).toHaveValue(path)
      )
      await user.click(screen.getByRole("button", { name: "保存修改" }))
      await screen.findByText("勋章设置未保存")
      expect(save).toHaveBeenCalledTimes(1)
      expect(save).toHaveBeenCalledWith(
        "/api/v1/admin/settings/medals/{medal_id}",
        expect.objectContaining({
          body: expect.objectContaining({ expected_version: 5 }),
        })
      )
      await user.type(screen.getByLabelText("修改说明"), "保留草稿中的修改记录")
      expect(screen.getByRole("button", { name: "保存修改" })).toBeDisabled()
      await user.click(screen.getByRole("button", { name: "重新载入" }))
      expect(await screen.findByText(/最新设置暂时无法读取/)).toBeVisible()
      expect(screen.getByRole("dialog")).toBeVisible()
      expect(description).toHaveValue("我的说明")
      expect(screen.getByLabelText("小图地址")).toHaveValue(path)

      await user.click(screen.getByRole("button", { name: "重新载入" }))
      expect(await screen.findByText("已重新载入第 6 版")).toBeVisible()
      const reloadNotice = within(screen.getByRole("status"))
      expect(reloadNotice.getByText("后台的新说明")).toBeVisible()
      expect(reloadNotice.getByText("我的说明")).toBeVisible()
      expect(description).toHaveValue("我的说明")
      expect(screen.getByLabelText("价格（魔力值）")).toHaveValue("300000")
      expect(screen.getByLabelText("大图地址")).toHaveValue(
        latest.image_large_path
      )
      expect(screen.getByLabelText("小图地址")).toHaveValue(path)
      expect(screen.getByAltText("勋章图片预览")).toHaveAttribute("src", path)
      expect(screen.getByLabelText("修改说明")).toHaveValue(
        "保留草稿中的修改记录"
      )
      expect(get).toHaveBeenCalledWith("/api/v1/admin/settings/medals", {
        cache: "no-store",
      })
      expect(upload).toHaveBeenCalledTimes(1)
      expect(save).toHaveBeenCalledTimes(1)

      await user.click(screen.getByRole("button", { name: "保存修改" }))
      expect(save).toHaveBeenLastCalledWith(
        "/api/v1/admin/settings/medals/{medal_id}",
        expect.objectContaining({
          body: expect.objectContaining({
            expected_version: 6,
            description: "我的说明",
            price: "300000",
            image_large_path: latest.image_large_path,
            image_small_path: path,
            reason: "保留草稿中的修改记录",
          }),
        })
      )
      await waitFor(() =>
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument()
      )
    } finally {
      get.mockRestore()
      save.mockRestore()
      upload.mockRestore()
    }
  })
})

function medalOverviewFixture(
  items: MedalDefinition[],
  total = String(items.length)
): MedalDefinitionOverview {
  return {
    settings: {
      enabled: true,
      maximum_wear_count: 3,
      maximum_upload_bonus_bps: 20_000,
      maximum_download_discount_bps: 10_000,
      maximum_magic_bonus_bps: 10_000,
      maximum_invite_bonus: "10",
      condition_check_day: 1,
      condition_warning_days: 7,
      version: 1,
      updated_at: "2026-08-18T08:00:00Z",
    },
    items,
    total,
  }
}

function medalFixture(override: Partial<MedalDefinition>): MedalDefinition {
  return {
    id: "1",
    name: "勋章",
    description: null,
    image_large_path: null,
    image_small_path: null,
    acquisition_method: "grant",
    price: "0",
    duration_days: 0,
    display_on_page: true,
    priority: 0,
    upload_bonus_bps: 0,
    download_discount_bps: 0,
    magic_bonus_bps: 0,
    invite_bonus: "0",
    is_workgroup: false,
    pool_eligible: false,
    periodic_reward_magic: "0",
    reward_cycle: null,
    sale_begin_at: null,
    sale_end_at: null,
    inventory: null,
    conditions_count: "0",
    privileges_count: "0",
    version: 1,
    holder_count: "0",
    active_holder_count: "0",
    wearing_count: "0",
    created_at: "2026-08-18T08:00:00Z",
    updated_at: "2026-08-18T08:00:00Z",
    ...override,
  }
}
