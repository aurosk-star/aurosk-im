import {
  IMError,
  type IMClientOptions,
  type IMConnectionState,
  type IMConversation,
  type IMCreateGroupInput,
  type IMGroupDetail,
  type IMGroupMember,
  type IMListener,
  type IMMessage,
  type IMMessageList,
  type IMReadSyncPayload,
  type IMSendMessageInput,
  type IMSendMessageResult,
  type IMSession,
  type IMStateListener,
  type IMUpdateGroupInput,
  type IMWSFrame,
  type IMUID,
} from './types';

interface Envelope<T> {
  code: number;
  msg?: string;
  data: T;
}

interface RequestOptions {
  idempotencyKey?: string;
}

function toNumber(value: unknown): number {
  const n = Number(value);
  return Number.isFinite(n) ? n : 0;
}

function normalizeConversation(raw: any): IMConversation {
  const type = raw?.type === 'group' ? 'group' : 'direct';
  return {
    id: toNumber(raw?.id),
    type,
    peer_id: toNumber(raw?.peer_id),
    peer_name: raw?.peer_name ?? '',
    peer_avatar: raw?.peer_avatar ?? '',
    name: raw?.name || undefined,
    avatar: raw?.avatar || undefined,
    owner_uid: raw?.owner_uid !== undefined && raw?.owner_uid !== null && raw?.owner_uid !== ''
      ? toNumber(raw.owner_uid)
      : undefined,
    member_count: raw?.member_count ? toNumber(raw.member_count) : undefined,
    last_message: raw?.last_message ?? '',
    last_message_at: raw?.last_message_at ?? '',
    unread_count: toNumber(raw?.unread_count),
    online: Boolean(raw?.online),
  };
}

function normalizeMessage(raw: any): IMMessage {
  return {
    id: toNumber(raw?.id),
    conversation_id: toNumber(raw?.conversation_id),
    sender_id: toNumber(raw?.sender_id),
    sender_name: raw?.sender_name || undefined,
    sender_avatar: raw?.sender_avatar || undefined,
    seq: toNumber(raw?.seq),
    type: raw?.type || raw?.message_type || 'text',
    message_type: raw?.message_type || raw?.type || undefined,
    content: raw?.content ?? '',
    media_url: raw?.media_url ?? '',
    media_meta: raw?.media_meta && typeof raw.media_meta === 'object' ? raw.media_meta : {},
    recalled_at: raw?.recalled_at || '',
    read_at: raw?.read_at || '',
    created_at: raw?.created_at || '',
  };
}

function normalizeGroupMember(raw: any): IMGroupMember {
  return {
    uid: toNumber(raw?.uid),
    nickname: raw?.nickname ?? '',
    avatar: raw?.avatar ?? '',
    role: raw?.role ?? 'member',
    unread: toNumber(raw?.unread),
    last_read_seq: toNumber(raw?.last_read_seq),
    joined_at: raw?.joined_at ?? '',
  };
}

function normalizeGroupDetail(raw: any): IMGroupDetail {
  return {
    ...normalizeConversation(raw),
    type: 'group',
    members: Array.isArray(raw?.members) ? raw.members.map(normalizeGroupMember) : [],
  };
}

function sessionExpiringSoon(expiresAt?: string): boolean {
  if (!expiresAt) return false;
  const time = new Date(expiresAt).getTime();
  if (!Number.isFinite(time)) return false;
  return time <= Date.now() + 60_000;
}

/**
 * 独立 IM SDK：封装会话获取、REST 请求、WebSocket 连接与断线重连。
 * 通过 fetchSession 注入主程序会话接口，SDK 本身不依赖具体应用状态管理。
 */
export class IMClient {
  private options: IMClientOptions;
  private session: IMSession | null = null;
  private ws: WebSocket | null = null;
  private listeners = new Set<IMListener>();
  private stateListeners = new Set<IMStateListener>();
  private state: IMConnectionState = 'idle';
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private retryCount = 0;
  private manuallyClosed = false;

  constructor(options: IMClientOptions) {
    this.options = options;
  }

  /** 更新当前会话缓存（一般由会话管理模块调用）。 */
  setSession(session: IMSession | null) {
    this.session = session;
  }

  getSession(): IMSession | null {
    return this.session;
  }

  getState(): IMConnectionState {
    return this.state;
  }

  /** 确保拿到有效 IM 会话；legacy 模式返回 mode=legacy。 */
  async ensureSession(force = false): Promise<IMSession> {
    const cached = this.session;
    if (
      !force &&
      cached &&
      cached.mode === 'im' &&
      cached.token &&
      cached.im_base_url &&
      !sessionExpiringSoon(cached.expires_at)
    ) {
      return cached;
    }
    let next: IMSession;
    try {
      next = await this.options.fetchSession(force);
    } catch (err: any) {
      if (err instanceof IMError) throw err;
      throw new IMError(err?.message || '获取 IM 会话失败', -1, 0);
    }
    if (!next || !next.mode) {
      throw new IMError('获取 IM 会话失败', -1, 0);
    }
    if (next.mode === 'im') {
      if (!next.im_base_url || !next.token) {
        throw new IMError('IM 会话信息不完整', -1, 0);
      }
      next = { ...next, im_base_url: next.im_base_url.replace(/\/+$/, '') };
    }
    this.session = next;
    return next;
  }

  /** 退出登录或切换账号时重置会话与连接。 */
  reset() {
    this.disconnect();
    this.session = null;
    this.retryCount = 0;
  }

  private async request<T>(
    method: string,
    path: string,
    body?: unknown,
    options: RequestOptions = {}
  ): Promise<T> {
    let lastError: IMError | null = null;
    for (let attempt = 0; attempt < 2; attempt++) {
      const session = await this.ensureSession(attempt > 0);
      if (session.mode !== 'im' || !session.im_base_url || !session.token) {
        throw new IMError('IM 模式未启用', -1, 0);
      }
      const headers: Record<string, string> = {
        Authorization: `Bearer ${session.token}`,
      };
      if (body !== undefined) {
        headers['Content-Type'] = 'application/json';
      }
      if (options.idempotencyKey) {
        headers['Idempotency-Key'] = options.idempotencyKey;
      }
      const apiPath = path.startsWith('/api/') ? path : `/api/v1${path}`;
      let res: Response;
      try {
        res = await fetch(`${session.im_base_url}${apiPath}`, {
          method,
          headers,
          body: body !== undefined ? JSON.stringify(body) : undefined,
        });
      } catch {
        throw new IMError('网络请求失败，请检查网络后重试', -1, 0);
      }
      const text = await res.text();
      let envelope: Envelope<T> | null = null;
      if (text) {
        try {
          envelope = JSON.parse(text) as Envelope<T>;
        } catch {
          envelope = null;
        }
      }
      const unauthorized = res.status === 401 || envelope?.code === 1000;
      if (unauthorized && attempt === 0) {
        // token 过期或失效：强制刷新主程序会话后重试一次。
        lastError = new IMError(
          envelope?.msg || '登录状态已失效，请重新登录',
          envelope?.code ?? 1000,
          401
        );
        continue;
      }
      if (unauthorized) {
        const err = new IMError(
          envelope?.msg || '登录状态已失效，请重新登录',
          envelope?.code ?? 1000,
          401
        );
        this.options.onAuthError?.(err);
        throw err;
      }
      if (!res.ok || !envelope || envelope.code !== 0) {
        throw new IMError(
          envelope?.msg || `请求失败 (${res.status})`,
          envelope?.code ?? -1,
          res.status
        );
      }
      return envelope.data;
    }
    throw lastError ?? new IMError('登录状态已失效，请重新登录', 1000, 401);
  }

  // ---------- 会话与消息 ----------

  async listConversations(params: { limit?: number; offset?: number } = {}): Promise<IMConversation[]> {
    const query = new URLSearchParams();
    if (params.limit) query.set('limit', String(params.limit));
    if (params.offset) query.set('offset', String(params.offset));
    const suffix = query.toString() ? `?${query.toString()}` : '';
    const data = await this.request<any[]>('GET', `/conversations${suffix}`);
    return (data || []).map(normalizeConversation);
  }

  async enterConversation(peerID: IMUID): Promise<IMConversation> {
    const data = await this.request<any>('POST', '/conversations', { peer_id: peerID });
    return normalizeConversation(data);
  }

  async getMessages(
    convID: number,
    cursor = 0,
    pageSize = 50
  ): Promise<IMMessageList> {
    const data = await this.request<any>(
      'GET',
      `/conversations/${convID}/messages?cursor=${cursor}&page_size=${pageSize}`
    );
    return {
      messages: (data?.messages || []).map(normalizeMessage),
      next_cursor: toNumber(data?.next_cursor),
      has_more: Boolean(data?.has_more),
    };
  }

  async searchMessages(
    convID: number,
    keyword: string,
    cursor = 0,
    pageSize = 20
  ): Promise<IMMessageList> {
    const data = await this.request<any>(
      'GET',
      `/conversations/${convID}/messages/search?q=${encodeURIComponent(keyword)}&cursor=${cursor}&page_size=${pageSize}`
    );
    return {
      messages: (data?.messages || []).map(normalizeMessage),
      next_cursor: toNumber(data?.next_cursor),
      has_more: Boolean(data?.has_more),
    };
  }

  async sendMessage(
    convID: number,
    input: IMSendMessageInput,
    options: RequestOptions = {}
  ): Promise<IMSendMessageResult> {
    const body: Record<string, unknown> = {
      message_type: input.message_type,
      content: input.content ?? '',
      media_url: input.media_url ?? '',
      media_meta: input.media_meta ?? {},
    };
    if (input.receiver_id !== undefined && input.receiver_id !== null && input.receiver_id !== '') {
      body.receiver_id = input.receiver_id;
    }
    if (input.client_msg_id) {
      body.client_msg_id = input.client_msg_id;
    }
    const idempotencyKey = options.idempotencyKey || input.client_msg_id;
    const data = await this.request<any>(
      'POST',
      `/conversations/${convID}/messages`,
      body,
      { idempotencyKey }
    );
    return {
      message_id: toNumber(data?.message_id),
      conversation_id: toNumber(data?.conversation_id ?? convID),
      seq: toNumber(data?.seq),
      created_at: data?.created_at || '',
      client_msg_id: data?.client_msg_id || input.client_msg_id,
    };
  }

  async markRead(convID: number): Promise<void> {
    await this.request<null>('POST', `/conversations/${convID}/read`);
  }

  async recallMessage(convID: number, messageID: number): Promise<void> {
    await this.request<null>('POST', `/conversations/${convID}/messages/${messageID}/recall`);
  }

  // ---------- 群聊 ----------

  async listGroups(): Promise<IMConversation[]> {
    const data = await this.request<any[]>('GET', '/groups');
    return (data || []).map(normalizeConversation);
  }

  async createGroup(input: IMCreateGroupInput): Promise<IMGroupDetail> {
    const data = await this.request<any>('POST', '/groups', {
      name: input.name,
      avatar: input.avatar ?? '',
      member_ids: input.member_ids,
    });
    return normalizeGroupDetail(data);
  }

  async getGroup(groupID: number): Promise<IMGroupDetail> {
    const data = await this.request<any>('GET', `/groups/${groupID}`);
    return normalizeGroupDetail(data);
  }

  async updateGroup(groupID: number, input: IMUpdateGroupInput): Promise<IMGroupDetail> {
    const body: Record<string, unknown> = {};
    if (input.name !== undefined) body.name = input.name;
    if (input.avatar !== undefined) body.avatar = input.avatar;
    const data = await this.request<any>('PUT', `/groups/${groupID}`, body);
    return normalizeGroupDetail(data);
  }

  async addGroupMembers(groupID: number, uids: IMUID[]): Promise<IMGroupDetail> {
    const data = await this.request<any>('POST', `/groups/${groupID}/members`, { uids });
    return normalizeGroupDetail(data);
  }

  async removeGroupMember(groupID: number, uid: IMUID): Promise<IMGroupDetail> {
    const data = await this.request<any>('DELETE', `/groups/${groupID}/members/${uid}`);
    return normalizeGroupDetail(data);
  }

  async leaveGroup(groupID: number): Promise<void> {
    await this.request<null>('POST', `/groups/${groupID}/leave`);
  }

  /** 设置成员角色；role=owner 时转让群主。 */
  async setGroupMemberRole(groupID: number, uid: IMUID, role: string): Promise<IMGroupDetail> {
    const data = await this.request<any>('PUT', `/groups/${groupID}/members/${uid}/role`, { role });
    return normalizeGroupDetail(data);
  }

  // ---------- WebSocket ----------

  private setState(state: IMConnectionState) {
    if (this.state === state) return;
    this.state = state;
    this.stateListeners.forEach((listener) => {
      try {
        listener(state);
      } catch {}
    });
  }

  async connect(): Promise<void> {
    this.manuallyClosed = false;
    if (this.ws && (this.ws.readyState === 0 || this.ws.readyState === 1)) return;
    try {
      await this.openSocket(false);
    } catch {
      if (!this.manuallyClosed) {
        this.setState('reconnecting');
        this.scheduleReconnect();
      }
    }
  }

  private async openSocket(forceRefresh: boolean): Promise<void> {
    const session = await this.ensureSession(forceRefresh);
    if (session.mode !== 'im' || !session.ws_url || !session.token) {
      throw new IMError('IM 未启用', -1, 0);
    }
    if (this.manuallyClosed) return;
    const WSImpl: typeof WebSocket | undefined =
      this.options.WebSocketImpl || (typeof WebSocket !== 'undefined' ? WebSocket : undefined);
    if (!WSImpl) {
      throw new IMError('当前环境不支持 WebSocket', -1, 0);
    }
    this.setState(this.retryCount > 0 ? 'reconnecting' : 'connecting');
    const sep = session.ws_url.includes('?') ? '&' : '?';
    const ws = new WSImpl(`${session.ws_url}${sep}token=${encodeURIComponent(session.token)}`);
    this.ws = ws;
    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.retryCount = 0;
      this.setState('connected');
    };
    ws.onmessage = (event: any) => {
      if (this.ws !== ws) return;
      try {
        const frame = typeof event.data === 'string' ? JSON.parse(event.data) : event.data;
        if (!frame || typeof frame.type !== 'string') return;
        if (frame.type === 'ping') {
          this.send({ type: 'pong', payload: {} });
          return;
        }
        this.listeners.forEach((listener) => {
          try {
            listener(frame as IMWSFrame);
          } catch (err) {
            console.warn('[IM-SDK] listener error:', err);
          }
        });
      } catch {
        // 忽略无法解析的帧
      }
    };
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      if (this.manuallyClosed) {
        this.setState('disconnected');
        return;
      }
      this.setState('reconnecting');
      this.scheduleReconnect();
    };
    ws.onerror = () => {
      // onclose 会负责重连调度
    };
  }

  private scheduleReconnect() {
    this.clearReconnectTimer();
    const maxAttempts = this.options.maxReconnectAttempts ?? 12;
    if (this.manuallyClosed || this.retryCount >= maxAttempts) {
      if (!this.manuallyClosed) this.setState('disconnected');
      return;
    }
    const delay = Math.min(1500 * Math.pow(1.6, this.retryCount), 30_000);
    this.retryCount += 1;
    this.reconnectTimer = setTimeout(async () => {
      this.reconnectTimer = null;
      if (this.manuallyClosed) return;
      try {
        await this.openSocket(true);
      } catch {
        this.scheduleReconnect();
      }
    }, delay);
  }

  private clearReconnectTimer() {
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
  }

  disconnect() {
    this.manuallyClosed = true;
    this.clearReconnectTimer();
    if (this.ws) {
      const ws = this.ws;
      this.ws = null;
      try {
        ws.close();
      } catch {}
    }
    this.retryCount = 0;
    this.setState('disconnected');
  }

  send(frame: IMWSFrame): boolean {
    if (!this.ws || this.ws.readyState !== 1) return false;
    try {
      this.ws.send(JSON.stringify(frame));
      return true;
    } catch {
      return false;
    }
  }

  sendMessageFrame(input: IMSendMessageInput & { conversation_id?: number }): boolean {
    const payload: Record<string, unknown> = {
      message_type: input.message_type,
      content: input.content ?? '',
      media_url: input.media_url ?? '',
      media_meta: input.media_meta ?? {},
    };
    if (input.conversation_id) payload.conversation_id = input.conversation_id;
    if (input.receiver_id !== undefined && input.receiver_id !== null && input.receiver_id !== '') {
      payload.receiver_id = input.receiver_id;
    }
    if (input.client_msg_id) payload.client_msg_id = input.client_msg_id;
    return this.send({ type: 'message', payload });
  }

  markReadFrame(conversationID: number): boolean {
    return this.send({ type: 'read', payload: { conversation_id: conversationID } });
  }

  typingFrame(conversationID: number): boolean {
    return this.send({ type: 'typing', payload: { conversation_id: conversationID } });
  }

  recallFrame(conversationID: number, messageID: number): boolean {
    return this.send({
      type: 'recall',
      payload: { conversation_id: conversationID, message_id: messageID },
    });
  }

  subscribe(listener: IMListener): () => void {
    this.listeners.add(listener);
    return () => this.unsubscribe(listener);
  }

  unsubscribe(listener: IMListener) {
    this.listeners.delete(listener);
  }

  onStateChange(listener: IMStateListener): () => void {
    this.stateListeners.add(listener);
    return () => {
      this.stateListeners.delete(listener);
    };
  }
}

export type { IMReadSyncPayload };
