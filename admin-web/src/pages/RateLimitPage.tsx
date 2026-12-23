import * as React from "react"
import { InfoIcon, SaveIcon } from "lucide-react"
import { toast } from "sonner"

import { useAdminAuth } from "@/components/auth-provider"
import { ErrorState } from "@/components/data-state"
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
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Skeleton } from "@/components/ui/skeleton"
import { Spinner } from "@/components/ui/spinner"
import { useAsyncData } from "@/hooks/use-async-data"
import { adminApi, ApiError } from "@/lib/api"
import { formatNumber } from "@/lib/format"
import type { RateLimitConfig } from "@/lib/types"

export function RateLimitPage() {
  const {
    ready,
    token,
    refreshTick,
    query,
    markUpdated,
    triggerRefresh,
    role,
    appName,
    appId,
    selectedApp,
    apps,
  } = useAdminAuth()
  const [perMinute, setPerMinute] = React.useState("")
  const [perDay, setPerDay] = React.useState("")
  const [saving, setSaving] = React.useState(false)

  const { data: config, loading, error } = useAsyncData<RateLimitConfig>(
    `${refreshTick}`,
    async () => {
      const result = await adminApi.getRateLimit(query())
      setPerMinute(String(result.per_minute))
      setPerDay(String(result.per_day))
      return result
    },
    {
      enabled: ready && !!token,
      keepPreviousData: true,
      onSuccess: markUpdated,
    }
  )

  const currentAppLabel = React.useMemo(() => {
    if (role === "admin") {
      const app = apps.find((item) => item.id === selectedApp)
      return app ? `${app.name || app.id} (${app.id})` : selectedApp || "-"
    }
    return appName && appName !== appId ? `${appName} (${appId})` : appId || "-"
  }, [role, apps, selectedApp, appName, appId])

  async function onSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const minuteRaw = perMinute.trim()
    const dayRaw = perDay.trim()
    if (!/^\d+$/.test(minuteRaw) || !/^\d+$/.test(dayRaw)) {
      toast.error("请输入非负整数")
      return
    }
    const perMinuteValue = Number(minuteRaw)
    const perDayValue = Number(dayRaw)
    if (
      !Number.isSafeInteger(perMinuteValue) ||
      !Number.isSafeInteger(perDayValue)
    ) {
      toast.error("数值超出允许范围")
      return
    }
    setSaving(true)
    try {
      const updated = await adminApi.updateRateLimit(query(), {
        per_minute: perMinuteValue,
        per_day: perDayValue,
      })
      setPerMinute(String(updated.per_minute))
      setPerDay(String(updated.per_day))
      markUpdated()
      triggerRefresh()
      toast.success("限流配置已保存")
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return
      toast.error(err instanceof Error ? err.message : "保存失败")
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title="限流配置"
        description="配置当前应用的消息发送限流阈值"
      />

      {error ? <ErrorState message={error} /> : null}

      {loading && !config ? (
        <Card>
          <CardHeader className="gap-2">
            <Skeleton className="h-4 w-24" />
            <Skeleton className="h-8 w-48" />
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <Skeleton className="h-9 w-full" />
            <Skeleton className="h-9 w-full" />
            <Skeleton className="h-8 w-28" />
          </CardContent>
        </Card>
      ) : (
        <div className="grid gap-4 lg:grid-cols-3">
          <Card className="lg:col-span-2">
            <CardHeader>
              <CardTitle>限流阈值</CardTitle>
              <CardDescription>
                当前应用：
                <Badge variant="secondary" className="ml-2 align-middle">
                  {currentAppLabel}
                </Badge>
              </CardDescription>
            </CardHeader>
            <CardContent>
              <form onSubmit={onSubmit} className="flex flex-col gap-5">
                {config ? (
                  <div className="flex flex-wrap items-center gap-2 text-sm">
                    <span className="text-muted-foreground">当前配置：</span>
                    <Badge variant="outline">
                      {formatNumber(config.per_minute)} 次/分钟
                    </Badge>
                    <Badge variant="outline">
                      {formatNumber(config.per_day)} 次/天
                    </Badge>
                  </div>
                ) : null}
                <FieldGroup>
                  <div className="grid gap-4 sm:grid-cols-2">
                    <Field>
                      <FieldLabel htmlFor="rl-per-minute">
                        每分钟限制（per_minute）
                      </FieldLabel>
                      <Input
                        id="rl-per-minute"
                        type="number"
                        min={0}
                        step={1}
                        value={perMinute}
                        onChange={(event) => setPerMinute(event.target.value)}
                      />
                      <FieldDescription>0 表示不限制，默认 30</FieldDescription>
                    </Field>
                    <Field>
                      <FieldLabel htmlFor="rl-per-day">
                        每天限制（per_day）
                      </FieldLabel>
                      <Input
                        id="rl-per-day"
                        type="number"
                        min={0}
                        step={1}
                        value={perDay}
                        onChange={(event) => setPerDay(event.target.value)}
                      />
                      <FieldDescription>0 表示不限制，默认 500</FieldDescription>
                    </Field>
                  </div>
                </FieldGroup>
                <div>
                  <Button type="submit" disabled={saving}>
                    {saving ? (
                      <Spinner data-icon="inline-start" />
                    ) : (
                      <SaveIcon data-icon="inline-start" />
                    )}
                    {saving ? "保存中..." : "保存配置"}
                  </Button>
                </div>
              </form>
            </CardContent>
          </Card>

          <Alert>
            <InfoIcon />
            <AlertTitle>配置说明</AlertTitle>
            <AlertDescription>
              <p>0 表示不限制；默认值为每分钟 30 次、每天 500 次。</p>
              <p>多实例部署时，配置会在 5 秒内同步到所有实例。</p>
            </AlertDescription>
          </Alert>
        </div>
      )}
    </div>
  )
}
