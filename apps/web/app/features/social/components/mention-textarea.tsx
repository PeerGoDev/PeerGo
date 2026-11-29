import * as React from "react"
import { useQuery } from "@tanstack/react-query"

import { Textarea } from "~/components/ui/textarea"
import { formatMentionToken } from "~/features/social/components/social-mention-text"
import type { components } from "~/generated/api"
import { cn } from "~/lib/utils"
import { apiClient } from "~/shared/api/client"
import { ApiProblemError } from "~/shared/api/problem"

type Candidate = components["schemas"]["SocialMentionUser"]
type Lookup = { start: number; end: number; query: string }

export type MentionTextareaHandle = { startMention: () => void }

const tokenAtCaret = /(?<![A-Za-z0-9_.+%/@-])@([\p{L}\p{N}_-]{0,64})$/u
const tokenTail = /^[\p{L}\p{N}_-]*/u
const needsSpace = /[A-Za-z0-9_.+%/@-]$/

function lookupAt(value: string, caret: number): Lookup | null {
  const token = tokenAtCaret.exec(value.slice(0, caret))
  if (!token) return null
  return {
    start: token.index,
    end: caret + (tokenTail.exec(value.slice(caret))?.[0].length ?? 0),
    query: token[1],
  }
}

export function MentionTextarea({
  ref,
  value,
  onValueChange,
  currentUserId,
  disabled,
  maxLength,
  insertionLimit = maxLength,
  ...props
}: Omit<React.ComponentProps<typeof Textarea>, "ref" | "value" | "onChange"> & {
  ref?: React.Ref<MentionTextareaHandle>
  value: string
  onValueChange: (value: string) => void
  currentUserId?: string
  insertionLimit?: number
}) {
  const input = React.useRef<HTMLTextAreaElement>(null)
  const composing = React.useRef(false)
  const listId = React.useId()
  const [lookup, setLookup] = React.useState<Lookup | null>(null)
  const [query, setQuery] = React.useState("")
  const [activeIndex, setActiveIndex] = React.useState(0)
  const activeLookup = disabled ? null : lookup
  const searchText = activeLookup?.query ?? ""

  React.useEffect(() => {
    const timer = window.setTimeout(() => setQuery(searchText), 180)
    return () => window.clearTimeout(timer)
  }, [searchText])

  const matches = useQuery({
    queryKey: ["social-mention-users", currentUserId, query],
    enabled: Boolean(activeLookup && query && query === searchText),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await apiClient.GET(
        "/api/v1/social/mention-users",
        {
          params: { query: { q: query } },
          signal,
        }
      )
      if (!response.ok || !data)
        throw new ApiProblemError(response.status, error)
      return data.items
    },
    retry: false,
    staleTime: 30_000,
  })
  const items = searchText && searchText === query ? (matches.data ?? []) : []
  const selected = items[Math.min(activeIndex, items.length - 1)]

  function updateLookup(next: string, caret: number) {
    const nextLookup = lookupAt(next, caret)
    if (nextLookup?.query !== lookup?.query) setActiveIndex(0)
    setLookup(nextLookup)
  }

  function replaceRange(
    start: number,
    end: number,
    text: string,
    continueMention: boolean
  ) {
    const next = value.slice(0, start) + text + value.slice(end)
    if (
      insertionLimit !== undefined &&
      Array.from(next).length > insertionLimit
    )
      return
    const caret = start + text.length
    input.current?.focus()
    onValueChange(next)
    if (continueMention) updateLookup(next, caret)
    else setLookup(null)
    requestAnimationFrame(() => {
      input.current?.setSelectionRange(caret, caret)
    })
  }

  React.useImperativeHandle(ref, () => ({
    startMention() {
      const textarea = input.current
      if (!textarea || disabled) return
      const start = textarea.selectionStart
      const prefix = needsSpace.test(value.slice(0, start)) ? " " : ""
      replaceRange(start, textarea.selectionEnd, `${prefix}@`, true)
    },
  }))

  function selectUser(member: Candidate) {
    if (!activeLookup) return
    const space = /^\s/.test(value.slice(activeLookup.end)) ? "" : " "
    replaceRange(
      activeLookup.start,
      activeLookup.end,
      `${formatMentionToken(member.username)}${space}`,
      false
    )
  }

  return (
    <div className="min-w-0 flex-1">
      <Textarea
        {...props}
        ref={input}
        value={value}
        maxLength={maxLength}
        disabled={disabled}
        aria-autocomplete="list"
        aria-controls={activeLookup && items.length > 0 ? listId : undefined}
        aria-activedescendant={
          activeLookup && selected
            ? `${listId}-${selected.username}`
            : undefined
        }
        onChange={(event) => {
          onValueChange(event.target.value)
          if (!composing.current)
            updateLookup(event.target.value, event.target.selectionStart)
        }}
        onCompositionStart={() => {
          composing.current = true
        }}
        onCompositionEnd={(event) => {
          composing.current = false
          updateLookup(
            event.currentTarget.value,
            event.currentTarget.selectionStart
          )
        }}
        onSelect={(event) => {
          if (composing.current) return
          if (
            event.currentTarget.selectionStart ===
            event.currentTarget.selectionEnd
          ) {
            updateLookup(
              event.currentTarget.value,
              event.currentTarget.selectionStart
            )
          } else setLookup(null)
        }}
        onBlur={() => setLookup(null)}
        onKeyDown={(event) => {
          if (!activeLookup || event.nativeEvent.isComposing) return
          if (event.key === "Escape") {
            event.preventDefault()
            event.stopPropagation()
            setLookup(null)
          } else if (
            selected &&
            (event.key === "ArrowDown" || event.key === "ArrowUp")
          ) {
            event.preventDefault()
            const direction = event.key === "ArrowDown" ? 1 : -1
            setActiveIndex(
              (items.indexOf(selected) + direction + items.length) %
                items.length
            )
          } else if (selected && event.key === "Enter" && !event.shiftKey) {
            event.preventDefault()
            selectUser(selected)
          }
        }}
      />
      {activeLookup ? (
        <div className="mt-1 rounded-md border bg-popover p-1 text-sm text-popover-foreground shadow-sm">
          {items.length > 0 ? (
            <ul id={listId} role="listbox" aria-label="可提及的成员">
              {items.map((member) => (
                <li
                  key={member.username}
                  id={`${listId}-${member.username}`}
                  role="option"
                  aria-selected={selected?.username === member.username}
                  className={cn(
                    "flex cursor-pointer items-center gap-2 rounded px-2 py-1.5 hover:bg-accent",
                    selected?.username === member.username && "bg-accent"
                  )}
                  onMouseDown={(event) => event.preventDefault()}
                  onClick={() => selectUser(member)}
                >
                  <span className="truncate font-medium">
                    {member.display_name}
                  </span>
                  <span className="truncate text-xs text-muted-foreground">
                    @{member.username}
                  </span>
                </li>
              ))}
            </ul>
          ) : (
            <p
              role="status"
              className="px-2 py-1.5 text-xs text-muted-foreground"
            >
              {!searchText
                ? "输入用户名或昵称"
                : searchText !== query || matches.isPending
                  ? "正在查找成员…"
                  : matches.isError
                    ? "暂时无法查找成员"
                    : "没有匹配的成员"}
            </p>
          )}
        </div>
      ) : null}
    </div>
  )
}
