import * as React from "react"
import { MessageSquareIcon, SearchIcon, XIcon } from "lucide-react"
import type { ColumnDef } from "@tanstack/react-table"

import { useAdminAuth } from "@/components/auth-provider"
import { DataTable, DataTableColumnHeader } from "@/components/data-table"
import type { DataTableFeatures } from "@/components/data-table-features"
import { DataPagination } from "@/components/data-pagination"
import {
  EmptyState,
  ErrorState,
  LoadingTable,
} from "@/components/data-state"
import { PageHeader } from "@/components/page-header"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardHeader,
} from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { ScrollArea } from "@/components/ui/scroll-area"
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet"
import { Spinner } from "@/components/ui/spinner"
import { useAsyncData, usePagedQuery } from "@/hooks/use-async-data"
import { adminApi } from "@/lib/api"
import { formatNumber, formatPayload, formatTime } from "@/lib/format"
import type {
  AdminConversationItem,
  AdminMessageItem,
  AdminMessagesResponse,
} from "@/lib/types"

const LIMIT = 20

function MessageCard({ message }: { message: AdminMessageItem }) {
  const recalled = Boolean(message.recalled_at)
  const metaKeys =
    message.media_meta && typeof message.media_meta === "object"
      ? Object.keys(message.media_meta)
      : []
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
      <CardContent className="flex flex-col gap-2">
        <p className="break-words whitespace-pre-wrap">
          {recalled ? "[此消息已被撤回]" : message.content || "-"}
        </p>
        <div className="flex flex-wrap gap-3 text-xs text-muted-foreground">
          <span>
            {message.read_at ? `已读 · ${formatTime(message.read_at)}` : "未读"}
          </span>
          {recalled ? (
            <span>撤回时间：{formatTime(message.recalled_at)}</span>
          ) : null}
          <span className="font-mono">消息 ID：{message.id}</span>
        </div>
        {message.media_url ? (
          <div className="text-xs break-all text-muted-foreground">
            媒体地址：
            <span className="font-mono">{message.media_url}</span>
          </div>
        ) : null}
        {metaKeys.length > 0 ? (
          <details className="text-xs text-muted-foreground">
            <summary className="cursor-pointer">media_meta</summary>
            <ScrollArea
              orientation="both"
              className="mt-2 max-h-64 rounded-xl bg-muted"
            >
              <pre className="p-3 font-mono">
                {formatPayload(message.media_meta)}
              </pre>
            </ScrollArea>
          </details>
        ) : null}
      </CardContent>
    </Card>
  )
}

export function ConversationsPage() {
  const { ready, token, refreshTick, query, markUpdated } = useAdminAuth()
  const [input, setInput] = React.useState("")
  const [uidFilter, setUidFilter] = React.useState("")
  const [offset, setOffset] = React.useState(0)
  const [selectedConv, setSelectedConv] =
    React.useState<AdminConversationItem | null>(null)

  const { items, total, loading, error } = usePagedQuery<AdminConversationItem>(
    `${refreshTick}:${uidFilter}:${offset}`,
    async () => {
      const result = await adminApi.getConversations(
        query({ uid: uidFilter || undefined, limit: LIMIT, offset })
      )
      if (result.items.length === 0 && offset > 0 && result.total > 0) {
        setOffset(Math.max(0, Math.floor((result.total - 1) / LIMIT) * LIMIT))
      }
      return result
    },
    { enabled: ready && !!token, onSuccess: markUpdated }
  )

  const msgKey = selectedConv ? String(selectedConv.id) : ""
  const {
    data: firstPage,
    loading: firstPageLoading,
    error: firstPageError,
  } = useAsyncData<AdminMessagesResponse>(
    msgKey,
    () =>
      adminApi.getMessages(
        selectedConv!.id,
        query({ cursor: 0, page_size: 50 })
      ),
    { enabled: Boolean(selectedConv) }
  )
  const [extra, setExtra] = React.useState<{
    key: string
    messages: AdminMessageItem[]
    nextCursor: number
    hasMore: boolean
  } | null>(null)
  const activeExtra = extra && extra.key === msgKey ? extra : null
  const [moreLoading, setMoreLoading] = React.useState(false)
  const [moreError, setMoreError] = React.useState<{
    key: string
    message: string
  }>({ key: "", message: "" })

  const messages = [
    ...(firstPage?.messages ?? []),
    ...(activeExtra?.messages ?? []),
  ]
  const nextCursor = activeExtra?.nextCursor ?? firstPage?.next_cursor ?? 0
  const hasMore = activeExtra?.hasMore ?? Boolean(firstPage?.has_more)
  const msgLoading = firstPageLoading || moreLoading
  const msgError =
    firstPageError || (moreError.key === msgKey ? moreError.message : "")

  async function loadMore() {
    if (!selectedConv || msgLoading || !hasMore) return
    setMoreLoading(true)
    try {
      const result = await adminApi.getMessages(
        selectedConv.id,
        query({ cursor: nextCursor, page_size: 50 })
      )
      setExtra((prev) => {
        const base = prev && prev.key === msgKey ? prev.messages : []
        return {
          key: msgKey,
          messages: [...base, ...(result.messages ?? [])],
          nextCursor: result.next_cursor ?? 0,
          hasMore: Boolean(result.has_more),
        }
      })
      setMoreError({ key: msgKey, message: "" })
    } catch (err) {
      setMoreError({
        key: msgKey,
        message: err instanceof Error ? err.message : "加载消息失败",
      })
    } finally {
      setMoreLoading(false)
    }
  }

  function onSearch(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setOffset(0)
    setUidFilter(input.trim())
  }

  function onReset() {
    setInput("")
    setUidFilter("")
    setOffset(0)
  }

  const columns = React.useMemo<ColumnDef<DataTableFeatures, AdminConversationItem>[]>(
    () => [
      {
        accessorKey: "id",
        header: ({ column }) => (
          <DataTableColumnHeader column={column} title="会话 ID" />
        ),
        cell: ({ row }) => (
          <span className="font-mono font-medium">{row.original.id}</span>
        ),
      },
      {
        accessorKey: "type",
        header: "类型",
        cell: ({ row }) => (
          <Badge
            variant={row.original.type === "group" ? "default" : "secondary"}
          >
            {row.original.type === "group" ? "群聊" : "单聊"}
          </Badge>
        ),
      },
      {
        id: "user_a",
        header: "用户 A / 群名称",
        cell: ({ row }) => {
          const conv = row.original
          const isGroup = conv.type === "group"
          return (
            <div className="flex flex-col">
              <span className="font-medium">
                {isGroup ? conv.name || "群聊" : conv.user_a_name || "-"}
              </span>
              <span className="font-mono text-xs text-muted-foreground">
                {isGroup
                  ? `群主 UID: ${conv.owner_uid || "-"}`
                  : `UID: ${conv.user_a_uid || "-"}`}
              </span>
            </div>
          )
        },
      },
      {
        id: "user_b",
        header: "用户 B / 群成员",
        cell: ({ row }) => {
          const conv = row.original
          const isGroup = conv.type === "group"
          return (
            <div className="flex flex-col">
              <span className="font-medium">
                {isGroup
                  ? `成员 ${conv.member_count || 0} 人`
                  : conv.user_b_name || "-"}
              </span>
              <span className="font-mono text-xs text-muted-foreground">
                {isGroup ? "群聊会话" : `UID: ${conv.user_b_uid || "-"}`}
              </span>
            </div>
          )
        },
      },
      {
        accessorKey: "last_message",
        header: "最后消息",
        cell: ({ row }) => (
          <span className="block max-w-64 truncate">
            {row.original.last_message || "-"}
          </span>
        ),
      },
      {
        accessorKey: "last_message_at",
        header: ({ column }) => (
          <DataTableColumnHeader column={column} title="最后消息时间" />
        ),
        cell: ({ row }) => formatTime(row.original.last_message_at),
      },
      {
        accessorKey: "last_seq",
        header: ({ column }) => (
          <DataTableColumnHeader
            column={column}
            title="last_seq"
            className="justify-end"
          />
        ),
        cell: ({ row }) => (
          <div className="text-right tabular-nums">
            {formatNumber(row.original.last_seq)}
          </div>
        ),
      },
      {
        accessorKey: "user_a_unread",
        header: ({ column }) => (
          <DataTableColumnHeader
            column={column}
            title="A 未读"
            className="justify-end"
          />
        ),
        cell: ({ row }) => {
          const conv = row.original
          if (conv.type === "group") {
            return <div className="text-right text-muted-foreground">-</div>
          }
          return (
            <div className="text-right">
              {conv.user_a_unread > 0 ? (
                <Badge variant="destructive">
                  {formatNumber(conv.user_a_unread)}
                </Badge>
              ) : (
                <span className="text-muted-foreground">0</span>
              )}
            </div>
          )
        },
      },
      {
        accessorKey: "user_b_unread",
        header: ({ column }) => (
          <DataTableColumnHeader
            column={column}
            title="B 未读"
            className="justify-end"
          />
        ),
        cell: ({ row }) => {
          const conv = row.original
          if (conv.type === "group") {
            return <div className="text-right text-muted-foreground">-</div>
          }
          return (
            <div className="text-right">
              {conv.user_b_unread > 0 ? (
                <Badge variant="destructive">
                  {formatNumber(conv.user_b_unread)}
                </Badge>
              ) : (
                <span className="text-muted-foreground">0</span>
              )}
            </div>
          )
        },
      },
      {
        id: "actions",
        header: () => <div className="text-right">操作</div>,
        cell: ({ row }) => (
          <div className="text-right">
            <Button
              size="sm"
              variant="outline"
              onClick={() => setSelectedConv(row.original)}
            >
              <MessageSquareIcon data-icon="inline-start" />
              查看消息
            </Button>
          </div>
        ),
      },
    ],
    []
  )

  const participants = selectedConv
    ? selectedConv.type === "group"
      ? `${selectedConv.name || "群聊"}（群聊 · ${selectedConv.member_count || 0} 人）`
      : `${selectedConv.user_a_name || selectedConv.user_a_uid || "-"} ↔ ${
          selectedConv.user_b_name || selectedConv.user_b_uid || "-"
        }`
    : ""

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col gap-4">
      <PageHeader
        title="会话监控"
        description="查看应用的会话列表与历史消息"
      />

      <Card className="shrink-0">
        <CardContent>
          <form onSubmit={onSearch} className="flex flex-wrap items-center gap-2">
            <Input
              type="search"
              value={input}
              onChange={(event) => setInput(event.target.value)}
              placeholder="按参与用户 UID 筛选..."
              className="max-w-xs"
              aria-label="筛选会话"
            />
            <Button type="submit" size="sm">
              <SearchIcon data-icon="inline-start" />
              筛选
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={onReset}>
              <XIcon data-icon="inline-start" />
              重置
            </Button>
          </form>
        </CardContent>
      </Card>

      {error ? <ErrorState message={error} /> : null}

      {loading && items.length === 0 ? (
        <LoadingTable />
      ) : items.length === 0 ? (
        <EmptyState title="暂无会话数据" description="当前筛选条件下没有会话" />
      ) : (
        <>
          <Card className="flex min-h-0 flex-1 flex-col">
            <CardContent className="min-h-0 flex-1 px-0">
              <DataTable
                columns={columns}
                data={items}
                getRowId={(row) => String(row.id)}
                emptyText="暂无会话数据"
              />
            </CardContent>
          </Card>
          <DataPagination
            total={total}
            limit={LIMIT}
            offset={offset}
            onPrev={() => setOffset(Math.max(0, offset - LIMIT))}
            onNext={() => setOffset(offset + LIMIT)}
          />
        </>
      )}

      <Sheet
        open={Boolean(selectedConv)}
        onOpenChange={(open) => {
          if (!open) setSelectedConv(null)
        }}
      >
        <SheetContent side="right" className="w-full sm:max-w-2xl">
          <SheetHeader>
            <SheetTitle>
              会话 #{selectedConv ? selectedConv.id : "-"}
            </SheetTitle>
            <SheetDescription>
              {participants || "查看会话消息记录"}
            </SheetDescription>
          </SheetHeader>
          <ScrollArea className="min-h-0 flex-1">
            <div className="flex flex-col gap-3 px-6 pb-2">
              {msgLoading && messages.length === 0 ? (
                <div className="flex items-center gap-2 text-sm text-muted-foreground">
                  <Spinner />
                  <span>加载消息中...</span>
                </div>
              ) : null}
              {msgError ? <ErrorState message={msgError} /> : null}
              {!msgLoading && !msgError && messages.length === 0 ? (
                <EmptyState title="暂无消息" />
              ) : null}
              {messages.map((message) => (
                <MessageCard key={message.id} message={message} />
              ))}
            </div>
          </ScrollArea>
          <SheetFooter>
            {hasMore ? (
              <Button
                variant="outline"
                size="sm"
                onClick={loadMore}
                disabled={msgLoading}
              >
                {msgLoading ? <Spinner data-icon="inline-start" /> : null}
                {msgLoading ? "加载中..." : "加载更多"}
              </Button>
            ) : messages.length > 0 ? (
              <span className="text-xs text-muted-foreground">
                已加载全部消息
              </span>
            ) : null}
          </SheetFooter>
        </SheetContent>
      </Sheet>
    </div>
  )
}
