import { Badge } from "@/components/ui/badge"
import { Card, CardContent, CardHeader } from "@/components/ui/card"
import { formatTime } from "@/lib/format"
import type { AdminMessageItem } from "@/lib/types"

export function GroupMessageCard({
  message,
}: {
  message: AdminMessageItem
}) {
  const recalled = Boolean(message.recalled_at)
  return (
    <Card size="sm">
      <CardHeader className="gap-1.5">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="outline" className="font-mono">
            #{message.seq}
          </Badge>
          <Badge variant="secondary">
            发送者 {String(message.sender_id)}
          </Badge>
          <Badge variant="outline">{message.type || "unknown"}</Badge>
          {recalled ? <Badge variant="destructive">已撤回</Badge> : null}
          <span className="ml-auto text-xs text-muted-foreground">
            {formatTime(message.created_at)}
          </span>
        </div>
      </CardHeader>
      <CardContent className="flex flex-col gap-1.5">
        <p className="break-words whitespace-pre-wrap">
          {recalled ? "[此消息已被撤回]" : message.content || "-"}
        </p>
        {message.media_url ? (
          <div className="text-xs break-all text-muted-foreground">
            媒体地址：
            <span className="font-mono">{message.media_url}</span>
          </div>
        ) : null}
      </CardContent>
    </Card>
  )
}
