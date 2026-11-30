import { CircleAlertIcon } from "lucide-react"
import { Link } from "react-router"

import type { components } from "~/generated/api"

const reasonLabels = {
  title: "标题相近",
  release_group: "制作组相同",
  screenshot: "截图相同",
  size: "体积相同",
  resolution: "分辨率相同",
}

export function SimilarTorrentReleases({
  items,
}: {
  items?: components["schemas"]["SimilarTorrentReviewRelease"][]
}) {
  if (!items?.length) return null
  return (
    <div className="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-sm">
      <p className="flex items-center gap-1.5 font-medium text-amber-800 dark:text-amber-300">
        <CircleAlertIcon className="size-4" />
        疑似重复种子
      </p>
      <ul className="mt-1 grid gap-1">
        {items.map((item) => (
          <li key={item.id} className="flex flex-wrap items-baseline gap-x-2">
            <Link
              className="break-all text-link"
              to={`/torrents/${item.id}`}
              target="_blank"
              rel="noopener"
            >
              {item.title}
            </Link>
            <span className="text-xs text-muted-foreground">
              {item.reasons.map((reason) => reasonLabels[reason]).join("、")}
            </span>
          </li>
        ))}
      </ul>
    </div>
  )
}
