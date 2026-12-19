import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, describe, expect, it, vi } from "vitest"

import type { SocialPost } from "~/features/social/api/posts.queries"
import { SocialPostCard } from "~/features/social/components/social-post-card"
import { staffSessionKeys } from "~/features/staff/api/staff-session.mutations"

describe("SocialPostCard", () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it("lets a signed-in member report another member's post", async () => {
    const user = userEvent.setup()
    const post = reportablePost()
    const fetchMock = vi.fn(async (request: Request) =>
      request.url.endsWith(`/api/v1/social/posts/${post.id}/reports`)
        ? new Response(
            JSON.stringify({
              id: "0198f20a-6da8-7e51-9c64-444444444444",
              post_id: post.id,
              reason_code: "spam",
              created_at: "2026-11-12T08:00:00Z",
            }),
            { status: 201, headers: { "Content-Type": "application/json" } }
          )
        : new Response(null, { status: 204 })
    )
    vi.stubGlobal("fetch", fetchMock)

    renderSignedInCard(post, "0198f20a-6da8-7e51-9c64-333333333333")
    await user.click(screen.getByRole("button", { name: "更多互动" }))
    await user.click(await screen.findByRole("menuitem", { name: "举报动态" }))
    await user.click(
      within(await screen.findByRole("dialog")).getByRole("button", {
        name: "提交举报",
      })
    )

    expect(await screen.findByText("举报已提交")).toBeVisible()
    const request = fetchMock.mock.calls
      .map(([call]) => call)
      .find((call) => call.url.endsWith("/reports"))
    expect(request?.method).toBe("POST")
    expect(request?.headers.get("X-CSRF-Token")).toBe("w".repeat(43))
    expect(request?.headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/)
    expect(await request?.clone().json()).toEqual({ reason_code: "spam" })
  })

  it("keeps the report entry away from the post author", () => {
    const post = reportablePost()
    renderSignedInCard(post, post.author.id)

    expect(
      screen.queryByRole("button", { name: "更多互动" })
    ).not.toBeInTheDocument()
  })

  it("collapses long Unicode content at the PtYes-compatible boundary", async () => {
    const user = userEvent.setup()
    const content = `${"中".repeat(299)}😀结尾`

    render(
      <MemoryRouter>
        <QueryClientProvider client={new QueryClient()}>
          <SocialPostCard
            post={{
              id: "0198f20a-6da8-7e51-9c64-222222222222",
              author: {
                id: "0198f20a-6da8-7e51-9c64-111111111111",
                username: "demo",
                display_name: "演示用户",
                followed_by_me: false,
                online: true,
                vip: true,
                administrator: true,
                medals: [
                  {
                    id: 7,
                    name: "首批成员",
                    image_path: "/uploads/medals/founding.webp",
                  },
                  { id: 8, name: "转种组", image_path: null },
                ],
              },
              board: {
                id: "general",
                name: "生活茶馆",
                description: "",
                icon: "coffee",
                tone: "coral",
                display_order: 10,
                enabled: true,
                allow_member_posts: true,
                post_count: 1,
                version: 1,
              },
              content,
              version: 1,
              comment_count: 0,
              like_count: 0,
              repost_count: 0,
              liked_by_me: false,
              reposted_by_me: false,
              pinned: false,
              featured: false,
              hidden: false,
              topics: [],
              media: [],
              created_at: "2026-08-13T06:00:00Z",
              updated_at: "2026-08-13T06:00:00Z",
            }}
          />
        </QueryClientProvider>
      </MemoryRouter>
    )

    const metadata = screen
      .getByText("生活茶馆")
      .closest('[data-slot="social-post-metadata"]')
    expect(metadata).toContainElement(
      screen.getByRole("link", { name: "演示用户" })
    )
    expect(screen.getByRole("link", { name: "演示用户" })).toHaveClass(
      "bg-gradient-to-r"
    )
    expect(screen.getByText("管理员")).toBeVisible()
    expect(screen.getByText("VIP")).toBeVisible()
    expect(screen.getByRole("img", { name: "首批成员" })).toHaveAttribute(
      "src",
      "/uploads/medals/founding.webp"
    )
    expect(screen.getByRole("img", { name: "转种组" })).toBeVisible()
    await user.hover(screen.getByRole("button", { name: "查看勋章 首批成员" }))
    const medalPreview = await screen.findByRole("dialog", { name: "首批成员" })
    expect(
      within(medalPreview).getByRole("img", { name: "首批成员" })
    ).toHaveClass("size-40")
    await user.keyboard("{Escape}")
    expect(screen.getByLabelText("演示用户在线")).toBeVisible()
    expect(metadata?.querySelector("[title]")).toBeInTheDocument()
    const paragraph = screen
      .getByRole("button", { name: "展开全文" })
      .closest("p")
    expect(paragraph).toHaveTextContent(`${"中".repeat(299)}😀...展开全文`)
    expect(paragraph).not.toHaveTextContent("结尾")

    await user.click(screen.getByRole("button", { name: "展开全文" }))

    expect(paragraph).toHaveTextContent(`${"中".repeat(299)}😀结尾收起`)
    expect(screen.getByRole("button", { name: "收起" })).toBeVisible()
  })

  it("opens post media in a gallery and navigates without leaving the post", async () => {
    const user = userEvent.setup()
    const post = reportablePost()
    renderSignedInCard(
      {
        ...post,
        content: '欢迎 @Sky-Blue 和 @["旧站 用户"]，邮件 test@another.test。',
        media: [
          {
            id: post.id,
            url: "/media/1.webp",
            content_type: "image/webp",
            width: 800,
            height: 600,
          },
          {
            id: post.author.id,
            url: "/media/2.webp",
            content_type: "image/webp",
            width: 900,
            height: 600,
          },
        ],
      },
      post.author.id
    )
    expect(screen.getByRole("link", { name: "@Sky-Blue" })).toHaveAttribute(
      "href",
      "/user/Sky-Blue"
    )
    expect(screen.getByRole("link", { name: "@旧站 用户" })).toHaveAttribute(
      "href",
      `/user/${encodeURIComponent("旧站 用户")}`
    )
    expect(
      screen.queryByRole("link", { name: "@another" })
    ).not.toBeInTheDocument()
    const thumbnail = screen.getByRole("button", { name: "查看动态图片 1" })
    await user.click(thumbnail)
    const gallery = await screen.findByRole("dialog", { name: "动态图片预览" })
    expect(within(gallery).getByAltText("动态图片 1 大图")).toHaveAttribute(
      "src",
      "/media/1.webp"
    )
    await user.click(
      within(gallery).getByRole("button", { name: "下一张图片" })
    )
    expect(within(gallery).getByAltText("动态图片 2 大图")).toHaveAttribute(
      "src",
      "/media/2.webp"
    )
    await user.keyboard("{ArrowLeft}")
    expect(within(gallery).getByText("1 / 2")).toBeVisible()
    await user.keyboard("{Escape}")
    expect(
      screen.queryByRole("dialog", { name: "动态图片预览" })
    ).not.toBeInTheDocument()
    expect(thumbnail).toHaveFocus()
  })

  it("renders a PtYes-style card for a real shared torrent association", () => {
    const torrentId = 42

    render(
      <MemoryRouter>
        <QueryClientProvider client={new QueryClient()}>
          <SocialPostCard
            post={{
              id: "0198f20a-6da8-7e51-9c64-222222222222",
              author: {
                id: "0198f20a-6da8-7e51-9c64-111111111111",
                username: "demo",
                display_name: "演示用户",
                followed_by_me: false,
                online: false,
                vip: false,
                administrator: false,
                medals: [],
              },
              board: {
                id: "resources",
                name: "资源交流",
                description: "",
                icon: "folder-open",
                tone: "green",
                display_order: 20,
                enabled: true,
                allow_member_posts: true,
                post_count: 1,
                version: 1,
              },
              content: `值得收藏\n\n分享种子：演示资源\n\n/torrents/${torrentId}`,
              version: 1,
              comment_count: 0,
              like_count: 0,
              repost_count: 0,
              liked_by_me: false,
              reposted_by_me: false,
              pinned: false,
              featured: false,
              hidden: false,
              topics: [],
              media: [],
              torrent: {
                id: torrentId,
                available: true,
                title: "演示资源",
                subtitle: "完整演示副标题",
                size_bytes: 1024,
                cover_available: true,
              },
              created_at: "2026-08-13T06:00:00Z",
              updated_at: "2026-08-13T06:00:00Z",
            }}
          />
        </QueryClientProvider>
      </MemoryRouter>
    )

    expect(screen.getByText("值得收藏")).toBeVisible()
    expect(screen.queryByText(/分享种子：/)).not.toBeInTheDocument()
    expect(screen.getByRole("link", { name: /演示资源/ })).toHaveAttribute(
      "href",
      `/torrents/${torrentId}`
    )
    expect(screen.getByText("完整演示副标题")).toBeVisible()
    expect(
      screen.getByRole("img", { name: "演示资源封面" }).getAttribute("src")
    ).toContain(`/api/v1/torrents/${torrentId}/screenshots/0?play=true`)
    expect(screen.getByText("1 KB")).toBeVisible()
    expect(screen.getByRole("button", { name: "点赞" })).toHaveClass("border-0")
    expect(screen.getByRole("button", { name: "评论" })).toHaveClass("border-0")
  })

  it("shows internally consistent poll totals and rounded percentages", () => {
    render(
      <MemoryRouter>
        <QueryClientProvider client={new QueryClient()}>
          <SocialPostCard
            post={{
              id: "0198f20a-6da8-7e51-9c64-222222222222",
              author: {
                id: "0198f20a-6da8-7e51-9c64-111111111111",
                username: "demo",
                display_name: "演示用户",
                followed_by_me: false,
                online: false,
                vip: false,
                administrator: false,
                medals: [],
              },
              board: {
                id: "general",
                name: "生活茶馆",
                description: "",
                icon: "coffee",
                tone: "coral",
                display_order: 10,
                enabled: true,
                allow_member_posts: true,
                post_count: 1,
                version: 1,
              },
              content: "选一个选项",
              version: 1,
              comment_count: 0,
              like_count: 0,
              repost_count: 0,
              liked_by_me: false,
              reposted_by_me: false,
              pinned: false,
              featured: false,
              hidden: false,
              topics: [],
              media: [],
              poll: {
                question: "测试投票",
                options: [
                  { id: "option-a", label: "选项 A", vote_count: 1 },
                  { id: "option-b", label: "选项 B", vote_count: 1 },
                  { id: "option-c", label: "选项 C", vote_count: 1 },
                ],
                // A stale or inconsistent aggregate must not corrupt the UI.
                total_votes: 99,
                closed: false,
              },
              created_at: "2026-08-13T06:00:00Z",
              updated_at: "2026-08-13T06:00:00Z",
            }}
          />
        </QueryClientProvider>
      </MemoryRouter>
    )

    expect(screen.getByText("3 人参与")).toBeVisible()
    expect(
      screen.getByRole("button", { name: /选项 A.*1 票.*34%/ })
    ).toBeVisible()
    expect(
      screen.getByRole("button", { name: /选项 B.*1 票.*33%/ })
    ).toBeVisible()
    expect(screen.queryByText("99 人参与")).not.toBeInTheDocument()
  })

  it("lets the red packet sender claim one share like PtYes", () => {
    const authorId = "0198f20a-6da8-7e51-9c64-111111111111"
    const queryClient = new QueryClient()
    queryClient.setQueryData(staffSessionKeys.current(), null)

    render(
      <MemoryRouter>
        <QueryClientProvider client={queryClient}>
          <SocialPostCard
            currentUserId={authorId}
            csrfToken="csrf-token"
            post={{
              id: "0198f20a-6da8-7e51-9c64-222222222222",
              author: {
                id: authorId,
                username: "sender",
                display_name: "红包发送者",
                followed_by_me: false,
                online: true,
                vip: false,
                administrator: false,
                medals: [],
              },
              board: {
                id: "general",
                name: "生活茶馆",
                description: "",
                icon: "coffee",
                tone: "coral",
                display_order: 10,
                enabled: true,
                allow_member_posts: true,
                post_count: 1,
                version: 1,
              },
              content: "大家来领红包",
              version: 1,
              comment_count: 0,
              like_count: 0,
              repost_count: 0,
              liked_by_me: false,
              reposted_by_me: false,
              pinned: false,
              featured: false,
              hidden: false,
              topics: [],
              media: [],
              red_packet: {
                total_amount: 100,
                claim_count: 5,
                remaining_amount: 100,
                remaining_claims: 5,
                claimed_by_me: false,
              },
              created_at: "2026-08-23T06:00:00Z",
              updated_at: "2026-08-23T06:00:00Z",
            }}
          />
        </QueryClientProvider>
      </MemoryRouter>
    )

    expect(screen.getByText("红包发送者 的红包")).toBeVisible()
    expect(screen.getByText("恭喜发财，大吉大利")).toBeVisible()
    expect(screen.getByText("0/5 已领取 · 剩余 100")).toBeVisible()
    expect(screen.getByRole("button", { name: "拆红包" })).toBeEnabled()
  })

  it("shows quick pin and delete actions to a social moderator", async () => {
    const user = userEvent.setup()
    const administratorId = "0198f20a-6da8-7e51-9c64-333333333333"
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    })
    const administrator = {
      id: administratorId,
      username: "admin",
      display_name: "管理员",
      email_verified: true,
    }
    queryClient.setQueryData(staffSessionKeys.current(), {
      user: administrator,
      expires_at: "2026-08-24T00:00:00Z",
      authentication_method: "account_session",
      authenticated_at: "2026-08-23T06:00:00Z",
      csrf_token: "s".repeat(43),
    })
    queryClient.setQueryData(staffSessionKeys.capabilities(administratorId), {
      policy_version: "policy-2026-08-23",
      items: [
        {
          action: "social.post.moderate",
          description: "管理动态",
          scope: { type: "site", id: "peergo" },
          expires_at: "2026-08-24T00:00:00Z",
        },
      ],
    })

    render(
      <MemoryRouter>
        <QueryClientProvider client={queryClient}>
          <SocialPostCard
            currentUserId={administratorId}
            csrfToken={"w".repeat(43)}
            post={{
              id: "0198f20a-6da8-7e51-9c64-222222222222",
              author: {
                id: "0198f20a-6da8-7e51-9c64-111111111111",
                username: "member",
                display_name: "普通成员",
                followed_by_me: false,
                online: false,
                vip: false,
                administrator: false,
                medals: [],
              },
              board: {
                id: "general",
                name: "生活茶馆",
                description: "",
                icon: "coffee",
                tone: "coral",
                display_order: 10,
                enabled: true,
                allow_member_posts: true,
                post_count: 1,
                version: 1,
              },
              content: "需要管理员处理的动态",
              version: 3,
              comment_count: 0,
              like_count: 0,
              repost_count: 0,
              liked_by_me: false,
              reposted_by_me: false,
              pinned: false,
              featured: false,
              hidden: false,
              topics: [],
              media: [],
              created_at: "2026-08-23T06:00:00Z",
              updated_at: "2026-08-23T06:00:00Z",
            }}
          />
        </QueryClientProvider>
      </MemoryRouter>
    )

    await user.click(screen.getByRole("button", { name: "动态操作" }))

    expect(
      await screen.findByRole("menuitem", { name: "置顶动态" })
    ).toBeVisible()
    const deleteAction = screen.getByRole("menuitem", { name: "删除动态" })
    expect(deleteAction).toBeVisible()

    await user.click(deleteAction)

    expect(screen.getByRole("alertdialog")).toHaveTextContent(
      "删除后动态将立即从前台隐藏"
    )
  })
})

function renderSignedInCard(post: SocialPost, currentUserId: string) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  queryClient.setQueryData(staffSessionKeys.current(), null)
  render(
    <MemoryRouter>
      <QueryClientProvider client={queryClient}>
        <SocialPostCard
          post={post}
          currentUserId={currentUserId}
          csrfToken={"w".repeat(43)}
        />
      </QueryClientProvider>
    </MemoryRouter>
  )
}

function reportablePost(): SocialPost {
  return {
    id: "0198f20a-6da8-7e51-9c64-222222222222",
    author: {
      id: "0198f20a-6da8-7e51-9c64-111111111111",
      username: "member",
      display_name: "普通成员",
      followed_by_me: false,
      online: false,
      vip: false,
      administrator: false,
      medals: [],
    },
    board: {
      id: "general",
      name: "生活茶馆",
      description: "",
      icon: "coffee",
      tone: "coral",
      display_order: 10,
      enabled: true,
      allow_member_posts: true,
      post_count: 1,
      version: 1,
    },
    content: "可能需要举报的动态",
    version: 2,
    comment_count: 0,
    like_count: 0,
    repost_count: 0,
    liked_by_me: false,
    reposted_by_me: false,
    pinned: false,
    featured: false,
    hidden: false,
    topics: [],
    media: [],
    created_at: "2026-11-12T06:00:00Z",
    updated_at: "2026-11-12T06:00:00Z",
  }
}
