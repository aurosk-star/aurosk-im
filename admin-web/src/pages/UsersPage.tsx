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
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { usePagedQuery } from "@/hooks/use-async-data"
import { adminApi } from "@/lib/api"
import { formatTime } from "@/lib/format"
import type { AdminUserItem } from "@/lib/types"

const LIMIT = 20

const columns: ColumnDef<DataTableFeatures, AdminUserItem>[] = [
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
    cell: ({ row }) => (
      <span className="font-medium">{row.original.nickname || "-"}</span>
    ),
  },
  {
    id: "avatar",
    header: "头像",
    cell: ({ row }) => (
      <Avatar className="size-8">
        {row.original.avatar ? (
          <AvatarImage
            src={row.original.avatar}
            alt={row.original.nickname || row.original.uid}
          />
        ) : null}
        <AvatarFallback>
          {(row.original.nickname || row.original.uid)
            .slice(0, 1)
            .toUpperCase()}
        </AvatarFallback>
      </Avatar>
    ),
  },
  {
    accessorKey: "status",
    header: "状态",
    cell: ({ row }) => (
      <Badge
        variant={
          row.original.status === "active" ? "secondary" : "destructive"
        }
      >
        {row.original.status || "unknown"}
      </Badge>
    ),
  },
  {
    accessorKey: "created_at",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="创建时间" />
    ),
    cell: ({ row }) => formatTime(row.original.created_at),
  },
  {
    accessorKey: "updated_at",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="更新时间" />
    ),
    cell: ({ row }) => formatTime(row.original.updated_at),
  },
]

export function UsersPage() {
  const { ready, token, refreshTick, query, markUpdated } = useAdminAuth()
  const [input, setInput] = React.useState("")
  const [keyword, setKeyword] = React.useState("")
  const [offset, setOffset] = React.useState(0)

  const { items, total, loading, error } = usePagedQuery<AdminUserItem>(
    `${refreshTick}:${keyword}:${offset}`,
    async () => {
      const result = await adminApi.getUsers(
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
      <PageHeader title="用户管理" description="查看应用下的注册用户" />

      <Card className="shrink-0">
        <CardContent>
          <form onSubmit={onSearch} className="flex flex-wrap items-center gap-2">
            <Input
              type="search"
              value={input}
              onChange={(event) => setInput(event.target.value)}
              placeholder="搜索 UID 或昵称..."
              className="max-w-xs"
              aria-label="搜索用户"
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
        <EmptyState title="暂无用户数据" description="当前筛选条件下没有用户" />
      ) : (
        <>
          <Card className="flex min-h-0 flex-1 flex-col">
            <CardContent className="min-h-0 flex-1 px-0">
              <DataTable
                columns={columns}
                data={items}
                getRowId={(row) => row.uid}
                emptyText="暂无用户数据"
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
