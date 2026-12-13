import { Popover } from "@base-ui/react/popover"

import { MedalArtwork } from "~/features/economy/components/medal-artwork"
import type { components } from "~/generated/api"

export function SocialMedal({
  medal,
}: {
  medal: components["schemas"]["SocialAuthorMedal"]
}) {
  return (
    <Popover.Root>
      <Popover.Trigger
        openOnHover
        delay={150}
        closeDelay={100}
        aria-label={`查看勋章 ${medal.name}`}
        className="pointer-events-auto flex size-6 shrink-0 items-center justify-center rounded-md hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
      >
        <MedalArtwork
          name={medal.name}
          image={medal.image_path}
          className="size-4"
        />
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Positioner sideOffset={6} className="z-50">
          <Popover.Popup className="flex w-56 flex-col items-center gap-2 rounded-xl border bg-popover p-4 text-center text-popover-foreground shadow-dialog outline-none">
            <MedalArtwork
              name={medal.name}
              image={medal.image_path}
              className="size-40"
            />
            <Popover.Title className="text-sm leading-snug font-medium break-words">
              {medal.name}
            </Popover.Title>
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  )
}
