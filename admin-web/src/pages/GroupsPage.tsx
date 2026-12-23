import * as React from "react"
import {
  RefreshCwIcon,
  SaveIcon,
  SearchIcon,
  Trash2Icon,
  XIcon,
} from "lucide-react"
import { toast } from "sonner"

import { useAdminAuth } from "@/components/auth-provider"
import { DataTable } from "@/components/data-table"
import { DataPagination } from "@/components/data-pagination"
import {
  EmptyState,
  ErrorState,
  LoadingTable,
} from "@/components/data-state"
import { GroupMessageCard } from "@/components/group-message-card"
import {
  buildGroupColumns,
  buildMemberColumns,
} from "@/components/groups-columns"
import { PageHeader } from "@/components/page-header"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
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
import { formatTime } from "@/lib/format"
import type {
  AdminGroupDetail,
  AdminGroupItem,
  AdminMessageItem,
  AdminMessagesResponse,
} from "@/lib/types"

const LIMIT = 20
const MEMBER_PAGE_SIZE = 10

export function GroupsPage() {
  const { ready, token, refreshTick, query, markUpdated } = useAdminAuth()
  const [input, setInput] = React.useState("")
  const [keyword, setKeyword] = React.useState("")
  const [offset, setOffset] = React.useState(0)
  const [reloadKey, setReloadKey] = React.useState(0)

  const [selectedId, setSelectedId] = React.useState<number | null>(null)
  const [memberPage, setMemberPage] = React.useState<{
    id: number | null
    offset: number
  }>({ id: null, offset: 0 })
  const [nameInput, setNameInput] = React.useState("")
  const [avatarInput, setAvatarInput] = React.useState("")
  const [saving, setSaving] = React.useState(false)
  const [removingUid, setRemovingUid] = React.useState("")
  const [deleting, setDeleting] = React.useState(false)

  const { items, total, loading, error } = usePagedQuery<AdminGroupItem>(
    `${refreshTick}:${reloadKey}:${keyword}:${offset}`,
    async () => {
      const result = await adminApi.getGroups(
        query({ q: keyword || undefined, limit: LIMIT, offset })
      )
      if (result.items.length === 0 && offset > 0 && result.total > 0) {
        setOffset(Math.max(0, Math.floor((result.total - 1) / LIMIT) * LIMIT))
      }
      return result
    },
    { enabled: ready && !!token, onSuccess: markUpdated }
  )

  const detailKey = selectedId !== null ? `${selectedId}:${reloadKey}` : ""
  const {
    data: detail,
    loading: detailLoading,
    error: detailError,
  } = useAsyncData<AdminGroupDetail>(
    detailKey,
    async () => {
      const result = await adminApi.getGroup(selectedId!)
      setNameInput(result.name ?? "")
      setAvatarInput(result.avatar ?? "")
      return result
    },
    { enabled: ready && !!token && selectedId !== null }
  )

  const msgKey = detailKey
  const {
    data: firstPage,
    loading: firstPageLoading,
    error: firstPageError,
  } = useAsyncData<AdminMessagesResponse>(
    msgKey,
    () =>
      adminApi.getMessages(
        selectedId!,
        query({ cursor: 0, page_size: 50 })
      ),
    { enabled: ready && !!token && selectedId !== null }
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

  function onSearch(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setOffset(0)
    setKeyword(input.trim())
  }

  function onReset() {
    setInput("")
    setKeyword("")
    setOffset(0)
  }

  async function loadMoreMessages() {
    if (selectedId === null || msgLoading || !hasMore) return
    setMoreLoading(true)
    try {
      const result = await adminApi.getMessages(
        selectedId,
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
        message: err instanceof Error ? err.message : "加载群消息失败",
      })
    } finally {
      setMoreLoading(false)
    }
  }

  async function onSaveGroup(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (selectedId === null || saving) return
    setSaving(true)
    try {
      await adminApi.updateGroup(
        selectedId,
        { name: nameInput.trim(), avatar: avatarInput.trim() },
        query()
      )
      toast.success("群聊资料已更新")
      setReloadKey((key) => key + 1)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "更新失败")
    } finally {
      setSaving(false)
    }
  }

  async function onRemoveMember(uid: string) {
    if (selectedId === null || removingUid) return
    if (!window.confirm(`确认将成员 ${uid} 移出该群聊？`)) return
    setRemovingUid(uid)
    try {
      await adminApi.removeGroupMember(selectedId, uid, query())
      toast.success("成员已移出群聊")
      setReloadKey((key) => key + 1)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "移除成员失败")
    } finally {
      setRemovingUid("")
    }
  }

  async function onDeleteGroup() {
    if (selectedId === null || deleting) return
    if (
      !window.confirm(
        `确认解散群聊「${detail?.name || selectedId}」？该操作会同时删除群聊会话及历史消息，且不可恢复。`
      )
    ) {
      return
    }
    setDeleting(true)
    try {
      await adminApi.deleteGroup(selectedId, query())
      toast.success("群聊已解散")
      setSelectedId(null)
      setReloadKey((key) => key + 1)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "解散群聊失败")
    } finally {
      setDeleting(false)
    }
  }

  const groupColumns = buildGroupColumns((id) => setSelectedId(id))
  const memberColumns = buildMemberColumns({
    ownerUid: detail?.owner_uid,
    removingUid,
    onRemove: onRemoveMember,
  })

  const memberCount = detail?.members?.length ?? 0
  const memberMaxOffset =
    memberCount === 0
      ? 0
      : Math.max(
          0,
          Math.floor((memberCount - 1) / MEMBER_PAGE_SIZE) * MEMBER_PAGE_SIZE
        )
  const memberOffset =
    memberPage.id === selectedId
      ? Math.min(memberPage.offset, memberMaxOffset)
      : 0
  const memberItems = (detail?.members ?? []).slice(
    memberOffset,
    memberOffset + MEMBER_PAGE_SIZE
  )

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col gap-4">
      <PageHeader
        title="群聊管理"
        description="查看并管理应用下的群聊会话、成员与历史消息"
      />

      <Card className="shrink-0">
        <CardContent>
          <form onSubmit={onSearch} className="flex flex-wrap items-center gap-2">
            <Input
              type="search"
              value={input}
              onChange={(event) => setInput(event.target.value)}
              placeholder="按群名称或群主 UID 搜索..."
              className="max-w-xs"
              aria-label="搜索群聊"
            />
            <Button type="submit" size="sm">
              <SearchIcon data-icon="inline-start" />
              搜索
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={onReset}>
              <XIcon data-icon="inline-start" />
              重置
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setReloadKey((key) => key + 1)}
            >
              <RefreshCwIcon data-icon="inline-start" />
              刷新
            </Button>
          </form>
        </CardContent>
      </Card>

      {error ? <ErrorState message={error} /> : null}

      {loading && items.length === 0 ? (
        <LoadingTable />
      ) : items.length === 0 ? (
        <EmptyState title="暂无群聊" description="当前筛选条件下没有群聊会话" />
      ) : (
        <>
          <Card className="flex min-h-0 flex-1 flex-col">
            <CardContent className="min-h-0 flex-1 px-0">
              <DataTable
                columns={groupColumns}
                data={items}
                getRowId={(row) => String(row.id)}
                emptyText="暂无群聊"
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
        open={selectedId !== null}
        onOpenChange={(open) => {
          if (!open) {
            setSelectedId(null)
          }
        }}
      >
        <SheetContent side="right" className="w-full sm:max-w-3xl">
          <SheetHeader>
            <SheetTitle>
              群聊 #{selectedId ?? "-"} {detail?.name ? `· ${detail.name}` : ""}
            </SheetTitle>
            <SheetDescription>
              {detail
                ? `群主 ${detail.owner_name || detail.owner_uid || "-"} · 成员 ${detail.member_count} 人`
                : "加载群聊详情"}
            </SheetDescription>
          </SheetHeader>

          <ScrollArea className="min-h-0 flex-1">
            <div className="flex flex-col gap-4 px-6 pb-2">
              {detailError ? <ErrorState message={detailError} /> : null}
              {detailLoading && !detail ? (
                <div className="flex items-center gap-2 text-sm text-muted-foreground">
                  <Spinner />
                  <span>加载群聊详情中...</span>
                </div>
              ) : null}

              {detail ? (
                <>
                  <Card size="sm">
                    <CardHeader>
                      <CardTitle>群聊资料</CardTitle>
                    </CardHeader>
                    <CardContent>
                      <form
                        onSubmit={onSaveGroup}
                        className="flex flex-col gap-3"
                      >
                        <div className="grid gap-2">
                          <Label htmlFor="group-name">群名称</Label>
                          <Input
                            id="group-name"
                            value={nameInput}
                            onChange={(event) => setNameInput(event.target.value)}
                            placeholder="请输入群名称"
                            maxLength={64}
                          />
                        </div>
                        <div className="grid gap-2">
                          <Label htmlFor="group-avatar">群头像 URL</Label>
                          <Input
                            id="group-avatar"
                            value={avatarInput}
                            onChange={(event) =>
                              setAvatarInput(event.target.value)
                            }
                            placeholder="https://..."
                            maxLength={2048}
                          />
                        </div>
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-xs text-muted-foreground">
                            创建于 {formatTime(detail.created_at)} · 更新于{" "}
                            {formatTime(detail.updated_at)}
                          </span>
                          <Button type="submit" size="sm" disabled={saving}>
                            {saving ? (
                              <Spinner data-icon="inline-start" />
                            ) : (
                              <SaveIcon data-icon="inline-start" />
                            )}
                            {saving ? "保存中..." : "保存资料"}
                          </Button>
                        </div>
                      </form>
                    </CardContent>
                  </Card>

                  <Card size="sm">
                    <CardHeader>
                      <CardTitle>群成员（{detail.members?.length ?? 0}）</CardTitle>
                    </CardHeader>
                    <CardContent className="flex flex-col gap-3 px-0">
                      <DataTable
                        columns={memberColumns}
                        data={memberItems}
                        getRowId={(row) => row.uid}
                        emptyText="暂无群成员"
                        className="h-72"
                      />
                      <div className="px-4">
                        <DataPagination
                          total={detail.members?.length ?? 0}
                          limit={MEMBER_PAGE_SIZE}
                          offset={memberOffset}
                          onPrev={() =>
                            setMemberPage({
                              id: selectedId,
                              offset: Math.max(
                                0,
                                memberOffset - MEMBER_PAGE_SIZE
                              ),
                            })
                          }
                          onNext={() =>
                            setMemberPage({
                              id: selectedId,
                              offset: memberOffset + MEMBER_PAGE_SIZE,
                            })
                          }
                        />
                      </div>
                    </CardContent>
                  </Card>

                  <Card size="sm">
                    <CardHeader>
                      <CardTitle>群历史消息</CardTitle>
                    </CardHeader>
                    <CardContent className="flex flex-col gap-3">
                      {msgLoading && messages.length === 0 ? (
                        <div className="flex items-center gap-2 text-sm text-muted-foreground">
                          <Spinner />
                          <span>加载群消息中...</span>
                        </div>
                      ) : null}
                      {msgError ? <ErrorState message={msgError} /> : null}
                      {!msgLoading && !msgError && messages.length === 0 ? (
                        <EmptyState title="暂无群消息" />
                      ) : null}
                      {messages.map((message) => (
                        <GroupMessageCard key={message.id} message={message} />
                      ))}
                      {hasMore ? (
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={loadMoreMessages}
                          disabled={msgLoading}
                        >
                          {msgLoading ? <Spinner data-icon="inline-start" /> : null}
                          {msgLoading ? "加载中..." : "加载更多消息"}
                        </Button>
                      ) : messages.length > 0 ? (
                        <span className="text-xs text-muted-foreground">
                          已加载全部消息
                        </span>
                      ) : null}
                    </CardContent>
                  </Card>
                </>
              ) : null}
            </div>
          </ScrollArea>

          <SheetFooter>
            <Button
              variant="destructive"
              size="sm"
              onClick={onDeleteGroup}
              disabled={!detail || deleting}
            >
              {deleting ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <Trash2Icon data-icon="inline-start" />
              )}
              {deleting ? "解散中..." : "解散群聊"}
            </Button>
          </SheetFooter>
        </SheetContent>
      </Sheet>
    </div>
  )
}
