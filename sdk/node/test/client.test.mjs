import { test } from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { IMClient, IMError } = require('../dist/index.js');

async function startServer(handler) {
  const requests = [];
  const server = http.createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => (body += chunk));
    req.on('end', () => {
      const record = { method: req.method, url: req.url, headers: req.headers, body };
      requests.push(record);
      handler(record, res, requests.length);
    });
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address();
  return {
    url: `http://127.0.0.1:${port}`,
    requests,
    close: () =>
      new Promise((resolve) => {
        server.closeAllConnections?.();
        server.close(resolve);
      }),
  };
}

function json(res, status, payload) {
  res.writeHead(status, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify(payload));
}

function makeClient(url, extra = {}) {
  return new IMClient({
    baseURL: url,
    appID: 'app-1',
    appKey: 'key-1',
    retryDelayMs: 1,
    ...extra,
  });
}

test('upsertUser 发送鉴权头、编码路径并解析响应', async () => {
  const srv = await startServer((req, res) => {
    json(res, 200, {
      code: 0,
      msg: 'ok',
      data: { uid: 'user/1', nickname: '张三', avatar: 'a.png', status: 'active' },
    });
  });
  try {
    const client = makeClient(`${srv.url}/`);
    const res = await client.upsertUser('user/1', { nickname: '张三', avatar: 'a.png' });
    assert.equal(res.uid, 'user/1');
    assert.equal(srv.requests[0].method, 'PUT');
    assert.equal(srv.requests[0].url, '/api/im/v1/users/user%2F1');
    assert.equal(srv.requests[0].headers['x-app-id'], 'app-1');
    assert.equal(srv.requests[0].headers['x-app-key'], 'key-1');
    assert.equal(srv.requests[0].headers['content-type'], 'application/json');
    assert.deepEqual(JSON.parse(srv.requests[0].body), { nickname: '张三', avatar: 'a.png' });
  } finally {
    await srv.close();
  }
});

test('issueToken 与 revokeToken', async () => {
  const srv = await startServer((req, res) => {
    if (req.url.endsWith('/token')) {
      json(res, 200, { code: 0, data: { token: 't', expires_at: '2026-01-03T15:04:05Z' } });
    } else {
      json(res, 200, { code: 0, data: null });
    }
  });
  try {
    const client = makeClient(srv.url);
    const token = await client.issueToken('123');
    assert.equal(token.token, 't');
    assert.equal(srv.requests[0].method, 'POST');
    assert.equal(srv.requests[0].url, '/api/im/v1/users/123/token');
    await client.revokeToken('123');
    assert.equal(srv.requests[1].method, 'POST');
    assert.equal(srv.requests[1].url, '/api/im/v1/users/123/logout');
  } finally {
    await srv.close();
  }
});

test('sendSystemMessage 携带 Idempotency-Key', async () => {
  const srv = await startServer((req, res) => {
    json(res, 200, {
      code: 0,
      data: { message_id: 1, conversation_id: 2, seq: 3, created_at: 'now', client_msg_id: '' },
    });
  });
  try {
    const client = makeClient(srv.url);
    const res = await client.sendSystemMessage(
      { from_uid: 'system', to_uid: '1001', content: 'hi' },
      { idempotencyKey: 'idem-1' }
    );
    assert.equal(res.message_id, 1);
    assert.equal(srv.requests[0].url, '/api/im/v1/messages/system');
    assert.equal(srv.requests[0].headers['idempotency-key'], 'idem-1');
    assert.equal(JSON.parse(srv.requests[0].body).to_uid, '1001');
  } finally {
    await srv.close();
  }
});

test('push 返回 delivered，空 payload 发送 {}', async () => {
  const srv = await startServer((req, res) => {
    json(res, 200, { code: 0, data: { delivered: req.url === '/api/im/v1/push' && JSON.parse(req.body || '{}').uid === 'u1' } });
  });
  try {
    const client = makeClient(srv.url);
    const delivered = await client.push('u1');
    assert.equal(delivered, true);
    assert.deepEqual(JSON.parse(srv.requests[0].body), { uid: 'u1', payload: {} });
  } finally {
    await srv.close();
  }
});

test('setBlock / deleteBlock / setMute / deleteMute 路径编码', async () => {
  const srv = await startServer((req, res) => json(res, 200, { code: 0, data: null }));
  try {
    const client = makeClient(srv.url);
    await client.setBlock('a/1', 'b 2');
    await client.deleteBlock('a/1', 'b 2');
    await client.setMute('u 3', { muted_until: '2026-01-03T00:00:00Z', reason: 'x' });
    await client.deleteMute('u 3');
    assert.equal(srv.requests[0].url, '/api/im/v1/blocks/a%2F1/b%202');
    assert.equal(srv.requests[0].method, 'PUT');
    assert.equal(srv.requests[1].url, '/api/im/v1/blocks/a%2F1/b%202');
    assert.equal(srv.requests[1].method, 'DELETE');
    assert.equal(srv.requests[2].url, '/api/im/v1/mutes/u%203');
    assert.deepEqual(JSON.parse(srv.requests[2].body), {
      muted_until: '2026-01-03T00:00:00Z',
      reason: 'x',
    });
    assert.equal(srv.requests[3].method, 'DELETE');
  } finally {
    await srv.close();
  }
});

test('限流配置读写与事件拉取', async () => {
  const srv = await startServer((req, res) => {
    if (req.url.startsWith('/api/im/v1/config/rate-limit')) {
      if (req.method === 'PUT') {
        json(res, 200, { code: 0, data: JSON.parse(req.body || '{}') });
      } else {
        json(res, 200, { code: 0, data: { per_minute: 30, per_day: 500 } });
      }
    } else {
      json(res, 200, {
        code: 0,
        data: { events: [], next_cursor: 42, has_more: false },
      });
    }
  });
  try {
    const client = makeClient(srv.url);
    const cfg = await client.getRateLimitConfig();
    assert.equal(cfg.per_minute, 30);
    const updated = await client.updateRateLimitConfig({ per_minute: 10, per_day: 0 });
    assert.equal(updated.per_day, 0);
    assert.equal(srv.requests[1].method, 'PUT');
    const events = await client.pullEvents({ after: 42, limit: 7 });
    assert.equal(events.next_cursor, 42);
    assert.equal(srv.requests[2].url, '/api/im/v1/events?after=42&limit=7');
    await client.pullEvents();
    assert.equal(srv.requests[3].url, '/api/im/v1/events');
  } finally {
    await srv.close();
  }
});

test('health 接受非统一响应包', async () => {
  const srv = await startServer((req, res) => json(res, 200, { status: 'ok', mongo: 'ok' }));
  try {
    const client = makeClient(srv.url);
    await client.health();
    assert.equal(srv.requests[0].url, '/api/im/v1/health');
  } finally {
    await srv.close();
  }
});

test('业务错误抛出 IMError 并保留 code/status', async () => {
  const srv = await startServer((req, res) => json(res, 200, { code: 1002, msg: '参数错误' }));
  try {
    const client = makeClient(srv.url, { retries: 0 });
    await assert.rejects(
      () => client.issueToken('u1'),
      (err) => {
        assert.ok(err instanceof IMError);
        assert.equal(err.code, 1002);
        assert.equal(err.status, 200);
        assert.match(err.message, /参数错误/);
        return true;
      }
    );
  } finally {
    await srv.close();
  }
});

test('非 2xx 抛出 IMError 并保留状态码与响应体', async () => {
  const srv = await startServer((req, res) => json(res, 403, { code: 1003, msg: '账号已被禁言' }));
  try {
    const client = makeClient(srv.url, { retries: 0 });
    await assert.rejects(
      () => client.issueToken('u1'),
      (err) => {
        assert.ok(err instanceof IMError);
        assert.equal(err.status, 403);
        assert.equal(err.code, 1003);
        assert.match(err.message, /账号已被禁言/);
        return true;
      }
    );
  } finally {
    await srv.close();
  }
});

test('GET 遇到 503 自动重试，POST 无幂等键不重试', async () => {
  let getCount = 0;
  let postCount = 0;
  const srv = await startServer((req, res) => {
    if (req.method === 'GET') {
      getCount += 1;
      if (getCount === 1) {
        json(res, 503, { code: -1, msg: 'unavailable' });
      } else {
        json(res, 200, { code: 0, data: { per_minute: 30, per_day: 500 } });
      }
    } else {
      postCount += 1;
      json(res, 503, { code: -1, msg: 'unavailable' });
    }
  });
  try {
    const client = makeClient(srv.url, { retries: 2 });
    const cfg = await client.getRateLimitConfig();
    assert.equal(cfg.per_minute, 30);
    assert.equal(getCount, 2);

    await assert.rejects(() => client.issueToken('u1'), (err) => err instanceof IMError);
    assert.equal(postCount, 1);
  } finally {
    await srv.close();
  }
});

test('带幂等键的 POST 遇到 503 会重试', async () => {
  let count = 0;
  const srv = await startServer((req, res) => {
    count += 1;
    if (count === 1) {
      json(res, 503, { code: -1, msg: 'unavailable' });
    } else {
      json(res, 200, {
        code: 0,
        data: { message_id: 1, conversation_id: 2, seq: 3, created_at: 'now', client_msg_id: '' },
      });
    }
  });
  try {
    const client = makeClient(srv.url, { retries: 2 });
    const res = await client.sendSystemMessage(
      { to_uid: 'u1', content: 'hi' },
      { idempotencyKey: 'idem-2' }
    );
    assert.equal(res.message_id, 1);
    assert.equal(count, 2);
  } finally {
    await srv.close();
  }
});

test('超时抛出 IMError(status=0)', async () => {
  const srv = await startServer(() => {
    // 故意不响应
  });
  try {
    const client = makeClient(srv.url, { timeoutMs: 50, retries: 0 });
    await assert.rejects(
      () => client.issueToken('u1'),
      (err) => {
        assert.ok(err instanceof IMError);
        assert.equal(err.status, 0);
        assert.match(err.message, /超时/);
        return true;
      }
    );
  } finally {
    await srv.close();
  }
});
