import test from 'node:test';
import assert from 'node:assert/strict';
import { IMClient, IMError } from '../dist/index.js';

function makeSession(overrides = {}) {
  return {
    mode: 'im',
    im_base_url: 'https://im.example.com/',
    ws_url: 'wss://im.example.com/ws',
    uid: '1001',
    token: 'tok-1',
    expires_at: new Date(Date.now() + 3600_000).toISOString(),
    ...overrides,
  };
}

function jsonResponse(body, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    text: async () => JSON.stringify(body),
  };
}

function withFetch(handler) {
  const original = globalThis.fetch;
  const calls = [];
  globalThis.fetch = async (url, init = {}) => {
    calls.push({ url, init });
    return handler(url, init);
  };
  return {
    calls,
    restore: () => {
      globalThis.fetch = original;
    },
  };
}

test('ensureSession 缓存会话并去掉尾部斜杠，force 时重新获取', async () => {
  let fetchCount = 0;
  const client = new IMClient({
    fetchSession: async () => {
      fetchCount += 1;
      return makeSession();
    },
  });
  const s1 = await client.ensureSession();
  assert.equal(s1.im_base_url, 'https://im.example.com');
  const s2 = await client.ensureSession();
  assert.equal(s2, s1);
  assert.equal(fetchCount, 1);
  await client.ensureSession(true);
  assert.equal(fetchCount, 2);
});

test('ensureSession 校验会话完整性', async () => {
  const client = new IMClient({ fetchSession: async () => ({ mode: 'im', token: 'x' }) });
  await assert.rejects(() => client.ensureSession(), (err) => err instanceof IMError && err.message.includes('不完整'));
  const legacy = new IMClient({ fetchSession: async () => ({ mode: 'legacy' }) });
  assert.equal((await legacy.ensureSession()).mode, 'legacy');
});

test('listConversations 归一化字段并携带 Bearer token', async () => {
  const mock = withFetch(async (url, init) => {
    assert.equal(url, 'https://im.example.com/api/v1/conversations?limit=10');
    assert.equal(init.headers.Authorization, 'Bearer tok-1');
    return jsonResponse({
      code: 0,
      data: [{ id: '7', type: 'group', peer_id: '3', name: '群', member_count: '5', unread_count: '2', online: true }],
    });
  });
  try {
    const client = new IMClient({ fetchSession: async () => makeSession() });
    const list = await client.listConversations({ limit: 10 });
    assert.equal(list.length, 1);
    assert.equal(list[0].id, 7);
    assert.equal(list[0].type, 'group');
    assert.equal(list[0].member_count, 5);
    assert.equal(list[0].unread_count, 2);
    assert.equal(list[0].online, true);
  } finally {
    mock.restore();
  }
});

test('sendMessage 携带 Idempotency-Key 与 client_msg_id', async () => {
  const mock = withFetch(async (url, init) => {
    assert.equal(url, 'https://im.example.com/api/v1/conversations/9/messages');
    assert.equal(init.method, 'POST');
    assert.equal(init.headers['Idempotency-Key'], 'c-1');
    const body = JSON.parse(init.body);
    assert.equal(body.receiver_id, 2002);
    assert.equal(body.client_msg_id, 'c-1');
    return jsonResponse({ code: 0, data: { message_id: '11', conversation_id: '9', seq: '4', created_at: 't' } });
  });
  try {
    const client = new IMClient({ fetchSession: async () => makeSession() });
    const res = await client.sendMessage(9, {
      receiver_id: 2002,
      message_type: 'text',
      content: 'hi',
      client_msg_id: 'c-1',
    });
    assert.equal(res.message_id, 11);
    assert.equal(res.seq, 4);
  } finally {
    mock.restore();
  }
});

test('401 时强制刷新会话并重试一次，再次 401 触发 onAuthError', async () => {
  let fetchCount = 0;
  let authErrors = 0;
  const mock = withFetch(async (url, init) => {
    if (init.headers.Authorization === 'Bearer tok-new') {
      return jsonResponse({ code: 0, data: [] });
    }
    return jsonResponse({ code: 1000, msg: '未认证' }, 401);
  });
  try {
    const client = new IMClient({
      fetchSession: async () => {
        fetchCount += 1;
        return fetchCount === 1 ? makeSession() : makeSession({ token: 'tok-new' });
      },
      onAuthError: () => {
        authErrors += 1;
      },
    });
    const list = await client.listConversations();
    assert.deepEqual(list, []);
    assert.equal(fetchCount, 2);
    assert.equal(authErrors, 0);

    const client2 = new IMClient({
      fetchSession: async () => makeSession(),
      onAuthError: () => {
        authErrors += 1;
      },
    });
    await assert.rejects(() => client2.listConversations(), (err) => err instanceof IMError && err.status === 401);
    assert.equal(authErrors, 1);
  } finally {
    mock.restore();
  }
});

class FakeWebSocket {
  static instances = [];
  constructor(url, protocols) {
    this.url = url;
    this.protocols = protocols;
    this.readyState = 0;
    this.sent = [];
    this.closed = false;
    FakeWebSocket.instances.push(this);
  }
  send(data) {
    this.sent.push(data);
  }
  close() {
    this.closed = true;
    this.readyState = 3;
  }
  open() {
    this.readyState = 1;
    this.onopen?.();
  }
  message(data) {
    this.onmessage?.({ data: typeof data === 'string' ? data : JSON.stringify(data) });
  }
}

test('WebSocket 连接、ping/pong、消息分发与断开', async () => {
  FakeWebSocket.instances = [];
  const client = new IMClient({
    fetchSession: async () => makeSession(),
    WebSocketImpl: FakeWebSocket,
  });
  const states = [];
  client.onStateChange((s) => states.push(s));
  const frames = [];
  const unsubscribe = client.subscribe((f) => frames.push(f));

  await client.connect();
  const ws = FakeWebSocket.instances[0];
  assert.equal(ws.url, 'wss://im.example.com/ws');
  assert.deepEqual(ws.protocols, ['heart-im', 'token.tok-1']);
  ws.open();
  assert.equal(client.getState(), 'connected');
  assert.deepEqual(states, ['connecting', 'connected']);

  ws.message({ type: 'ping', payload: {} });
  assert.deepEqual(JSON.parse(ws.sent[0]), { type: 'pong', payload: {} });

  ws.message({ type: 'message', payload: { content: 'hello' } });
  assert.equal(frames.length, 1);
  assert.equal(frames[0].payload.content, 'hello');

  assert.equal(client.sendMessageFrame({ conversation_id: 1, message_type: 'text', content: 'x' }), true);
  assert.equal(client.markReadFrame(1), true);
  assert.equal(client.typingFrame(1), true);
  assert.equal(client.recallFrame(1, 2), true);

  unsubscribe();
  client.disconnect();
  assert.equal(ws.closed, true);
  assert.equal(client.getState(), 'disconnected');
  assert.equal(client.send({ type: 'x', payload: {} }), false);
});

test('reset 清空会话并断开连接', async () => {
  FakeWebSocket.instances = [];
  const client = new IMClient({
    fetchSession: async () => makeSession(),
    WebSocketImpl: FakeWebSocket,
  });
  await client.ensureSession();
  await client.connect();
  client.reset();
  assert.equal(client.getSession(), null);
  assert.equal(client.getState(), 'disconnected');
});
