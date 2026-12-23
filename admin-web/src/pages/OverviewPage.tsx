import {
  Bar,
  BarChart,
  CartesianGrid,
  XAxis,
  YAxis,
} from "recharts"

import { useAdminAuth } from "@/components/auth-provider"
import { ErrorState, LoadingCards } from "@/components/data-state"
import { PageHeader } from "@/components/page-header"
import { Badge } from "@/components/ui/badge"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
  type ChartConfig,
} from "@/components/ui/chart"
import { Skeleton } from "@/components/ui/skeleton"
import { useAsyncData } from "@/hooks/use-async-data"
import { adminApi } from "@/lib/api"
import {
  formatDecimal,
  formatNumber,
  formatTime,
  formatUptime,
} from "@/lib/format"
import type { AdminOverview } from "@/lib/types"

const trendChartConfig = {
  count: {
    label: "消息数",
    color: "var(--chart-1)",
  },
} satisfies ChartConfig

export function OverviewPage() {
  const { ready, token, refreshTick, query, markUpdated } = useAdminAuth()
  const { data, loading, error } = useAsyncData<AdminOverview>(
    `${refreshTick}`,
    () => adminApi.getOverview(query()),
    { enabled: ready && !!token, keepPreviousData: true, onSuccess: markUpdated }
  )

  const metrics = data
    ? [
        {
          label: "在线用户",
          value: formatNumber(data.stats.online_users),
          hint: "当前实时在线人数",
        },
        {
          label: "连接数",
          value: formatNumber(data.stats.local_connections),
          hint: `本地 ${formatNumber(data.stats.local_connections)} · 集群 ${formatNumber(
            data.stats.cluster_connections
          )}`,
        },
        {
          label: "在线节点",
          value: `${formatNumber(data.stats.online_nodes)} / ${formatNumber(
            data.stats.total_nodes
          )}`,
          hint: "存活 / 总节点",
        },
        {
          label: "用户总数",
          value: formatNumber(data.stats.total_users),
          hint: "已注册用户",
        },
        {
          label: "会话总数",
          value: formatNumber(data.stats.total_conversations),
          hint: "全部单聊会话",
        },
        {
          label: "消息总数",
          value: formatNumber(data.stats.total_messages),
          hint: "累计消息量",
        },
        {
          label: "今日消息",
          value: formatNumber(data.stats.messages_today),
          hint: "今日 00:00 至今",
        },
        {
          label: "24 小时消息",
          value: formatNumber(data.stats.messages_last_24h),
          hint: "最近 24 小时",
        },
      ]
    : []

  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title="总览"
        description="应用实时运行指标、消息趋势与依赖状态"
      />

      {error && !data ? <ErrorState message={error} /> : null}

      {loading && !data ? (
        <>
          <LoadingCards count={8} />
          <Card>
            <CardContent className="pt-0">
              <Skeleton className="h-72 w-full rounded-2xl" />
            </CardContent>
          </Card>
        </>
      ) : null}

      {data ? (
        <>
          {error ? <ErrorState message={error} /> : null}

          <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
            {metrics.map((metric) => (
              <Card key={metric.label} size="sm">
                <CardHeader>
                  <CardDescription>{metric.label}</CardDescription>
                  <CardTitle className="text-2xl tabular-nums">
                    {metric.value}
                  </CardTitle>
                  <CardDescription className="text-xs">
                    {metric.hint}
                  </CardDescription>
                </CardHeader>
              </Card>
            ))}
          </div>

          <Card>
            <CardHeader>
              <CardTitle>近 7 日消息趋势</CardTitle>
              <CardDescription>按天统计的消息发送量</CardDescription>
            </CardHeader>
            <CardContent>
              <ChartContainer
                config={trendChartConfig}
                className="aspect-auto h-64 w-full"
              >
                <BarChart data={data.trend} margin={{ left: -12, right: 8 }}>
                  <CartesianGrid vertical={false} />
                  <XAxis
                    dataKey="date"
                    tickLine={false}
                    axisLine={false}
                    tickMargin={8}
                    tickFormatter={(value: string) => value.slice(5)}
                  />
                  <YAxis tickLine={false} axisLine={false} allowDecimals={false} />
                  <ChartTooltip content={<ChartTooltipContent />} />
                  <Bar
                    dataKey="count"
                    fill="var(--color-count)"
                    radius={[6, 6, 0, 0]}
                  />
                </BarChart>
              </ChartContainer>
            </CardContent>
          </Card>

          <div className="grid gap-4 lg:grid-cols-3">
            <Card>
              <CardHeader>
                <CardTitle>运行时信息</CardTitle>
                <CardDescription>当前实例的 Go 运行时状态</CardDescription>
              </CardHeader>
              <CardContent className="flex flex-col gap-2 text-sm">
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">Goroutines</span>
                  <span className="font-medium tabular-nums">
                    {formatNumber(data.runtime.goroutines)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">运行时长</span>
                  <span className="font-medium">
                    {formatUptime(data.runtime.uptime_seconds)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">Heap 分配</span>
                  <span className="font-medium tabular-nums">
                    {formatDecimal(data.runtime.heap_alloc_mb)} MB
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">Heap 系统</span>
                  <span className="font-medium tabular-nums">
                    {formatDecimal(data.runtime.heap_sys_mb)} MB
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">GC 次数</span>
                  <span className="font-medium tabular-nums">
                    {formatNumber(data.runtime.num_gc)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">Go 版本</span>
                  <span className="font-medium">{data.runtime.go_version || "-"}</span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">实例 ID</span>
                  <span className="truncate font-mono text-xs">
                    {data.runtime.instance_id || "-"}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">启动时间</span>
                  <span className="font-medium">
                    {formatTime(data.runtime.started_at)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">版本</span>
                  <Badge variant="outline">{data.runtime.version || "-"}</Badge>
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>依赖状态</CardTitle>
                <CardDescription>MongoDB 连接状态</CardDescription>
              </CardHeader>
              <CardContent className="flex flex-col gap-4 text-sm">
                <div className="flex items-center justify-between gap-3">
                  <div className="flex flex-col gap-0.5">
                    <span className="font-medium">MongoDB</span>
                    <span className="text-xs text-muted-foreground">
                      延迟 {formatDecimal(data.dependencies.mongo.latency_ms)} ms
                    </span>
                  </div>
                  <Badge
                    variant={data.dependencies.mongo.ok ? "secondary" : "destructive"}
                  >
                    {data.dependencies.mongo.ok ? "正常" : "异常"}
                  </Badge>
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>应用信息</CardTitle>
                <CardDescription>当前查看的应用配置</CardDescription>
              </CardHeader>
              <CardContent className="flex flex-col gap-2 text-sm">
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">应用 ID</span>
                  <span className="font-mono text-xs">{data.app.id}</span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">应用名称</span>
                  <span className="font-medium">{data.app.name || "-"}</span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">状态</span>
                  <Badge variant={data.app.disabled ? "destructive" : "secondary"}>
                    {data.app.disabled ? "已禁用" : "正常"}
                  </Badge>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">创建时间</span>
                  <span className="font-medium">
                    {formatTime(data.app.created_at)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">限流（每分钟）</span>
                  <span className="font-medium tabular-nums">
                    {formatNumber(data.app.rate_limit.per_minute)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-muted-foreground">限流（每天）</span>
                  <span className="font-medium tabular-nums">
                    {formatNumber(data.app.rate_limit.per_day)}
                  </span>
                </div>
              </CardContent>
            </Card>
          </div>
        </>
      ) : null}
    </div>
  )
}
