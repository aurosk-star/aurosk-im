import * as React from "react"
import { RefreshCwIcon } from "lucide-react"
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
import { ScrollArea } from "@/components/ui/scroll-area"
import { useAsyncData } from "@/hooks/use-async-data"
import { adminApi } from "@/lib/api"
import { formatPayload, formatTime } from "@/lib/format"
import type { AdminEventItem } from "@/lib/types"

const columns: ColumnDef<DataTableFeatures, AdminEventItem>[] = [
  {
    accessorKey: "id",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="事件 ID" />
    ),
    cell: ({ row }) => (
      <span className="font-mono font-medium">{row.original.id}</span>
    ),
  },
  {
    accessorKey: "type",
    header: "类型",
    cell: ({ row }) => (
      <Badge variant="secondary">{row.original.type || "-"}</Badge>
    ),
  },
  {
    id: "payload",
    header: "Payload",
    cell: ({ row }) => (
      <ScrollArea
        orientation="both"
        className="max-h-48 w-full max-w-xl rounded-xl bg-muted"
      >
        <pre className="p-3 font-mono text-xs whitespace-pre-wrap">
          {formatPayload(row.original.payload)}
        </pre>
      </ScrollArea>
    ),
  },
  {
    accessorKey: "created_at",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="创建时间" />
    ),
    cell: ({ row }) => (
      <span className="whitespace-nowrap">
        {formatTime(row.original.created_at)}
      </span>
    ),
  },
]

const PAGE_SIZE = 10

export function EventsPage() {
  const { ready, token, refreshTick, query, markUpdated, triggerRefresh } =
    useAdminAuth()
  const [pageOffset, setPageOffset] = React.useState(0)
  const { data, loading, error } = useAsyncData<AdminEventItem[]>(
    `${refreshTick}`,
    () => adminApi.getEvents(query({ limit: 50 })),
    { enabled: ready && !!token, keepPreviousData: true, onSuccess: markUpdated }
  )
  const items = data ?? []
  const maxOffset =
    items.length === 0
      ? 0
      : Math.max(0, Math.floor((items.length - 1) / PAGE_SIZE) * PAGE_SIZE)
  const effectiveOffset = Math.min(pageOffset, maxOffset)
  const pagedItems = items.slice(effectiveOffset, effectiveOffset + PAGE_SIZE)

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col gap-4">
      <PageHeader
        title="事件流"
        description="查看最近 50 条实时事件"
        actions={
          <Button variant="outline" size="sm" onClick={triggerRefresh}>
            <RefreshCwIcon data-icon="inline-start" />
            刷新事件
          </Button>
        }
      />

      {error ? <ErrorState message={error} /> : null}

      {loading && items.length === 0 ? (
        <LoadingTable />
      ) : items.length === 0 ? (
        <EmptyState title="暂无事件" description="应用产生的事件会展示在这里" />
      ) : (
        <>
          <Card className="flex min-h-0 flex-1 flex-col">
            <CardContent className="min-h-0 flex-1 px-0">
              <DataTable
                columns={columns}
                data={pagedItems}
                getRowId={(row) => String(row.id)}
                emptyText="暂无事件"
              />
            </CardContent>
          </Card>
          <DataPagination
            total={items.length}
            limit={PAGE_SIZE}
            offset={effectiveOffset}
            onPrev={() =>
              setPageOffset(Math.max(0, effectiveOffset - PAGE_SIZE))
            }
            onNext={() => setPageOffset(effectiveOffset + PAGE_SIZE)}
          />
        </>
      )}
    </div>
  )
}
