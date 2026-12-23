import type {
  AdminAppInfo,
  AdminConversationItem,
  AdminEventItem,
  AdminGroupDetail,
  AdminGroupItem,
  AdminLogsResponse,
  AdminLoginResponse,
  AdminMessagesResponse,
  AdminNodeInfo,
  AdminOnlineUserItem,
  AdminOverview,
  AdminRole,
  AdminUserItem,
  ApiEnvelope,
  ClusterSeed,
  ClusterSeedsResult,
  NodesResult,
  PagedResult,
  RateLimitConfig,
} from "@/lib/types"

const API_BASE = "/api/admin/v1"
const BASE_PATH = (import.meta.env.BASE_URL || "/").replace(/\/$/, "")

export const STORAGE_KEYS = {
  token: "aurosk_admin_token",
  role: "aurosk_admin_role",
  appId: "aurosk_admin_app_id",
  username: "aurosk_admin_username",
  appName: "aurosk_admin_app_name",
  selectedApp: "aurosk_admin_selected_app",
  autoRefresh: "aurosk_admin_auto_refresh",
} as const

export interface StoredSession {
  token: string
  role: AdminRole | ""
  appId: string
  username: string
  appName: string
  selectedApp: string
}

export type LoginPayload =
  | { username: string; password: string }
  | { app_id: string; app_key: string }

export type QueryParams = Record<string, string | number | undefined | null>

export class ApiError extends Error {
  status: number
  constructor(message: string, status: number) {
    super(message)
    this.name = "ApiError"
    this.status = status
  }
}

export function readStoredSession(): StoredSession | null {
  if (typeof window === "undefined") return null
  const token = window.localStorage.getItem(STORAGE_KEYS.token) ?? ""
  if (!token) return null
  const role = window.localStorage.getItem(STORAGE_KEYS.role)
  return {
    token,
    role: role === "admin" || role === "app" ? role : "",
    appId: window.localStorage.getItem(STORAGE_KEYS.appId) ?? "",
    username: window.localStorage.getItem(STORAGE_KEYS.username) ?? "",
    appName: window.localStorage.getItem(STORAGE_KEYS.appName) ?? "",
    selectedApp: window.localStorage.getItem(STORAGE_KEYS.selectedApp) ?? "",
  }
}

export function persistSession(session: StoredSession) {
  if (typeof window === "undefined") return
  window.localStorage.setItem(STORAGE_KEYS.token, session.token)
  window.localStorage.setItem(STORAGE_KEYS.role, session.role)
  window.localStorage.setItem(STORAGE_KEYS.appId, session.appId)
  window.localStorage.setItem(STORAGE_KEYS.username, session.username)
  window.localStorage.setItem(STORAGE_KEYS.appName, session.appName)
  window.localStorage.setItem(STORAGE_KEYS.selectedApp, session.selectedApp)
}

export function clearStoredSession() {
  if (typeof window === "undefined") return
  window.localStorage.removeItem(STORAGE_KEYS.token)
  window.localStorage.removeItem(STORAGE_KEYS.role)
  window.localStorage.removeItem(STORAGE_KEYS.appId)
  window.localStorage.removeItem(STORAGE_KEYS.username)
  window.localStorage.removeItem(STORAGE_KEYS.appName)
  window.localStorage.removeItem(STORAGE_KEYS.selectedApp)
}

export function getStoredAutoRefresh(): boolean {
  if (typeof window === "undefined") return true
  return window.localStorage.getItem(STORAGE_KEYS.autoRefresh) !== "0"
}

export function setStoredAutoRefresh(value: boolean) {
  if (typeof window === "undefined") return
  window.localStorage.setItem(STORAGE_KEYS.autoRefresh, value ? "1" : "0")
}

async function request<T>(
  path: string,
  options: {
    method?: string
    query?: QueryParams
    body?: unknown
  } = {}
): Promise<T> {
  const { method = "GET", query, body } = options
  let url = `${API_BASE}${path}`
  if (query) {
    const params = new URLSearchParams()
    for (const [key, value] of Object.entries(query)) {
      if (value === undefined || value === null || value === "") continue
      params.set(key, String(value))
    }
    const qs = params.toString()
    if (qs) url += `?${qs}`
  }
  const headers: Record<string, string> = {}
  const token =
    typeof window !== "undefined"
      ? window.localStorage.getItem(STORAGE_KEYS.token)
      : null
  if (token) headers.Authorization = `Bearer ${token}`
  const init: RequestInit = { method, headers }
  if (body !== undefined) {
    headers["Content-Type"] = "application/json"
    init.body = JSON.stringify(body)
  }

  let response: Response
  try {
    response = await fetch(url, init)
  } catch {
    throw new ApiError("网络请求失败，请检查服务是否可用", 0)
  }
  const text = await response.text()
  let payload: ApiEnvelope<T> | null = null
  if (text) {
    try {
      payload = JSON.parse(text) as ApiEnvelope<T>
    } catch {
      payload = null
    }
  }
  if (response.status === 401) {
    clearStoredSession()
    if (
      typeof window !== "undefined" &&
      !window.location.pathname.startsWith(`${BASE_PATH}/login`)
    ) {
      window.location.assign(`${BASE_PATH}/login`)
    }
    throw new ApiError(payload?.msg ?? "登录已过期，请重新登录", 401)
  }
  if (!response.ok) {
    throw new ApiError(
      payload?.msg ?? `请求失败（HTTP ${response.status}）`,
      response.status
    )
  }
  if (!payload || typeof payload !== "object") {
    throw new ApiError("服务响应格式错误", response.status)
  }
  if (payload.code !== 0) {
    throw new ApiError(payload.msg || "请求失败", response.status)
  }
  return payload.data
}

export const adminApi = {
  login(payload: LoginPayload) {
    return request<AdminLoginResponse>("/login", {
      method: "POST",
      body: payload,
    })
  },
  getApps() {
    return request<{ items: AdminAppInfo[] }>("/apps").then(
      (data) => data.items ?? []
    )
  },
  getOverview(query: QueryParams) {
    return request<AdminOverview>("/overview", { query })
  },
  getOnlineUsers(
    query: QueryParams & { q?: string; limit?: number; offset?: number }
  ) {
    return request<PagedResult<AdminOnlineUserItem>>("/online-users", {
      query,
    })
  },
  getNodes() {
    return request<NodesResult>("/nodes")
  },
  getClusterSeeds() {
    return request<ClusterSeedsResult>("/cluster/seeds")
  },
  addClusterSeed(address: string) {
    return request<ClusterSeed>("/cluster/seeds", {
      method: "POST",
      body: { address },
    })
  },
  deleteClusterSeed(address: string) {
    return request<{ address: string; deleted: boolean }>("/cluster/seeds", {
      method: "DELETE",
      query: { address },
    })
  },
  getConversations(
    query: QueryParams & { uid?: string; limit?: number; offset?: number }
  ) {
    return request<PagedResult<AdminConversationItem>>("/conversations", {
      query,
    })
  },
  getMessages(
    conversationId: number,
    query: QueryParams & { cursor?: number; page_size?: number }
  ) {
    return request<AdminMessagesResponse>(
      `/conversations/${encodeURIComponent(String(conversationId))}/messages`,
      { query }
    )
  },
  getLogs(
    query: QueryParams & {
      level?: string
      q?: string
      limit?: number
      offset?: number
    }
  ) {
    return request<AdminLogsResponse>("/logs", { query })
  },
  getGroups(query: QueryParams & { q?: string; limit?: number; offset?: number }) {
    return request<PagedResult<AdminGroupItem>>("/groups", { query })
  },
  getGroup(groupId: number) {
    return request<AdminGroupDetail>(
      `/groups/${encodeURIComponent(String(groupId))}`
    )
  },
  updateGroup(
    groupId: number,
    body: { name?: string; avatar?: string },
    query?: QueryParams
  ) {
    return request<AdminGroupDetail>(
      `/groups/${encodeURIComponent(String(groupId))}`,
      { method: "PUT", query, body }
    )
  },
  removeGroupMember(groupId: number, uid: string, query?: QueryParams) {
    return request<AdminGroupDetail>(
      `/groups/${encodeURIComponent(String(groupId))}/members/${encodeURIComponent(uid)}`,
      { method: "DELETE", query }
    )
  },
  deleteGroup(groupId: number, query?: QueryParams) {
    return request<null>(
      `/groups/${encodeURIComponent(String(groupId))}`,
      { method: "DELETE", query }
    )
  },
  getUsers(query: QueryParams & { q?: string; limit?: number; offset?: number }) {
    return request<PagedResult<AdminUserItem>>("/users", { query })
  },
  getEvents(query: QueryParams & { limit?: number }) {
    return request<{ items: AdminEventItem[] }>("/events", { query }).then(
      (data) => data.items ?? []
    )
  },
  getRateLimit(query: QueryParams) {
    return request<RateLimitConfig>("/rate-limit", { query })
  },
  updateRateLimit(query: QueryParams, body: RateLimitConfig) {
    return request<RateLimitConfig>("/rate-limit", {
      method: "PUT",
      query,
      body,
    })
  },
}

export type { AdminNodeInfo }
