import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { describe, expect, it, vi } from "vitest"

import {
  medalDefinitionOverviewQueryOptions,
  type MedalDefinitionOverview,
} from "~/features/staff/api/medal-administration.queries"
import {
  managedUserDetailQueryOptions,
  type ManagedUserDetail,
} from "~/features/staff/api/user-administration.queries"
import { ManagedUserDialog } from "~/features/staff/components/managed-user-detail-sheet"
import { managedTrackerActivityQueryOptions } from "~/features/user/api/tracker-activity.queries"
import { apiClient } from "~/shared/api/client"

const userId = "0198f20a-6da8-7e51-9c64-777777777777"

const detail: ManagedUserDetail = {
  id: userId,
  numeric_id: 45,
  username: "dialog-target",
  display_name: "弹窗目标",
  email: "dialog@example.com",
  email_verified: true,
  banned: false,
  download_restricted: false,
  vip_enabled: false,
  vip_active: false,
  status: "active",
  version: 3,
  active_restriction_count: 0,
  uploaded_bytes: "10737418240",
  downloaded_bytes: "5368709120",
  credited_uploaded_bytes: "12884901888",
  charged_downloaded_bytes: "1073741824",
  magic_balance: "5000",
  level: 2,
  role_names: ["普通成员"],
  experience: "1200",
  donation_amount: "88.50",
  remaining_invites: 3,
  submitted_torrent_count: 4,
  published_torrent_count: 3,
  pending_review_torrent_count: 1,
  direct_invite_count: 2,
  inviter_numeric_id: null,
  inviter_username: null,
  registration_mode: "invite",
  registration_state: "completed",
  active_restrictions: [],
  manual_download_restriction: { active: false, version: 2 },
  manual_download_restriction_history: [],
  vip_state: {
    enabled: false,
    active: false,
    version: 2,
  },
  vip_history: [],
  created_at: "2026-08-01T09:00:00Z",
  updated_at: "2026-08-15T09:00:00Z",
}

describe("ManagedUserDialog", () => {
  it("keeps user administration in one modal and reveals one section at a time", async () => {
    const user = userEvent.setup()
    const onOpenChange = vi.fn()
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    })
    queryClient.setQueryData(
      managedUserDetailQueryOptions(userId).queryKey,
      detail
    )
    queryClient.setQueryData(
      managedTrackerActivityQueryOptions(userId).queryKey,
      {
        total_connections: 0,
        truncated: false,
        generated_at: "2026-08-28T22:42:00Z",
        items: [],
      }
    )

    render(
      <MemoryRouter>
        <QueryClientProvider client={queryClient}>
          <ManagedUserDialog
            open
            onOpenChange={onOpenChange}
            userId={userId}
            csrfToken="test-csrf"
            currentStaffUserId="0198f20a-6da8-7e51-9c64-999999999999"
            canRestrict
            canRevoke
            canDownloadRestrict
            canDownloadRevoke
            canManageVIP
            canGrantMedal={false}
            canAssignAssessment
            canAdjustData
            canReadNetworkHistory={false}
          />
        </QueryClientProvider>
      </MemoryRouter>
    )

    expect(screen.getByRole("dialog", { name: "用户设置" })).toBeInTheDocument()
    expect(screen.getByText("弹窗目标")).toBeVisible()
    expect(screen.getByRole("tab", { name: "基础信息" })).toHaveAttribute(
      "aria-selected",
      "true"
    )
    expect(screen.getByText("账户资料")).toBeVisible()
    expect(screen.getByRole("tab", { name: "数据设置" })).toBeVisible()
    expect(screen.getByRole("tab", { name: "BT 在线" })).toBeVisible()
    expect(screen.getByRole("tab", { name: "VIP 与考核" })).toBeVisible()
    expect(screen.getByRole("tab", { name: "访问限制" })).toBeVisible()
    expect(screen.queryByRole("tab", { name: "勋章" })).toBeNull()

    await user.click(screen.getByRole("tab", { name: "数据设置" }))
    expect(screen.getByText("当前账户数据")).toBeVisible()
    expect(screen.getByText("实际下载").nextElementSibling).toHaveTextContent(
      "5 GB"
    )
    expect(screen.getByText("有效下载").nextElementSibling).toHaveTextContent(
      "1 GB"
    )
    expect(screen.getByText("有效上传").nextElementSibling).toHaveTextContent(
      "12 GB"
    )
    expect(screen.getByText("12.00")).toBeVisible()
    expect(screen.getByRole("button", { name: "增减数据" })).toBeVisible()
    expect(screen.getByText("¥88.50")).toBeVisible()

    await user.click(screen.getByRole("tab", { name: "VIP 与考核" }))
    expect(screen.getByText("VIP 身份")).toBeVisible()
    expect(screen.getByText("账户状态与新人考核")).toBeVisible()

    await user.click(screen.getByRole("button", { name: "关闭" }))
    expect(onOpenChange.mock.calls[0]?.[0]).toBe(false)
  })

  it("grants the selected medal to the user in the open dialog", async () => {
    const user = userEvent.setup()
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    queryClient.setQueryData(
      managedUserDetailQueryOptions(userId).queryKey,
      detail
    )
    const timestamp = "2026-08-28T22:42:00Z"
    const definition = {
      id: "27",
      name: "活动纪念勋章",
      acquisition_method: "grant" as const,
      price: "0",
      duration_days: 0,
      display_on_page: false,
      priority: 0,
      upload_bonus_bps: 0,
      download_discount_bps: 0,
      magic_bonus_bps: 0,
      invite_bonus: "0",
      is_workgroup: false,
      pool_eligible: false,
      periodic_reward_magic: "0",
      conditions_count: "0",
      privileges_count: "0",
      version: 1,
      holder_count: "0",
      active_holder_count: "0",
      wearing_count: "0",
      created_at: timestamp,
      updated_at: timestamp,
    }
    const overview: MedalDefinitionOverview = {
      total: "2",
      settings: {
        enabled: true,
        maximum_wear_count: 5,
        maximum_upload_bonus_bps: 10000,
        maximum_download_discount_bps: 10000,
        maximum_magic_bonus_bps: 10000,
        maximum_invite_bonus: "10",
        condition_check_day: 1,
        condition_warning_days: 7,
        version: 1,
        updated_at: timestamp,
      },
      items: [
        definition,
        {
          ...definition,
          id: "28",
          name: "种审组勋章",
          is_workgroup: true,
          acquisition_method: "workgroup",
        },
      ],
    }
    queryClient.setQueryData(
      medalDefinitionOverviewQueryOptions().queryKey,
      overview
    )
    const post = vi.spyOn(apiClient, "POST").mockResolvedValue({
      data: { medal_id: "27", user_medal_id: "8", granted_at: timestamp },
      response: new Response(null, { status: 201 }),
    })
    const invalidate = vi
      .spyOn(queryClient, "invalidateQueries")
      .mockResolvedValue(undefined)
    try {
      render(
        <MemoryRouter>
          <QueryClientProvider client={queryClient}>
            <ManagedUserDialog
              open
              onOpenChange={() => {}}
              userId={userId}
              csrfToken="test-csrf"
              currentStaffUserId="staff"
              canRestrict={false}
              canRevoke={false}
              canDownloadRestrict={false}
              canDownloadRevoke={false}
              canManageVIP={false}
              canGrantMedal
              canAssignAssessment={false}
              canAdjustData={false}
              canReadNetworkHistory={false}
            />
          </QueryClientProvider>
        </MemoryRouter>
      )
      await user.click(await screen.findByRole("tab", { name: "勋章" }))
      await user.click(screen.getByRole("combobox", { name: "勋章" }))
      expect(screen.queryByRole("option", { name: "种审组勋章" })).toBeNull()
      await user.click(screen.getByRole("option", { name: "活动纪念勋章" }))
      await user.type(screen.getByLabelText("发放原因"), "参加社区活动")
      await user.click(screen.getByRole("button", { name: "发放勋章" }))
      expect(await screen.findByText("已发放「活动纪念勋章」")).toBeVisible()
      expect(post).toHaveBeenCalledWith(
        "/api/v1/admin/users/{user_id}/medals",
        {
          params: {
            path: { user_id: userId },
            header: {
              "X-CSRF-Token": "test-csrf",
              "Idempotency-Key": expect.any(String),
            },
          },
          body: { medal_id: "27", reason: "参加社区活动" },
        }
      )
    } finally {
      post.mockRestore()
      invalidate.mockRestore()
    }
  })
})
