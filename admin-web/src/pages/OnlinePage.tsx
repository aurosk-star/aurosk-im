import * as React from "react"
import { SearchIcon, XIcon } from "lucide-react"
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
import { Card, CardContent } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { usePagedQuery } from "@/hooks/use-async-data"
import { adminApi } from "@/lib/api"
import type { AdminOnlineUserItem } from "@/lib/types"

const LIMIT = 50

const columns: ColumnDef<DataTableFeatures, AdminOnlineUserItem>[] = [
  {
    accessorKey: "uid",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="UID" />
    ),
    cell: ({ row }) => (
      <span className="font-mono font-medium">{row.original.uid}</span>
    ),
  },
  {
    accessorKey: "nickname",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="昵称" />
    ),
    cell: ({ row }) => row.original.nickname || "-",
  },
  {
    accessorKey: "app_id",
    header: "应用",
    cell: ({ row }) => (
      <Badge variant="secondary">{row.original.app_id}</Badge>
    ),
  },
  {
    id: "instances",
    header: "在线实例",
    cell: ({ row }) =>
      row.original.instances.length > 0 ? (
        <div className="flex flex-wrap gap-1">
          {row.original.instances.map((instance) => (
            <Badge key={instance} variant="outline" className="font-mono">
              {instance}
            </Badge>
          ))}
        </div>
      ) : (
        <span className="text-muted-foreground">-</span>
      ),
  },
  {
    accessorKey: "local",
    header: "位置",
    cell: ({ row }) => (
      <Badge variant={row.original.local ? "secondary" : "outline"}>
        {row.original.local ? "本地" : "远程"}
      </Badge>
    ),
  },
]

export function OnlinePage() {
  const { ready, token, refreshTick, query, markUpdated } = useAdminAuth()
  const [input, setInput] = React.useState("")
  const [keyword, setKeyword] = React.useState("")
  const [offset, setOffset] = React.useState(0)

  const { items, total, loading, error } = usePagedQuery<AdminOnlineUserItem>(
    `${refreshTick}:${keyword}:${offset}`,
    async () => {
      const result = await adminApi.getOnlineUsers(
        query({ q: keyword || undefined, limit: LIMIT, offset })
      )
      if (result.items.length === 0 && offset > 0 && result.total > 0) {
        setOffset(Math.max(0, Math.floor((result.total - 1) / LIMIT) * LIMIT))
      }
      return result
    },
    { enabled: ready && !!token, onSuccess: markUpdated }
  )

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

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col gap-4">
      <PageHeader
        title="在线用户"
        description="实时查看当前在线的用户与所在实例"
      />

      <Card className="shrink-0">
        <CardContent>
          <form onSubmit={onSearch} className="flex flex-wrap items-center gap-2">
            <Input
              type="search"
              value={input}
              onChange={(event) => setInput(event.target.value)}
              placeholder="搜索 UID 或昵称..."
              className="max-w-xs"
              aria-label="搜索在线用户"
            />
            <Button type="submit" size="sm">
              <SearchIcon data-icon="inline-start" />
              搜索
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
        <EmptyState title="暂无在线用户" description="当前应用没有在线连接" />
      ) : (
        <>
          <Card className="flex min-h-0 flex-1 flex-col">
            <CardContent className="min-h-0 flex-1 px-0">
              <DataTable
                columns={columns}
                data={items}
                getRowId={(row) => row.uid}
                emptyText="暂无在线用户"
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
    </div>
  )
}
