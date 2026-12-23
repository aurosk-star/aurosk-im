import * as React from "react"
import { InfoIcon, PlusIcon, XIcon } from "lucide-react"
import type { ColumnDef } from "@tanstack/react-table"

import { useAdminAuth } from "@/components/auth-provider"
import { DataTable, DataTableColumnHeader } from "@/components/data-table"
import type { DataTableFeatures } from "@/components/data-table-features"
import { DataPagination } from "@/components/data-pagination"
import { ErrorState, LoadingTable } from "@/components/data-state"
import { PageHeader } from "@/components/page-header"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { ScrollArea } from "@/components/ui/scroll-area"
import { useAsyncData } from "@/hooks/use-async-data"
import { adminApi } from "@/lib/api"
import { formatNumber, formatTime } from "@/lib/format"
import type {
  AdminNodeInfo,
  ClusterSeedsResult,
  NodesResult,
} from "@/lib/types"

const columns: ColumnDef<DataTableFeatures, AdminNodeInfo>[] = [
  {
    accessorKey: "instance_id",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="实例 ID" />
    ),
    cell: ({ row }) => (
      <span className="font-mono font-medium">{row.original.instance_id}</span>
    ),
  },
  {
    accessorKey: "status",
    header: "状态",
    cell: ({ row }) => (
      <Badge
        variant={row.original.status === "alive" ? "secondary" : "destructive"}
      >
        {row.original.status}
      </Badge>
    ),
  },
  {
    accessorKey: "local",
    header: "本机",
    cell: ({ row }) => (
      <Badge variant={row.original.local ? "default" : "outline"}>
        {row.original.local ? "本机" : "远程"}
      </Badge>
    ),
  },
  {
    accessorKey: "online_connections",
    header: ({ column }) => (
      <DataTableColumnHeader
        column={column}
        title="连接数"
        className="justify-end"
      />
    ),
    cell: ({ row }) => (
      <div className="text-right tabular-nums">
        {formatNumber(row.original.online_connections)}
      </div>
    ),
  },
  {
    accessorKey: "public_url",
    header: "公网地址",
    cell: ({ row }) => (
      <span className="block max-w-56 truncate font-mono text-xs">
        {row.original.public_url || "-"}
      </span>
    ),
  },
  {
    accessorKey: "grpc_address",
    header: "gRPC 地址",
    cell: ({ row }) => (
      <span className="block max-w-48 truncate font-mono text-xs">
        {row.original.grpc_address || "-"}
      </span>
    ),
  },
  {
    accessorKey: "hostname",
    header: "主机名",
    cell: ({ row }) => row.original.hostname || "-",
  },
  {
    accessorKey: "started_at",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="启动时间" />
    ),
    cell: ({ row }) => formatTime(row.original.started_at),
  },
  {
    accessorKey: "last_heartbeat",
    header: ({ column }) => (
      <DataTableColumnHeader column={column} title="最近心跳" />
    ),
    cell: ({ row }) => formatTime(row.original.last_heartbeat),
  },
  {
    accessorKey: "version",
    header: "版本",
    cell: ({ row }) => (
      <Badge variant="outline">{row.original.version || "-"}</Badge>
    ),
  },
]

const PAGE_SIZE = 10

export function NodesPage() {
  const { ready, token, role, refreshTick, markUpdated, triggerRefresh } =
    useAdminAuth()
  const [pageOffset, setPageOffset] = React.useState(0)
  const [seedInput, setSeedInput] = React.useState("")
  const [seedSubmitting, setSeedSubmitting] = React.useState(false)
  const [deletingSeed, setDeletingSeed] = React.useState("")
  const [seedActionError, setSeedActionError] = React.useState("")

  const { data: nodesData, loading, error } = useAsyncData<NodesResult>(
    `${refreshTick}`,
    () => adminApi.getNodes(),
    { enabled: ready && !!token, keepPreviousData: true, onSuccess: markUpdated }
  )
  const items = nodesData?.items ?? []
  const total = nodesData?.total ?? 0
  const alive = nodesData?.alive ?? 0
  const localNode = items.find((item) => item.local)

  const {
    data: seedsData,
    loading: seedsLoading,
    error: seedsLoadError,
  } = useAsyncData<ClusterSeedsResult>(
    `${refreshTick}`,
    () => adminApi.getClusterSeeds(),
    {
      enabled: ready && !!token && role === "admin",
      keepPreviousData: true,
    }
  )
  const seeds = seedsData?.items ?? []
  const seedError = seedActionError || seedsLoadError

  const maxOffset =
    items.length === 0
      ? 0
      : Math.max(0, Math.floor((items.length - 1) / PAGE_SIZE) * PAGE_SIZE)
  const effectiveOffset = Math.min(pageOffset, maxOffset)
  const pagedItems = items.slice(effectiveOffset, effectiveOffset + PAGE_SIZE)

  async function onAddSeed(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const address = seedInput.trim()
    if (!address || seedSubmitting) return
    setSeedSubmitting(true)
    setSeedActionError("")
    try {
      await adminApi.addClusterSeed(address)
      setSeedInput("")
      triggerRefresh()
    } catch (err) {
      setSeedActionError(err instanceof Error ? err.message : "添加 Seed 失败")
    } finally {
      setSeedSubmitting(false)
    }
  }

  async function onDeleteSeed(address: string) {
    if (deletingSeed) return
    setDeletingSeed(address)
    setSeedActionError("")
    try {
      await adminApi.deleteClusterSeed(address)
      triggerRefresh()
    } catch (err) {
      setSeedActionError(err instanceof Error ? err.message : "删除 Seed 失败")
    } finally {
      setDeletingSeed("")
    }
  }

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col gap-4">
      <PageHeader
        title="集群节点"
        description="查看 IM 集群中的节点实例、gRPC 地址与心跳状态"
      />

      <div className="flex shrink-0 flex-wrap items-center gap-2">
        <Badge variant="secondary">总节点 {formatNumber(total)}</Badge>
        <Badge variant={alive > 0 ? "default" : "destructive"}>
          存活节点 {formatNumber(alive)}
        </Badge>
      </div>

      {role === "admin" ? (
        <Card className="shrink-0">
          <CardHeader className="gap-1">
            <CardTitle className="text-base">集群 Seed 管理</CardTitle>
            <CardDescription>
              在后台添加任意可达节点的 gossip 地址（host:port），所有节点共享
              MongoDB 中的 Seed 列表并自动加入。
              {localNode?.gossip_address
                ? ` 本节点 Gossip 地址：${localNode.gossip_address}`
                : ""}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <form
              onSubmit={onAddSeed}
              className="flex flex-wrap items-center gap-2"
            >
              <Input
                value={seedInput}
                onChange={(event) => setSeedInput(event.target.value)}
                placeholder="例如 192.168.1.21:17947"
                className="max-w-xs font-mono"
                aria-label="Seed 地址"
              />
              <Button
                type="submit"
                size="sm"
                disabled={seedSubmitting || !seedInput.trim()}
              >
                <PlusIcon data-icon="inline-start" />
                添加 Seed
              </Button>
              {seedError ? (
                <span className="text-sm text-destructive">{seedError}</span>
              ) : null}
            </form>
            {seeds.length === 0 ? (
              <p className="text-sm text-muted-foreground">
                {seedsLoading
                  ? "加载中..."
                  : "暂无 Seed，添加一个可达节点的 gossip 地址即可加入集群"}
              </p>
            ) : (
              <ScrollArea className="max-h-24">
                <div className="flex flex-wrap gap-2">
                  {seeds.map((seed) => (
                    <Badge
                      key={seed.address}
                      variant="outline"
                      className="gap-1 font-mono text-xs"
                    >
                      {seed.address}
                      <button
                        type="button"
                        onClick={() => onDeleteSeed(seed.address)}
                        disabled={deletingSeed === seed.address}
                        className="ml-1 text-muted-foreground hover:text-destructive"
                        aria-label={`删除 ${seed.address}`}
                      >
                        <XIcon className="size-3" />
                      </button>
                    </Badge>
                  ))}
                </div>
              </ScrollArea>
            )}
          </CardContent>
        </Card>
      ) : null}

      {error ? <ErrorState message={error} /> : null}

      {loading && items.length === 0 ? (
        <LoadingTable rows={4} />
      ) : (
        <>
          <Card className="flex min-h-0 flex-1 flex-col">
            <CardContent className="min-h-0 flex-1 px-0">
              <DataTable
                columns={columns}
                data={pagedItems}
                getRowId={(row) => row.instance_id}
                emptyText="暂无节点数据"
              />
            </CardContent>
          </Card>
          <DataPagination
            total={items.length}
            limit={PAGE_SIZE}
            offset={pageOffset}
            onPrev={() =>
              setPageOffset(Math.max(0, effectiveOffset - PAGE_SIZE))
            }
            onNext={() => setPageOffset(effectiveOffset + PAGE_SIZE)}
          />
        </>
      )}

      <Alert className="shrink-0">
        <InfoIcon />
        <AlertTitle>多实例集群说明</AlertTitle>
        <AlertDescription>
          <p>
            启用 cluster 后，IM 节点通过 memberlist（SWIM）去中心化互相发现，任意节点都能返回完整存活节点列表；
            跨节点消息投递通过节点间 gRPC 接口完成，在线状态存储在 MongoDB presence 集合中。
          </p>
          <p>
            所有实例共享同一个 MongoDB 副本集（一主多从，主库自动选举），消息限流、登录失败锁定和在线状态均通过 MongoDB 原子操作跨节点共享；
            多实例部署需要启用 cluster，未启用 cluster 时仅支持单实例。
          </p>
        </AlertDescription>
      </Alert>
    </div>
  )
}
