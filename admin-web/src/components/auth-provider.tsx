import * as React from "react"
import { useLocation } from "react-router-dom"

import {
  adminApi,
  clearStoredSession,
  getStoredAutoRefresh,
  persistSession,
  readStoredSession,
  setStoredAutoRefresh,
  type LoginPayload,
  type QueryParams,
  type StoredSession,
} from "@/lib/api"
import { AUTO_ROUTES, EMPTY_SESSION, normalizeSession } from "@/lib/auth"
import type { AdminAppInfo, AdminRole } from "@/lib/types"

interface AuthContextValue {
  ready: boolean
  token: string
  role: AdminRole | ""
  appId: string
  username: string
  appName: string
  selectedApp: string
  activeAppId: string
  apps: AdminAppInfo[]
  autoRefresh: boolean
  refreshTick: number
  lastUpdated: number | null
  login: (payload: LoginPayload) => Promise<void>
  logout: () => void
  selectApp: (appId: string) => void
  setAutoRefresh: (value: boolean) => void
  triggerRefresh: () => void
  markUpdated: () => void
  query: (extra?: QueryParams) => QueryParams
}

const AuthContext = React.createContext<AuthContextValue | null>(null)

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const { pathname } = useLocation()
  const [session, setSession] = React.useState<StoredSession>(
    () => readStoredSession() ?? EMPTY_SESSION
  )
  const [apps, setApps] = React.useState<AdminAppInfo[]>([])
  const [ready, setReady] = React.useState(
    () => !readStoredSession()?.token
  )
  const [autoRefresh, setAutoRefreshState] = React.useState(() =>
    getStoredAutoRefresh()
  )
  const [refreshTick, setRefreshTick] = React.useState(0)
  const [lastUpdated, setLastUpdated] = React.useState<number | null>(null)

  React.useEffect(() => {
    const stored = readStoredSession()
    if (!stored?.token) return
    let cancelled = false
    adminApi
      .getApps()
      .then((items) => {
        if (cancelled) return
        const next = normalizeSession(stored, items)
        setApps(items)
        setSession(next)
        persistSession(next)
      })
      .catch(() => {
        // 401 已由 api 层清理会话并跳转登录；其它错误保留当前会话由页面提示。
      })
      .finally(() => {
        if (!cancelled) setReady(true)
      })
    return () => {
      cancelled = true
    }
  }, [])

  const login = React.useCallback(async (payload: LoginPayload) => {
    const result = await adminApi.login(payload)
    let next: StoredSession = {
      token: result.token,
      role: result.role,
      appId: result.app_id,
      username: result.username,
      appName: result.role === "app" ? result.app_id : "",
      selectedApp: "",
    }
    let items: AdminAppInfo[]
    try {
      items = await adminApi.getApps()
    } catch {
      items = []
    }
    next = normalizeSession(next, items)
    persistSession(next)
    setApps(items)
    setSession(next)
    setRefreshTick(0)
    setLastUpdated(null)
    setReady(true)
  }, [])

  const logout = React.useCallback(() => {
    clearStoredSession()
    setSession(EMPTY_SESSION)
    setApps([])
    setLastUpdated(null)
    setRefreshTick(0)
  }, [])

  const selectApp = React.useCallback((appId: string) => {
    setSession((prev) => {
      const next = { ...prev, selectedApp: appId }
      persistSession(next)
      return next
    })
  }, [])

  const setAutoRefresh = React.useCallback((value: boolean) => {
    setAutoRefreshState(value)
    setStoredAutoRefresh(value)
  }, [])

  const triggerRefresh = React.useCallback(() => {
    setRefreshTick((tick) => tick + 1)
  }, [])

  const markUpdated = React.useCallback(() => {
    setLastUpdated(Date.now())
  }, [])

  const query = React.useCallback(
    (extra?: QueryParams): QueryParams => {
      const params: QueryParams = { ...(extra ?? {}) }
      if (session.role === "admin" && session.selectedApp) {
        params.app_id = session.selectedApp
      }
      return params
    },
    [session.role, session.selectedApp]
  )

  React.useEffect(() => {
    if (!session.token || !autoRefresh) return
    const timer = window.setInterval(() => {
      if (document.hidden) return
      if (AUTO_ROUTES.has(pathname)) {
        setRefreshTick((tick) => tick + 1)
      }
    }, 5000)
    return () => window.clearInterval(timer)
  }, [session.token, autoRefresh, pathname])

  const activeAppId =
    session.role === "admin" ? session.selectedApp : session.appId

  const value: AuthContextValue = {
    ready,
    token: session.token,
    role: session.role,
    appId: session.appId,
    username: session.username,
    appName: session.appName,
    selectedApp: session.selectedApp,
    activeAppId,
    apps,
    autoRefresh,
    refreshTick,
    lastUpdated,
    login,
    logout,
    selectApp,
    setAutoRefresh,
    triggerRefresh,
    markUpdated,
    query,
  }

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

export function useAdminAuth() {
  const context = React.useContext(AuthContext)
  if (!context) {
    throw new Error("useAdminAuth must be used within AuthProvider")
  }
  return context
}
