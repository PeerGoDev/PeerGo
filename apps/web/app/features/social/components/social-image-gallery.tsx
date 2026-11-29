import { useRef, useState } from "react"
import { ChevronLeftIcon, ChevronRightIcon, ImageOffIcon } from "lucide-react"

import { Button } from "~/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "~/components/ui/dialog"
import type { SocialPost } from "~/features/social/api/posts.queries"
import { cn } from "~/lib/utils"

export function SocialImageGallery({
  media,
}: {
  media: NonNullable<SocialPost["media"]>
}) {
  const [index, setIndex] = useState<number | null>(null)
  const [failedUrl, setFailedUrl] = useState<string>()
  const trigger = useRef<HTMLButtonElement>(null)
  const current = index === null ? undefined : media[index]
  const multiple = media.length > 1

  function move(direction: -1 | 1) {
    if (!multiple) return
    setIndex((previous) =>
      previous === null
        ? previous
        : (previous + direction + media.length) % media.length
    )
  }

  if (media.length === 0) return null
  return (
    <>
      <div
        className={cn(
          "mt-3 grid gap-2 overflow-hidden rounded-md",
          multiple ? "grid-cols-2" : "grid-cols-1"
        )}
      >
        {media.map((image, position) => (
          <button
            key={image.id}
            type="button"
            aria-label={`查看动态图片 ${position + 1}`}
            className="cursor-zoom-in overflow-hidden rounded-md bg-muted focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
            onClick={(event) => {
              trigger.current = event.currentTarget
              setFailedUrl(undefined)
              setIndex(position)
            }}
          >
            <img
              src={image.url}
              alt={`动态图片 ${position + 1}`}
              loading="lazy"
              className={cn(
                "w-full object-cover",
                multiple ? "aspect-video" : "max-h-[420px]"
              )}
            />
          </button>
        ))}
      </div>

      <Dialog
        open={Boolean(current)}
        onOpenChange={(open) => !open && setIndex(null)}
      >
        <DialogContent
          finalFocus={trigger}
          className="max-w-[calc(100%-1rem)] gap-3 border-white/15 bg-black px-3 pt-11 pb-3 text-white sm:max-w-[min(92vw,76rem)] sm:px-8 sm:pt-12 sm:pb-4 [&_[data-slot=dialog-close]]:text-white [&_[data-slot=dialog-close]]:hover:bg-white/15"
          onKeyDown={(event) => {
            if (
              !multiple ||
              (event.key !== "ArrowLeft" && event.key !== "ArrowRight")
            )
              return
            event.preventDefault()
            move(event.key === "ArrowLeft" ? -1 : 1)
          }}
        >
          <DialogTitle className="sr-only">动态图片预览</DialogTitle>
          {multiple ? (
            <DialogDescription className="sr-only">
              可使用左右方向键切换图片。
            </DialogDescription>
          ) : null}
          {current && index !== null ? (
            <>
              <div className="relative flex min-h-40 items-center justify-center">
                {failedUrl === current.url ? (
                  <p
                    role="status"
                    className="flex items-center gap-2 py-12 text-sm text-white/75"
                  >
                    <ImageOffIcon className="size-5" /> 图片无法加载
                  </p>
                ) : (
                  <img
                    key={current.id}
                    src={current.url}
                    alt={`动态图片 ${index + 1} 大图`}
                    className="max-h-[76dvh] max-w-full rounded-md object-contain"
                    onError={() => setFailedUrl(current.url)}
                  />
                )}
                {multiple ? (
                  <>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      aria-label="上一张图片"
                      className="absolute left-0 size-11 rounded-full bg-black/70 text-white hover:bg-black/90 hover:text-white"
                      onClick={() => move(-1)}
                    >
                      <ChevronLeftIcon />
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      aria-label="下一张图片"
                      className="absolute right-0 size-11 rounded-full bg-black/70 text-white hover:bg-black/90 hover:text-white"
                      onClick={() => move(1)}
                    >
                      <ChevronRightIcon />
                    </Button>
                  </>
                ) : null}
              </div>
              {multiple ? (
                <p
                  aria-live="polite"
                  className="text-center text-sm text-white/85 tabular-nums"
                >
                  {index + 1} / {media.length}
                </p>
              ) : null}
            </>
          ) : null}
        </DialogContent>
      </Dialog>
    </>
  )
}
