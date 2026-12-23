// aurosk-IM 服务端 API 客户端（Node.js / TypeScript）。
// 覆盖 /api/im/v1 下的全部服务端接口，统一错误类型、超时与幂等重试。

import {
  IMError,
  type EventsResponse,
  type IMClientOptions,
  type IMUID,
  type MuteRequest,
  type PullEventsParams,
  type PushResponse,
  type RateLimitConfig,
  type SendMessageResult,
  type SendSystemMessageOptions,
  type SystemMessageRequest,
  type TokenResponse,
  type UserProfile,
  type UserProfileResult,
} from './types';

const HEADER_APP_ID = 'X-App-Id';
const HEADER_APP_KEY = 'X-App-Key';
const HEADER_IDEMPOTENCY_KEY = 'Idempotency-Key';

const SERVER_PREFIX = '/api/im/v1';
const PATH_USERS = `${SERVER_PREFIX}/users`;
const PATH_MESSAGES_SYSTEM = `${SERVER_PREFIX}/messages/system`;
const PATH_PUSH = `${SERVER_PREFIX}/push`;
const PATH_BLOCKS = `${SERVER_PREFIX}/blocks`;
const PATH_MUTES = `${SERVER_PREFIX}/mutes`;
const PATH_RATE_LIMIT = `${SERVER_PREFIX}/config/rate-limit`;
const PATH_EVENTS = `${SERVER_PREFIX}/events`;
const PATH_HEALTH = `${SERVER_PREFIX}/health`;

const DEFAULT_TIMEOUT_MS = 10_000;
const DEFAULT_RETRIES = 2;
const DEFAULT_RETRY_DELAY_MS = 200;
const MAX_ERROR_BODY = 512;

interface Envelope<T> {
  code: number;
  msg?: string;
  data: T;
}

interface ExecuteResult {
  status: number;
  text: string;
}

interface RequestOptions {
  idempotencyKey?: string;
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function truncate(text: string): string {
  const s = text.trim();
  return s.length > MAX_ERROR_BODY ? `${s.slice(0, MAX_ERROR_BODY)}...` : s;
}

function encodeSegment(value: IMUID): string {
  return encodeURIComponent(String(value));
}

export class IMClient {
  private readonly baseURL: string;
  private readonly appID: string;
  private readonly appKey: string;
  private readonly timeoutMs: number;
  private readonly retries: number;
  private readonly retryDelayMs: number;
  private readonly fetchImpl: typeof fetch;
  private readonly extraHeaders: Record<string, string>;

  constructor(options: IMClientOptions) {
    if (!options || !options.baseURL) {
      throw new Error('IMClient: baseURL 不能为空');
    }
    this.baseURL = options.baseURL.replace(/\/+$/, '');
    this.appID = options.appID ?? '';
    this.appKey = options.appKey ?? '';
    this.timeoutMs = options.timeoutMs ?? DEFAULT_TIMEOUT_MS;
    this.retries = options.retries ?? DEFAULT_RETRIES;
    this.retryDelayMs = options.retryDelayMs ?? DEFAULT_RETRY_DELAY_MS;
    this.extraHeaders = { ...(options.headers ?? {}) };
    const fetchImpl = options.fetch ?? (typeof fetch !== 'undefined' ? fetch : undefined);
    if (!fetchImpl) {
      throw new Error('IMClient: 当前环境不支持 fetch，请通过 options.fetch 注入');
    }
    this.fetchImpl = fetchImpl;
  }

  // ---------- 底层请求 ----------

  private async execute(
    method: string,
    path: string,
    body: unknown,
    options: RequestOptions
  ): Promise<ExecuteResult> {
    const headers: Record<string, string> = {
      [HEADER_APP_ID]: this.appID,
      [HEADER_APP_KEY]: this.appKey,
      ...this.extraHeaders,
    };
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
    }
    if (options.idempotencyKey) {
      headers[HEADER_IDEMPOTENCY_KEY] = options.idempotencyKey;
    }

    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), this.timeoutMs);
    try {
      let res: Response;
      try {
        res = await this.fetchImpl(`${this.baseURL}${path}`, {
          method,
          headers,
          body: body !== undefined ? JSON.stringify(body) : undefined,
          signal: controller.signal,
        });
      } catch (err: unknown) {
        const e = err as { name?: string; message?: string } | undefined;
        if (e?.name === 'AbortError') {
          throw new IMError(`请求超时 (${this.timeoutMs}ms)`, -1, 0);
        }
        throw new IMError(`网络请求失败: ${e?.message ?? String(err)}`, -1, 0);
      }
      const text = await res.text();
      return { status: res.status, text };
    } finally {
      clearTimeout(timer);
    }
  }

  private parse<T>(method: string, path: string, status: number, text: string): T {
    let envelope: Envelope<T> | null = null;
    if (text.trim()) {
      try {
        envelope = JSON.parse(text) as Envelope<T>;
      } catch {
        envelope = null;
      }
    }

    if (status < 200 || status >= 300) {
      throw new IMError(
        envelope?.msg || `imclient: ${method} ${path} 返回状态码 ${status}: ${truncate(text)}`,
        envelope?.code ?? -1,
        status,
        text
      );
    }
    if (!text.trim()) {
      return undefined as T;
    }
    if (!envelope || typeof envelope !== 'object') {
      throw new IMError(
        `imclient: 解析 ${method} ${path} 响应失败: ${truncate(text)}`,
        -1,
        status,
        text
      );
    }
    if (envelope.code !== 0) {
      throw new IMError(
        envelope.msg || `imclient: ${method} ${path} 返回业务错误 code=${envelope.code}`,
        envelope.code ?? -1,
        status,
        text
      );
    }
    return envelope.data;
  }

  private async request<T>(
    method: string,
    path: string,
    body?: unknown,
    options: RequestOptions = {}
  ): Promise<T> {
    const idempotent =
      method === 'GET' || method === 'PUT' || method === 'DELETE' || Boolean(options.idempotencyKey);
    const maxAttempts = idempotent ? 1 + Math.max(0, this.retries) : 1;
    let lastError: unknown;
    for (let attempt = 0; attempt < maxAttempts; attempt++) {
      try {
        const { status, text } = await this.execute(method, path, body, options);
        return this.parse<T>(method, path, status, text);
      } catch (err) {
        lastError = err;
        const retryable = err instanceof IMError && err.retryable;
        if (!retryable || attempt === maxAttempts - 1) {
          throw err;
        }
        await sleep(this.retryDelayMs * 2 ** attempt);
      }
    }
    throw lastError;
  }

  // ---------- 3.1 同步用户资料 ----------

  async upsertUser(uid: IMUID, profile: UserProfile): Promise<UserProfileResult> {
    return this.request<UserProfileResult>(
      'PUT',
      `${PATH_USERS}/${encodeSegment(uid)}`,
      profile
    );
  }

  // ---------- 3.2 签发 / 吊销客户端 Token ----------

  async issueToken(uid: IMUID): Promise<TokenResponse> {
    return this.request<TokenResponse>('POST', `${PATH_USERS}/${encodeSegment(uid)}/token`);
  }

  /** 强制登出：递增 token_version 并断开该用户全部在线连接。 */
  async revokeToken(uid: IMUID): Promise<void> {
    await this.request<null>('POST', `${PATH_USERS}/${encodeSegment(uid)}/logout`);
  }

  // ---------- 3.3 发送系统消息 ----------

  async sendSystemMessage(
    req: SystemMessageRequest,
    options: SendSystemMessageOptions = {}
  ): Promise<SendMessageResult> {
    const idempotencyKey = options.idempotencyKey;
    return this.request<SendMessageResult>(
      'POST',
      PATH_MESSAGES_SYSTEM,
      req,
      idempotencyKey ? { idempotencyKey } : {}
    );
  }

  // ---------- 3.4 实时通知推送 ----------

  /** 向指定用户在线连接下发 notif 帧，返回是否已投递（离线返回 false，不持久化）。 */
  async push(uid: IMUID, payload?: unknown): Promise<boolean> {
    const body = { uid: String(uid), payload: payload === undefined ? {} : payload };
    const res = await this.request<PushResponse>('POST', PATH_PUSH, body);
    return Boolean(res?.delivered);
  }

  // ---------- 3.5 拉黑关系同步 ----------

  async setBlock(blocker: IMUID, blocked: IMUID): Promise<void> {
    await this.request<null>(
      'PUT',
      `${PATH_BLOCKS}/${encodeSegment(blocker)}/${encodeSegment(blocked)}`
    );
  }

  async deleteBlock(blocker: IMUID, blocked: IMUID): Promise<void> {
    await this.request<null>(
      'DELETE',
      `${PATH_BLOCKS}/${encodeSegment(blocker)}/${encodeSegment(blocked)}`
    );
  }

  // ---------- 3.6 禁言同步 ----------

  async setMute(uid: IMUID, req: MuteRequest): Promise<void> {
    await this.request<null>('PUT', `${PATH_MUTES}/${encodeSegment(uid)}`, req);
  }

  async deleteMute(uid: IMUID): Promise<void> {
    await this.request<null>('DELETE', `${PATH_MUTES}/${encodeSegment(uid)}`);
  }

  // ---------- 3.7 聊天限流配置 ----------

  async getRateLimitConfig(): Promise<RateLimitConfig> {
    return this.request<RateLimitConfig>('GET', PATH_RATE_LIMIT);
  }

  async updateRateLimitConfig(config: RateLimitConfig): Promise<RateLimitConfig> {
    return this.request<RateLimitConfig>('PUT', PATH_RATE_LIMIT, config);
  }

  // ---------- 3.8 事件拉取 ----------

  async pullEvents(params: PullEventsParams = {}): Promise<EventsResponse> {
    const query = new URLSearchParams();
    if (params.after !== undefined) query.set('after', String(params.after));
    if (params.limit !== undefined) query.set('limit', String(params.limit));
    const suffix = query.toString() ? `?${query.toString()}` : '';
    return this.request<EventsResponse>('GET', `${PATH_EVENTS}${suffix}`);
  }

  // ---------- 健康检查 ----------

  async health(): Promise<void> {
    const maxAttempts = 1 + Math.max(0, this.retries);
    let lastError: unknown;
    for (let attempt = 0; attempt < maxAttempts; attempt++) {
      try {
        const { status, text } = await this.execute('GET', PATH_HEALTH, undefined, {});
        if (status < 200 || status >= 300) {
          throw new IMError(
            `imclient: GET ${PATH_HEALTH} 返回状态码 ${status}: ${truncate(text)}`,
            -1,
            status,
            text
          );
        }
        if (!text.trim()) return;
        let parsed: unknown;
        try {
          parsed = JSON.parse(text);
        } catch {
          // 健康检查允许返回非统一响应包内容，2xx 即视为健康。
          return;
        }
        const env = parsed as Partial<Envelope<unknown>> | null;
        if (env && typeof env.code === 'number' && env.code !== 0) {
          throw new IMError(
            `imclient: ${PATH_HEALTH} 返回业务错误 code=${env.code} msg=${env.msg ?? ''}`,
            env.code,
            status,
            text
          );
        }
        return;
      } catch (err) {
        lastError = err;
        const retryable = err instanceof IMError && err.retryable;
        if (!retryable || attempt === maxAttempts - 1) {
          throw err;
        }
        await sleep(this.retryDelayMs * 2 ** attempt);
      }
    }
    throw lastError;
  }
}
