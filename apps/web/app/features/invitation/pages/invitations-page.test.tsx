import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { act, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, describe, expect, it, vi } from "vitest"

import { sessionKeys } from "~/features/auth/api/session.mutations"
import { capabilityKeys } from "~/features/authz/api/capabilities.queries"
import {
  type InvitationOverview,
  type MemberInvitation,
  invitationKeys,
} from "~/features/invitation/api/invitations.queries"
import { InvitationsPage } from "~/features/invitation/pages/invitations-page"

const userId = "0198f20a-6da8-7e51-9c64-111111111111"
const invitationId = "0198f20a-6da8-7e51-9c64-222222222222"

describe("InvitationsPage", () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it("explains why member issuance is currently unavailable", async () => {
    const queryClient = invitationQueryClient(disabledOverview)

    renderPage(queryClient)

    expect(await screen.findByRole("heading", { name: "邀请" })).toBeVisible()
    expect(screen.getByText("剩余邀请")).toBeVisible()
    expect(screen.getByText("5")).toBeVisible()
    expect(screen.getByText("成员邀请暂未开放")).toBeVisible()
    expect(screen.getByRole("button", { name: "发送邀请邮件" })).toBeDisabled()
  })

  it.each([true, false])(
    "keeps one copyable link and reports email_sent=%s",
    async (emailSent) => {
      const user = userEvent.setup()
      const queryClient = invitationQueryClient(eligibleOverview)
      const rawToken = "A".repeat(43)
      const issuedInvitation = {
        id: invitationId,
        source: "member" as const,
        status: "available" as const,
        email_bound: true,
        created_at: "2026-08-17T12:00:00Z",
        expires_at: "2026-08-24T12:00:00Z",
      }
      const updatedOverview: InvitationOverview = {
        ...eligibleOverview,
        eligibility: {
          ...eligibleOverview.eligibility,
          used_invites: 1,
          remaining_invites: 4,
        },
        items: [issuedInvitation],
        total: 1,
      }
      const fetchMock = vi
        .fn()
        .mockResolvedValueOnce(
          jsonResponse(
            {
              invitation: issuedInvitation,
              token: rawToken,
              email_sent: emailSent,
            },
            201
          )
        )
        .mockResolvedValueOnce(jsonResponse(updatedOverview))
      vi.stubGlobal("fetch", fetchMock)

      renderPage(queryClient)
      await user.type(
        await screen.findByLabelText("被邀请人邮箱"),
        "Friend@Example.com"
      )
      await user.click(screen.getByRole("button", { name: "发送邀请邮件" }))

      expect(
        await screen.findByRole("heading", { name: "邀请码已生成" })
      ).toBeVisible()
      expect(screen.getByDisplayValue(rawToken)).toBeVisible()
      expect(
        screen.getByDisplayValue(
          `${window.location.origin}/register#invite=${rawToken}`
        )
      ).toBeVisible()
      expect(
        screen.getByText(
          emailSent ? "邀请邮件已提交发送" : "未能确认邀请邮件已发送"
        )
      ).toBeVisible()
      if (!emailSent) {
        expect(screen.getByText(/无需重新生成/)).toBeVisible()
      }
      expect(
        fetchMock.mock.calls.filter(([request]) => request.method === "POST")
      ).toHaveLength(1)
      expect(
        screen.getByText(
          "邀请链接和凭证只显示这一次。关闭后可在邀请记录中重新发送邮件。"
        )
      ).toBeVisible()
      const request = fetchMock.mock.calls[0]?.[0] as Request
      expect(request.url).toContain("/api/v1/me/invitations")
      expect(request.method).toBe("POST")
      expect(request.headers.get("X-CSRF-Token")).toBe("c".repeat(43))
      await expect(request.clone().json()).resolves.toEqual({
        email: "friend@example.com",
      })
      expect(screen.getByText("friend@example.com")).toBeVisible()
    }
  )

  it.each([true, false])(
    "resends one email without another slot or a new token (email_sent=%s)",
    async (sent) => {
      const user = userEvent.setup()
      const queryClient = invitationQueryClient(resendOverview, true)
      const fetchMock = vi.fn().mockResolvedValueOnce(
        jsonResponse({
          invitation: {
            ...readyInvitation,
            resend_after: new Date(Date.now() + 120_000).toISOString(),
          },
          email_sent: sent,
        })
      )
      vi.stubGlobal("fetch", fetchMock)
      renderPage(queryClient)

      expect(
        screen.getByRole("button", { name: "发送邀请邮件" })
      ).toBeDisabled()
      await user.dblClick(screen.getByRole("button", { name: "重新发送邮件" }))

      expect(fetchMock).toHaveBeenCalledTimes(1)
      expect(
        await screen.findByText(sent ? /请提醒对方查收/ : /原链接仍有效/)
      ).toBeVisible()
      expect(screen.getByRole("button", { name: /秒后可重发/ })).toBeDisabled()
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument()
      const request = fetchMock.mock.calls[0][0] as Request
      expect(request.method).toBe("POST")
      expect(request.url).toContain(
        `/api/v1/me/invitations/${invitationId}/resend`
      )
      expect(request.headers.get("X-CSRF-Token")).toBe("c".repeat(43))
      await expect(request.clone().json()).resolves.toEqual({})
    }
  )

  const originalToken = "aB_0-".repeat(8) + "xyZ"
  const historicalOverview: InvitationOverview = {
    ...resendOverview,
    items: [{ ...readyInvitation, resend_ready: false }],
  }

  it.each([
    originalToken,
    `${window.location.origin}/register#invite=${originalToken}`,
    `${window.location.origin}/register?invite=${originalToken}`,
    `/register#invite=${originalToken}`,
    `/register?invite=${originalToken}`,
  ])(
    "verifies a historical invitation with the original email and %s",
    async (original) => {
      const user = userEvent.setup()
      const queryClient = invitationQueryClient(historicalOverview)
      const fetchMock = vi
        .fn()
        .mockResolvedValueOnce(
          jsonResponse({ invitation: readyInvitation, email_sent: true })
        )
      vi.stubGlobal("fetch", fetchMock)
      renderPage(queryClient)
      await user.click(screen.getByRole("button", { name: "重新发送邮件" }))
      const dialog = within(await screen.findByRole("dialog"))
      expect(dialog.getByText(/原链接继续有效.*不另扣名额/)).toBeVisible()
      const confirm = dialog.getByRole("button", { name: "核验并重发" })
      const email = dialog.getByLabelText("原被邀请人邮箱")
      const token = dialog.getByLabelText("原邀请码或注册链接")
      expect(email).toHaveAttribute("autocomplete", "off")
      expect(token).toHaveAttribute("autocomplete", "off")
      expect(confirm).toBeDisabled()
      await user.click(token)
      await user.paste(original)
      expect(confirm).toBeDisabled()
      await user.type(email, "Friend@Example.com")
      expect(fetchMock).not.toHaveBeenCalled()
      await user.click(confirm)
      expect(await screen.findByText(/请提醒对方查收/)).toBeVisible()
      expect(screen.queryByRole("dialog")).toBeNull()
      expect(screen.queryByDisplayValue(originalToken)).toBeNull()
      expect(fetchMock).toHaveBeenCalledTimes(1)
      const request = fetchMock.mock.calls[0][0] as Request
      expect(request.url).toContain(
        `/api/v1/me/invitations/${invitationId}/resend`
      )
      await expect(request.clone().json()).resolves.toEqual({
        email: "friend@example.com",
        token: originalToken,
      })
      const cache = queryClient.getQueryData(invitationKeys.page(userId, 20, 0))
      expect(JSON.stringify(cache)).not.toContain(originalToken)
      expect(JSON.stringify(cache)).not.toContain("friend@example.com")
    }
  )

  it("rejects foreign, ambiguous and malformed links without fetching or navigating", async () => {
    const user = userEvent.setup()
    const fetchMock = vi.fn()
    vi.stubGlobal("fetch", fetchMock)
    const originalLocation = window.location.href
    renderPage(invitationQueryClient(historicalOverview))
    await user.click(screen.getByRole("button", { name: "重新发送邮件" }))
    const dialog = within(await screen.findByRole("dialog"))
    const confirm = dialog.getByRole("button", { name: "核验并重发" })
    await user.type(
      dialog.getByLabelText("原被邀请人邮箱"),
      "friend@example.com"
    )
    expect(confirm).toBeDisabled()
    const input = dialog.getByLabelText("原邀请码或注册链接")
    for (const invalid of [
      originalToken.slice(1),
      "a".repeat(64),
      `https://other.example/register#invite=${originalToken}`,
      `//other.example/register?invite=${originalToken}`,
      `/login#invite=${originalToken}`,
      `/register?invite=${originalToken}#invite=${originalToken}`,
      `/register#invite=${originalToken}&invite=${originalToken}`,
    ]) {
      await user.clear(input)
      await user.click(input)
      await user.paste(invalid)
      expect(confirm).toBeDisabled()
      expect(input).toHaveAttribute("aria-invalid", "true")
      await user.keyboard("{Enter}")
    }
    expect(window.location.href).toBe(originalLocation)
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it("blocks mismatched verification without revealing which input failed", async () => {
    const user = userEvent.setup()
    const fetchMock = vi.fn().mockResolvedValueOnce(
      jsonResponse(
        {
          status: 409,
          code: "invitation_resend_mismatch",
          title: "验证未通过",
          detail: "邮箱不匹配",
        },
        409
      )
    )
    vi.stubGlobal("fetch", fetchMock)
    renderPage(invitationQueryClient(historicalOverview))
    await user.click(screen.getByRole("button", { name: "重新发送邮件" }))
    const dialog = within(await screen.findByRole("dialog"))
    const confirm = dialog.getByRole("button", { name: "核验并重发" })
    await user.type(
      dialog.getByLabelText("原被邀请人邮箱"),
      "friend@example.com"
    )
    await user.click(dialog.getByLabelText("原邀请码或注册链接"))
    await user.paste(originalToken)
    await user.click(confirm)
    expect(await dialog.findByText(/核验失败，邮件未发送/)).toBeVisible()
    expect(dialog.queryByText(/邮箱不匹配/)).toBeNull()
    expect(confirm).toBeDisabled()
    await user.keyboard("{Enter}")
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await user.click(dialog.getByRole("button", { name: "取消" }))
    expect(screen.queryByDisplayValue(originalToken)).toBeNull()
  })

  it("keeps revocation available for legacy and unbound invitations without allowing resend", () => {
    const queryClient = invitationQueryClient(
      {
        ...resendOverview,
        items: [
          { ...readyInvitation, source: "legacy_import" },
          { ...readyInvitation, id: "unbound", email_bound: false },
          { ...readyInvitation, id: "used", status: "used" },
          { ...readyInvitation, id: "claimed", status: "claimed" },
          { ...readyInvitation, id: "revoked", status: "revoked" },
          { ...readyInvitation, id: "expired", status: "expired" },
        ],
      },
      true
    )
    renderPage(queryClient)
    expect(screen.queryByRole("button", { name: "重新发送邮件" })).toBeNull()
    expect(
      screen.getAllByRole("button", { name: "撤销并返还名额" })
    ).toHaveLength(2)
  })

  it("enables resend automatically when the server cooldown ends", () => {
    vi.useFakeTimers()
    try {
      const queryClient = invitationQueryClient({
        ...resendOverview,
        items: [
          {
            ...readyInvitation,
            resend_after: new Date(Date.now() + 120_000).toISOString(),
          },
        ],
      })
      renderPage(queryClient)
      expect(
        screen.getByRole("button", { name: /120 秒后可重发/ })
      ).toBeDisabled()
      act(() => {
        vi.advanceTimersByTime(120_000)
      })
      expect(screen.getByRole("button", { name: "重新发送邮件" })).toBeEnabled()
    } finally {
      vi.useRealTimers()
    }
  })

  it("refreshes stale invitation state on a resend conflict without retrying", async () => {
    const user = userEvent.setup()
    const queryClient = invitationQueryClient(resendOverview)
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        jsonResponse(
          {
            status: 409,
            code: "invitation_resend_changed",
            title: "邀请已经失效",
          },
          409
        )
      )
      .mockResolvedValueOnce(
        jsonResponse({
          ...resendOverview,
          items: [{ ...readyInvitation, status: "used" }],
        })
      )
    vi.stubGlobal("fetch", fetchMock)
    renderPage(queryClient)
    await user.click(screen.getByRole("button", { name: "重新发送邮件" }))
    expect(await screen.findByText("邀请已经失效")).toBeVisible()
    expect(await screen.findByText("已使用")).toBeVisible()
    expect(screen.queryByRole("button", { name: "重新发送邮件" })).toBeNull()
    expect(fetchMock.mock.calls.map(([request]) => request.method)).toEqual([
      "POST",
      "GET",
    ])
  })

  it("shows migrated invitation relationships without crediting legacy rewards again", async () => {
    const user = userEvent.setup()
    const queryClient = invitationQueryClient({
      ...eligibleOverview,
      network: {
        direct_count: 1,
        total_descendants: 2,
        direct_members: [
          {
            numeric_id: 1024,
            username: "legacy-member",
            display_name: "旧站成员",
            source: "legacy_import",
            established_at: "2026-06-01T08:00:00Z",
            last_active_at: "2026-09-04T05:30:00Z",
            latest_reward_window: "2026-09-04T05:00:00Z",
            current_seeding_count: 3,
            online_seeding_count: 61,
            seeding_bytes: "2199023255552",
            current_seeding_reward: "125",
            current_contribution_milli: "12500",
            harem_eligible: true,
          },
        ],
        ancestor_members: [],
        harem_reward: {
          amount: "12345",
          source_rows: 88,
          last_rewarded_at: "2026-08-20T08:00:00Z",
        },
        invitation_reward: {
          amount: "5000",
          source_rows: 1,
          last_rewarded_at: "2026-06-01T08:00:00Z",
        },
        live_harem_reward: {
          policy: {
            revision: "harem-rousi-v1",
            enabled: true,
            reward_bps: 1000,
            depth: 1,
            minimum_seed_count: 1,
            hourly_cap: "100",
            activity_days: 30,
            settlement_hours: 6,
            effective_from: "2026-08-21T05:00:00Z",
          },
          current_hourly_estimate_milli: "12500",
          awarded_amount: "321",
          settlement_count: 8,
          last_settled_at: "2026-09-04T05:00:00Z",
        },
      },
    })

    renderPage(queryClient)

    await user.click(await screen.findByRole("tab", { name: "后宫" }))
    expect(await screen.findByText("后宫奖励")).toBeVisible()
    expect(screen.getByText("后宫加成正在运行")).toBeVisible()
    expect(
      within(screen.getByRole("table")).getByText("12.5", { exact: true })
    ).toBeVisible()
    expect(screen.getByText("正在贡献")).toBeVisible()
    expect(screen.getByRole("cell", { name: "61" })).toBeVisible()
    expect(screen.getByRole("cell", { name: "2 TB" })).toBeVisible()
    expect(
      screen.getByRole("columnheader", { name: "有效种子数" })
    ).toBeVisible()
    expect(screen.getByText("12,345 魔力值")).toBeVisible()
    expect(screen.getByText("旧站成员")).toBeVisible()
    expect(screen.getByText("Rousi 继承")).toBeVisible()
    expect(screen.getByText("旧站奖励已计入期初魔力值")).toBeVisible()
  })

  it("lets the issuer revoke an unused invitation and refund its slot", async () => {
    const user = userEvent.setup()
    const availableInvitation = {
      id: invitationId,
      source: "member" as const,
      status: "available" as const,
      email_bound: true,
      created_at: "2026-08-27T12:00:00Z",
      expires_at: "2026-09-03T12:00:00Z",
    }
    const overview = {
      ...eligibleOverview,
      items: [availableInvitation],
      total: 1,
    }
    const queryClient = invitationQueryClient(overview, true)
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        jsonResponse({ ...availableInvitation, status: "revoked" })
      )
      .mockResolvedValueOnce(
        jsonResponse({
          ...overview,
          eligibility: {
            ...overview.eligibility,
            remaining_invites: overview.eligibility.remaining_invites + 1,
          },
          items: [{ ...availableInvitation, status: "revoked" }],
        })
      )
    vi.stubGlobal("fetch", fetchMock)

    renderPage(queryClient)
    await user.click(
      await screen.findByRole("button", { name: "撤销并返还名额" })
    )
    expect(
      screen.getByRole("heading", { name: "撤销这个邀请码？" })
    ).toBeVisible()
    await user.click(screen.getByRole("button", { name: "确认撤销" }))

    const request = fetchMock.mock.calls[0]?.[0] as Request
    expect(request.method).toBe("POST")
    expect(request.url).toContain(
      `/api/v1/me/invitations/${invitationId}/revocation`
    )
    expect(request.headers.get("X-CSRF-Token")).toBe("c".repeat(43))
  })
})

function renderPage(queryClient: QueryClient) {
  render(
    <MemoryRouter initialEntries={["/account/invitations"]}>
      <QueryClientProvider client={queryClient}>
        <InvitationsPage />
      </QueryClientProvider>
    </MemoryRouter>
  )
}

function invitationQueryClient(
  overview: InvitationOverview,
  canRevoke = false
) {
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
    expires_at: "2026-09-17T12:00:00Z",
    csrf_token: "c".repeat(43),
  })
  queryClient.setQueryData(capabilityKeys.current(userId), {
    policy_version: "2026-08-17",
    items: [
      {
        action: "invitation.read.self",
        description: "查看自己的邀请记录",
        scope: { type: "site", id: "peergo" },
        expires_at: "2026-09-17T12:00:00Z",
      },
      ...(canRevoke
        ? [
            {
              action: "invitation.revoke.self" as const,
              description: "撤回自己签发且尚未领取的邀请码",
              scope: { type: "site" as const, id: "peergo" },
              expires_at: "2026-09-17T12:00:00Z",
            },
          ]
        : []),
    ],
  })
  queryClient.setQueryData(invitationKeys.page(userId, 20, 0), overview)
  return queryClient
}

const disabledOverview: InvitationOverview = {
  eligibility: {
    enabled: false,
    eligible: false,
    blocker: "disabled",
    temporary_invites: 0,
    invite_valid_days: 7,
    max_invites_per_member: 5,
    used_invites: 0,
    remaining_invites: 5,
    minimum_account_age_days: 30,
    current_account_age_days: 365,
    minimum_level: 1,
    current_level: 1,
    email_verified: true,
  },
  items: [],
  network: {
    direct_members: [],
    ancestor_members: [],
    direct_count: 0,
    total_descendants: 0,
    harem_reward: { amount: "0", source_rows: 0 },
    invitation_reward: { amount: "0", source_rows: 0 },
    live_harem_reward: {
      policy: {
        revision: "harem-rousi-v1",
        enabled: true,
        reward_bps: 1000,
        depth: 1,
        minimum_seed_count: 1,
        hourly_cap: "100",
        activity_days: 30,
        settlement_hours: 6,
        effective_from: "2026-08-21T05:00:00Z",
      },
      current_hourly_estimate_milli: "0",
      awarded_amount: "0",
      settlement_count: 0,
    },
  },
  total: 0,
  limit: 20,
  offset: 0,
  observed_at: "2026-08-17T12:00:00Z",
}

const eligibleOverview: InvitationOverview = {
  ...disabledOverview,
  eligibility: {
    ...disabledOverview.eligibility,
    enabled: true,
    eligible: true,
    blocker: "none",
  },
}

const readyInvitation: MemberInvitation = {
  id: invitationId,
  source: "member",
  status: "available",
  email_bound: true,
  resend_ready: true,
  created_at: "2027-01-01T12:00:00Z",
  expires_at: "2027-01-08T12:00:00Z",
}

const resendOverview: InvitationOverview = {
  ...eligibleOverview,
  eligibility: {
    ...eligibleOverview.eligibility,
    eligible: false,
    remaining_invites: 0,
    blocker: "quota_exhausted",
  },
  items: [readyInvitation],
  total: 1,
}

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  })
}
