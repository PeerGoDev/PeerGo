import { Link } from "react-router"

export const mentionTokenPattern = String.raw`(?<![A-Za-z0-9_.+%/@-])@(?:\["(?:[^"\\\r\n]|\\.)*"\]|[A-Za-z0-9][A-Za-z0-9_-]{0,63}(?![A-Za-z0-9_-]))`
export const httpUrlTokenPattern = String.raw`https?://[^\s，。！？；、]+`

export function formatMentionToken(username: string) {
  return /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(username)
    ? `@${username}`
    : `@[${JSON.stringify(username)}]`
}

export function SocialMentionLink({ token }: { token: string }) {
  try {
    const username: string = token.startsWith("@[")
      ? JSON.parse(token.slice(2, -1))
      : token.slice(1)
    if (
      !username ||
      username.includes("\0") ||
      Array.from(username).length > 64
    ) {
      return token
    }
    return (
      <Link
        to={`/user/${encodeURIComponent(username)}`}
        className="text-link hover:underline"
      >
        @{username}
      </Link>
    )
  } catch {
    return token
  }
}

const commentParts = new RegExp(
  `(${httpUrlTokenPattern}|${mentionTokenPattern})`,
  "gi"
)

export function SocialCommentText({ content }: { content: string }) {
  return content
    .split(commentParts)
    .map((part, index) =>
      index % 2 === 1 && part.startsWith("@") ? (
        <SocialMentionLink key={index} token={part} />
      ) : (
        part
      )
    )
}
