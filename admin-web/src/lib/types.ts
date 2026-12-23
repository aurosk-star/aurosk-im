export type AdminRole = "admin" | "app"

export interface ApiEnvelope<T> {
  code: number
  msg: string
  data: T
}

export interface RateLimitConfig {
  per_minute: number
  per_day: number
}

export interface AdminLoginResponse {
  token: string
  expires_at: string
  role: AdminRole
  app_id: string
  username: string
}

export interface AdminAppInfo {
  id: string
  name: string
  disabled: boolean
  created_at: string
  rate_limit: RateLimitConfig
}

export interface DayCount {
  date: string
  count: number
}

export interface AdminStats {
  online_users: number
  local_connections: number
  cluster_connections: number
  online_nodes: number
  total_nodes: number
  total_users: number
  total_conversations: number
  total_messages: number
  messages_today: number
  messages_last_24h: number
}

export interface AdminRuntime {
  goroutines: number
  heap_alloc_mb: number
  heap_sys_mb: number
  num_gc: number
  go_version: string
  uptime_seconds: number
  instance_id: string
  started_at: string
  version: string
}

export interface AdminDependency {
  ok: boolean
  latency_ms: number
}

export interface AdminOverview {
  app: AdminAppInfo
  stats: AdminStats
  trend: DayCount[]
  runtime: AdminRuntime
  dependencies: {
    mongo: AdminDependency
  }
  nodes: {
    total: number
    alive: number
  }
}

export interface AdminOnlineUserItem {
  app_id: string
  uid: string
  nickname: string
  avatar: string
  instances: string[]
  local: boolean
}

export interface AdminNodeInfo {
  instance_id: string
  status: "alive" | "stale"
  started_at: string
  last_heartbeat: string
  online_connections: number
  public_url: string
  grpc_address?: string
  gossip_address?: string
  hostname: string
  local: boolean
  version: string
}

export interface ClusterSeed {
  address: string
  created_by: string
  created_at: string
}

export interface ClusterSeedsResult {
  items: ClusterSeed[]
  total: number
}

export interface AdminConversationItem {
  id: number
  app_id: string
  type: "direct" | "group"
  name: string
  avatar: string
  owner_uid: string
  member_count: number
  user_a_uid: string
  user_a_name: string
  user_b_uid: string
  user_b_name: string
  last_message: string
  last_message_at: string
  last_seq: number
  user_a_unread: number
  user_b_unread: number
  user_a_last_read_seq: number
  user_b_last_read_seq: number
  created_at: string
  updated_at: string
}

export interface AdminGroupItem {
  id: number
  app_id: string
  name: string
  avatar: string
  owner_uid: string
  owner_name: string
  member_count: number
  last_message: string
  last_message_at: string
  last_seq: number
  created_at: string
  updated_at: string
}

export interface AdminGroupMember {
  uid: string
  nickname: string
  avatar: string
  role: string
  unread: number
  last_read_seq: number
  joined_at: string
}

export interface AdminGroupDetail extends AdminGroupItem {
  members: AdminGroupMember[]
}

export interface AdminUserItem {
  uid: string
  nickname: string
  avatar: string
  status: string
  created_at: string
  updated_at: string
}

export interface AdminLogEntry {
  id: number
  time: string
  level: "debug" | "info" | "warn" | "error" | string
  message: string
  attrs?: Record<string, unknown>
}

export interface AdminLogsResponse {
  items: AdminLogEntry[]
  total: number
}

export interface AdminEventItem {
  id: number
  type: string
  payload: Record<string, unknown>
  created_at: string
}

export interface AdminMessageItem {
  id: number
  conversation_id: number
  sender_id: string | number
  seq: number
  type: string
  content: string
  media_url: string
  media_meta: Record<string, unknown>
  recalled_at?: string
  read_at?: string
  created_at: string
}

export interface AdminMessagesResponse {
  messages: AdminMessageItem[]
  next_cursor: number
  has_more: boolean
}

export interface PagedResult<T> {
  items: T[]
  total: number
}

export interface NodesResult {
  items: AdminNodeInfo[]
  total: number
  alive: number
}
