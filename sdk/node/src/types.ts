// aurosk-IM 服务端 API（/api/im/v1）类型定义。

export type IMUID = string | number;

/** 同步用户资料请求体。 */
export interface UserProfile {
  nickname?: string;
  avatar?: string;
  status?: string;
}

/** 同步用户资料返回。 */
export interface UserProfileResult {
  uid: string;
  nickname: string;
  avatar: string;
  status: string;
}

/** 签发客户端 token 返回。 */
export interface TokenResponse {
  token: string;
  expires_at: string;
}

/** 发送系统消息请求体。 */
export interface SystemMessageRequest {
  from_uid?: string;
  to_uid: string;
  type?: string;
  content?: string;
  media_url?: string;
  media_meta?: Record<string, unknown>;
}

/** 发送消息结果。 */
export interface SendMessageResult {
  message_id: number;
  conversation_id: number;
  seq: number;
  created_at: string;
  client_msg_id: string;
}

/** 实时推送结果。 */
export interface PushResponse {
  delivered: boolean;
}

/** 禁言请求体。 */
export interface MuteRequest {
  muted_until: string;
  reason?: string;
}

/** 聊天限流配置。 */
export interface RateLimitConfig {
  per_minute: number;
  per_day: number;
}

/** 事件流中的单条事件。 */
export interface IMEvent {
  id: number;
  type: string;
  payload: Record<string, unknown>;
  created_at: string;
}

/** 事件拉取结果。 */
export interface EventsResponse {
  events: IMEvent[];
  next_cursor: number;
  has_more: boolean;
}

/** 拉取事件参数。 */
export interface PullEventsParams {
  after?: number;
  limit?: number;
}

/** 系统消息发送选项。 */
export interface SendSystemMessageOptions {
  idempotencyKey?: string;
}

/** IMClient 配置项。 */
export interface IMClientOptions {
  /** IM 服务地址，如 http://127.0.0.1:8081 或 https://im.example.com */
  baseURL: string;
  /** 应用 ID，对应请求头 X-App-Id */
  appID: string;
  /** 应用密钥，对应请求头 X-App-Key */
  appKey: string;
  /** 单次请求超时时间（毫秒），默认 10000 */
  timeoutMs?: number;
  /** 幂等请求（GET/PUT/DELETE 及带 Idempotency-Key 的 POST）失败重试次数，默认 2 */
  retries?: number;
  /** 重试基础延迟（毫秒），按指数退避，默认 200 */
  retryDelayMs?: number;
  /** 自定义 fetch 实现，便于测试或特殊运行环境 */
  fetch?: typeof fetch;
  /** 附加到每个请求的请求头 */
  headers?: Record<string, string>;
}

/** 统一错误类型：status 为 HTTP 状态码（网络错误/超时为 0），code 为业务码。 */
export class IMError extends Error {
  readonly code: number;
  readonly status: number;
  readonly body?: string;

  constructor(message: string, code = -1, status = 0, body?: string) {
    super(message);
    this.name = 'IMError';
    this.code = code;
    this.status = status;
    this.body = body;
  }

  /** 是否适合重试：网络错误/超时、429、5xx。 */
  get retryable(): boolean {
    return this.status === 0 || this.status === 429 || this.status >= 500;
  }
}
