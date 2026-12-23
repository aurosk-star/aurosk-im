import * as React from "react"
import { Link, Navigate, Outlet, useLocation } from "react-router-dom"
import {
  ActivityIcon,
  AppWindowIcon,
  GaugeIcon,
  LayoutDashboardIcon,
  LogOutIcon,
  MessageSquareIcon,
  MessagesSquareIcon,
  UsersRoundIcon,
  RefreshCwIcon,
  ScrollTextIcon,
  ServerIcon,
  UserRoundIcon,
  UsersIcon,
} from "lucide-react"

import { useAdminAuth } from "@/components/auth-provider"
import { Avatar, AvatarFallback } from "@/components/ui/avatar"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Separator } from "@/components/ui/separator"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarTrigger,
} from "@/components/ui/sidebar"
import { Spinner } from "@/components/ui/spinner"
import { Switch } from "@/components/ui/switch"
import { formatTime } from "@/lib/format"

const NAV_ITEMS = [
  { href: "/overview", label: "总览", icon: LayoutDashboardIcon },
  { href: "/online", label: "在线用户", icon: UsersIcon },
  { href: "/nodes", label: "集群节点", icon: ServerIcon },
  { href: "/conversations", label: "会话监控", icon: MessagesSquareIcon },
  { href: "/groups", label: "群聊管理", icon: UsersRoundIcon },
  { href: "/users", label: "用户管理", icon: UserRoundIcon },
  { href: "/events", label: "事件流", icon: ActivityIcon },
  { href: "/logs", label: "运行日志", icon: ScrollTextIcon },
  { href: "/rate-limit", label: "限流配置", icon: GaugeIcon },
]

function AppSidebar() {
  const { pathname } = useLocation()
  const { role, username, appId, appName, logout } = useAdminAuth()
  const displayName =
    username || (role === "admin" ? "admin" : appName || appId) || "未知账号"

  return (
    <Sidebar collapsible="icon">
      <SidebarHeader>
        <div className="flex items-center gap-2 px-2 py-1 group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:px-0">
          <div className="flex size-8 shrink-0 items-center justify-center rounded-xl bg-primary text-primary-foreground">
            <MessageSquareIcon className="size-4" />
          </div>
          <div className="flex min-w-0 flex-col group-data-[collapsible=icon]:hidden">
            <span className="truncate text-sm font-semibold">Aurosk IM</span>
            <span className="text-xs text-muted-foreground">IM 监控台</span>
          </div>
        </div>
      </SidebarHeader>
      <SidebarContent>
        <SidebarGroup>
          <SidebarGroupLabel>监控</SidebarGroupLabel>
          <SidebarGroupContent>
            <SidebarMenu>
              {NAV_ITEMS.map((item) => {
                const Icon = item.icon
                return (
                  <SidebarMenuItem key={item.href}>
                    <SidebarMenuButton
                      isActive={pathname === item.href}
                      tooltip={item.label}
                      render={<Link to={item.href} />}
                    >
                      <Icon />
                      <span>{item.label}</span>
                    </SidebarMenuButton>
                  </SidebarMenuItem>
                )
              })}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
      </SidebarContent>
      <SidebarFooter>
        <div className="flex items-center gap-2 px-2 py-1 group-data-[collapsible=icon]:flex-col group-data-[collapsible=icon]:px-0">
          <Avatar className="size-8 shrink-0">
            <AvatarFallback>{displayName.slice(0, 1).toUpperCase()}</AvatarFallback>
          </Avatar>
          <div className="flex min-w-0 flex-1 flex-col group-data-[collapsible=icon]:hidden">
            <span className="truncate text-sm font-medium" title={displayName}>
              {displayName}
            </span>
            <span className="text-xs text-muted-foreground">
              {role === "admin" ? "超级管理员" : "应用凭证"}
            </span>
          </div>
          <Button
            variant="ghost"
            size="icon-sm"
            onClick={logout}
            aria-label="退出登录"
            title="退出登录"
          >
            <LogOutIcon />
          </Button>
        </div>
      </SidebarFooter>
    </Sidebar>
  )
}

function TopBar() {
  const {
    role,
    appId,
    appName,
    apps,
    selectedApp,
    selectApp,
    autoRefresh,
    setAutoRefresh,
    triggerRefresh,
    lastUpdated,
  } = useAdminAuth()

  const selectItems = React.useMemo(
    () =>
      Object.fromEntries(
        apps.map((app) => [app.id, `${app.name || app.id} (${app.id})`])
      ),
    [apps]
  )

  return (
    <header className="sticky top-0 z-10 flex h-14 shrink-0 items-center gap-2 border-b bg-background/80 px-4 backdrop-blur">
      <SidebarTrigger className="-ml-1" />
      <Separator orientation="vertical" className="mr-1 data-[orientation=vertical]:h-4" />
      <div className="flex min-w-0 flex-1 items-center gap-2">
        {role === "admin" ? (
          <Select
            items={selectItems}
            value={selectedApp}
            onValueChange={(value) => selectApp(String(value ?? ""))}
          >
            <SelectTrigger className="w-56 max-w-full" aria-label="选择应用">
              <SelectValue placeholder="选择应用" />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                {apps.map((app) => (
                  <SelectItem key={app.id} value={app.id}>
                    {app.name || app.id} ({app.id})
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        ) : (
          <Badge variant="secondary" className="max-w-full">
            <AppWindowIcon data-icon="inline-start" />
            <span className="truncate">
              {appName && appName !== appId
                ? `${appName} (${appId})`
                : appId || "未知应用"}
            </span>
          </Badge>
        )}
      </div>
      <div className="flex items-center gap-2 sm:gap-3">
        <label className="flex items-center gap-2 text-xs text-muted-foreground">
          <Switch
            checked={autoRefresh}
            onCheckedChange={(checked) => setAutoRefresh(checked)}
          />
          <span className="hidden sm:inline">自动刷新</span>
        </label>
        <Button variant="outline" size="sm" onClick={triggerRefresh}>
          <RefreshCwIcon data-icon="inline-start" />
          刷新
        </Button>
        <span className="hidden text-xs text-muted-foreground lg:inline">
          {lastUpdated
            ? `最后更新：${formatTime(new Date(lastUpdated).toISOString())}`
            : "尚未更新"}
        </span>
      </div>
    </header>
  )
}

export function DashboardShell() {
  const { ready, token, activeAppId } = useAdminAuth()

  if (ready && !token) {
    return <Navigate to="/login" replace />
  }

  if (!ready || !token) {
    return (
      <div className="flex min-h-svh items-center justify-center gap-2 text-sm text-muted-foreground">
        <Spinner className="size-5" />
        <span>正在加载监控台...</span>
      </div>
    )
  }

  return (
    <SidebarProvider className="h-svh overflow-hidden">
      <AppSidebar />
      <SidebarInset className="min-h-0 overflow-hidden">
        <TopBar />
        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-auto p-4 md:p-6">
          <Outlet key={activeAppId} />
        </div>
      </SidebarInset>
    </SidebarProvider>
  )
}
