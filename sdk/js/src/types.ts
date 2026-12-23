// 独立 IM SDK 的类型定义，不依赖应用内部实现。

export type IMMode = 'legacy' | 'im';
export type IMUID = number | string;

export interface IMNotification {
  id: number;
  type: string;
  content: string;
  from_user_id: number;
  from_username?: string;
  from_nickname?: string;
  from_avatar?: string;
  target_type: string;
  target_id: number;
  is_read?: boolean;
  created_at?: string;
}

export interface IMSessionSync {
  unread_notification_count?: number;
  unread_notifications?: IMNotification[];
  has_more?: boolean;
}

export interface IMSession {
  mode: IMMode;
  im_base_url?: string;
  ws_url?: string;
  uid?: string;
  token?: string;
  expires_at?: string;
  sync?: IMSessionSync;
}

export interface IMConversation {
  id: number;
  type: 'direct' | 'group';
  peer_id: number;
  peer_name: string;
  peer_avatar: string;
  name?: string;
  avatar?: string;
  owner_uid?: number;
  member_count?: number;
  last_message: string;
  last_message_at: string;
  unread_count: number;
  online: boolean;
}

export interface IMMessage {
  id: number;
  conversation_id: number;
  sender_id: number;
  sender_name?: string;
  sender_avatar?: string;
  seq: number;
  type: string;
  message_type?: string;
  content: string;
  media_url: string;
  media_meta: Record<string, unknown>;
  recalled_at?: string;
  read_at?: string;
  created_at: string;
}

export interface IMMessageList {
  messages: IMMessage[];
  next_cursor: number;
  has_more: boolean;
}

export interface IMSendMessageInput {
  receiver_id?: IMUID;
  message_type: string;
  content: string;
  media_url?: string;
  media_meta?: Record<string, unknown>;
  client_msg_id?: string;
}

export interface IMSendMessageResult {
  message_id: number;
  conversation_id: number;
  seq: number;
  created_at: string;
  client_msg_id?: string;
}

export interface IMGroupMember {
  uid: number;
  nickname: string;
  avatar: string;
  role: string;
  unread: number;
  last_read_seq: number;
  joined_at: string;
}

export interface IMGroupDetail extends IMConversation {
  members: IMGroupMember[];
}

export interface IMCreateGroupInput {
  name: string;
  avatar?: string;
  member_ids: IMUID[];
}

export interface IMUpdateGroupInput {
  name?: string;
  avatar?: string;
}

export interface IMWSFrame<T = any> {
  type: string;
  payload: T;
}

export interface IMAckPayload {
  message_id: number;
  conversation_id: number;
  seq: number;
  created_at?: string;
  client_msg_id?: string;
}

export interface IMReadSyncPayload {
  conversation_id: number;
  reader_id: number;
  last_read_seq: number;
}

export interface IMRecallPayload {
  message_id: number;
  conversation_id: number;
}

export interface IMGroupEventPayload {
  type: string;
  group_id: number;
  operator_uid?: number;
  uid?: number;
  uids?: number[];
  role?: string;
  old_owner_uid?: number;
  owner_uid?: number;
  name?: string;
  avatar?: string;
  member_count?: number;
}

export type IMConnectionState =
  | 'idle'
  | 'connecting'
  | 'connected'
  | 'reconnecting'
  | 'disconnected';

export type IMListener = (frame: IMWSFrame) => void;
export type IMStateListener = (state: IMConnectionState) => void;

export interface IMClientOptions {
  /** 向主程序获取 IM 会话；force=true 时强制刷新 token。 */
  fetchSession: (force?: boolean) => Promise<IMSession>;
  onAuthError?: (error: IMError) => void;
  /** 便于测试或特殊运行环境替换 WebSocket 实现。 */
  WebSocketImpl?: typeof WebSocket;
  maxReconnectAttempts?: number;
}

export class IMError extends Error {
  code: number;
  status: number;

  constructor(message: string, code = -1, status = 0) {
    super(message);
    this.name = 'IMError';
    this.code = code;
    this.status = status;
  }
}
