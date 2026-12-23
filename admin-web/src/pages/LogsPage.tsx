import * as React from "react"
import { RefreshCwIcon, SearchIcon, XIcon } from "lucide-react"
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
import { formatTime } from "@/lib/format"
import type { AdminLogEntry } from "@/lib/types"

const LIMIT = 20
const LEVELS = [
  { value: "", label: "全部" },
  { value: "info", label: "INFO+" },
  { value: "warn", label: "WARN+" },
  { value: "error", label: "ERROR" },
]

function levelClass(level: string) {
  switch (level) {
    case "error":
      return "border-transparent bg-destructive/15 text-destructive"
    case "warn":
    case "warning":
      return "border-transparent bg-amber-500/15 text-amber-600 dark:text-amber-400"
    case "debug":
      return "border-transparent bg-muted text-muted-foreground"
    default:
      return "border-transparent bg-sky-500/15 text-sky-600 dark:text-sky-400"
  }
}

function attrEntries(attrs?: Record<string, unknown>) {
  if (!attrs) return []
  return Object.entries(attrs).filter(
    ([, value]) => value !== undefined && value !== null && value !== ""
  )
}

function attrText(value: unknown) {
  if (typeof value === "string") return value
  if (typeof value === "number" || typeof value === "boolean") {
    return String(value)
  }
  try {
    return JSON.stringify(value)
  } catch {
    return String(value)
  }
}

const columns: ColumnDef<DataTableFeatures, AdminLogEntry>[] = [
  {
    accessorKey: "time",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="时间" />
    ),
    cell: ({ row }) => (
      <span className="align-top font-mono text-xs whitespace-nowrap text-muted-foreground">
        {formatTime(row.original.time)}
      </span>
    ),
  },
  {
    accessorKey: "level",
    header: "级别",
    cell: ({ row }) => {
      const entry = row.original
      const category =
        entry.attrs && typeof entry.attrs.category === "string"
          ? entry.attrs.category
          : ""
      return (
        <div className="flex flex-col items-start gap-1">
          <Badge className={levelClass(entry.level)}>
            {entry.level.toUpperCase()}
          </Badge>
          {category ? <Badge variant="outline">{category}</Badge> : null}
        </div>
      )
    },
  },
  {
    accessorKey: "message",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="消息" />
    ),
    cell: ({ row }) => (
      <span className="font-medium break-words">
        {row.original.message || "-"}
      </span>
    ),
  },
  {
    id: "attrs",
    header: "属性",
    cell: ({ row }) => {
      const attrs = attrEntries(row.original.attrs)
      if (attrs.length === 0) {
        return <span className="text-muted-foreground">-</span>
      }
      return (
        <details>
          <summary className="cursor-pointer text-xs text-muted-foreground">
            {attrs
              .slice(0, 3)
              .map(([key, value]) => `${key}=${attrText(value)}`)
              .join(" · ")}
            {attrs.length > 3 ? ` …(+${attrs.length - 3})` : ""}
          </summary>
          <div className="mt-2 flex flex-wrap gap-1.5">
            {attrs.map(([key, value]) => (
              <span
                key={key}
                className="rounded-md bg-muted px-1.5 py-0.5 font-mono text-xs break-all"
              >
                {key}={attrText(value)}
              </span>
            ))}
          </div>
        </details>
      )
    },
  },
]

export function LogsPage() {
  const { ready, token, refreshTick, markUpdated, triggerRefresh, role } =
    useAdminAuth()
  const [input, setInput] = React.useState("")
  const [keyword, setKeyword] = React.useState("")
  const [level, setLevel] = React.useState("")
  const [offset, setOffset] = React.useState(0)
  const [reloadKey, setReloadKey] = React.useState(0)

  const { items, total, loading, error } = usePagedQuery<AdminLogEntry>(
    `${refreshTick}:${reloadKey}:${level}:${keyword}:${offset}`,
    async () => {
      const result = await adminApi.getLogs({
        level: level || undefined,
        q: keyword || undefined,
        limit: LIMIT,
        offset,
      })
      if (result.items.length === 0 && offset > 0 && result.total > 0) {
        setOffset(Math.max(0, Math.floor((result.total - 1) / LIMIT) * LIMIT))
      }
      return { items: result.items ?? [], total: result.total ?? 0 }
    },
    { enabled: ready && !!token, onSuccess: markUpdated }
  )

  function onSearch(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setOffset(0)
    setKeyword(input.trim())
    setReloadKey((key) => key + 1)
  }

  function onReset() {
    setInput("")
    setKeyword("")
    setLevel("")
    setOffset(0)
  }

  function onLevelChange(value: string) {
    setLevel(value)
    setOffset(0)
  }

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col gap-4">
      <PageHeader
        title="运行日志"
        description={
          role === "app"
            ? "查看当前应用的实时运行日志（访问日志与审计日志）"
            : "查看服务端最近日志（访问、审计、错误与异常，最多保留 1000 条）"
        }
        actions={
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              setReloadKey((key) => key + 1)
              triggerRefresh()
            }}
          >
            <RefreshCwIcon data-icon="inline-start" />
            刷新日志
          </Button>
        }
      />

      <Card className="shrink-0">
        <CardContent className="flex flex-col gap-3">
          <div className="flex flex-wrap items-center gap-2">
            {LEVELS.map((item) => (
              <Button
                key={item.value || "all"}
                type="button"
                size="sm"
                variant={level === item.value ? "default" : "outline"}
                onClick={() => onLevelChange(item.value)}
              >
                {item.label}
              </Button>
            ))}
          </div>
          <form onSubmit={onSearch} className="flex flex-wrap items-center gap-2">
            <Input
              type="search"
              value={input}
              onChange={(event) => setInput(event.target.value)}
              placeholder="搜索日志消息或属性，如 request_id、uid、action..."
              className="max-w-md"
              aria-label="搜索日志"
            />
            <Button type="submit" size="sm">
              <SearchIcon data-icon="inline-start" />
              搜索
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={onReset}>
              <XIcon data-icon="inline-start" />
              重置
            </Button>
            <span className="ml-auto text-xs text-muted-foreground">
              共 {total} 条
            </span>
          </form>
        </CardContent>
      </Card>

      {error ? <ErrorState message={error} /> : null}

      {loading && items.length === 0 ? (
        <LoadingTable />
      ) : items.length === 0 ? (
        <EmptyState title="暂无日志" description="服务运行产生的日志会展示在这里" />
      ) : (
        <>
          <Card className="flex min-h-0 flex-1 flex-col">
            <CardContent className="min-h-0 flex-1 px-0">
              <DataTable
                columns={columns}
                data={items}
                getRowId={(row) => String(row.id)}
                emptyText="暂无日志"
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
