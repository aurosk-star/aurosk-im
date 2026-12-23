<?php

declare(strict_types=1);

require_once __DIR__ . '/../src/IMException.php';
require_once __DIR__ . '/../src/IMClient.php';

use Aurosk\IM\IMClient;
use Aurosk\IM\IMException;

$passed = 0;
$failed = 0;

function check(bool $cond, string $message): void
{
    global $passed, $failed;
    if ($cond) {
        $passed++;
    } else {
        $failed++;
        fwrite(STDERR, "FAIL: {$message}\n");
    }
}

function same($expected, $actual, string $message): void
{
    check($expected === $actual, $message . ' (expected ' . var_export($expected, true) . ', got ' . var_export($actual, true) . ')');
}

function jsonEnvelope($data, int $code = 0, string $msg = 'ok'): string
{
    return json_encode(['code' => $code, 'msg' => $msg, 'data' => $data], JSON_UNESCAPED_UNICODE);
}

/**
 * 创建带记录功能的假传输层。
 *
 * @param callable $handler function(array $req): array{status:int, body:string, error?:string}
 * @param array    $calls   引用数组，记录每次请求
 */
function makeClient(callable $handler, array &$calls, array $options = []): IMClient
{
    $transport = function (string $method, string $url, array $headers, ?string $body, float $timeout) use ($handler, &$calls): array {
        $req = [
            'method' => $method,
            'url' => $url,
            'headers' => $headers,
            'body' => $body,
            'timeout' => $timeout,
        ];
        $calls[] = $req;
        return $handler($req, count($calls));
    };
    $options['transport'] = $transport;
    $options['retry_delay_ms'] = 1;
    return new IMClient('http://im.local/', 'app-1', 'key-1', $options);
}

// 1. upsertUser
$calls = [];
$client = makeClient(function (array $req): array {
    return ['status' => 200, 'body' => jsonEnvelope(['uid' => 'user/1', 'nickname' => '张三', 'avatar' => 'a.png', 'status' => 'active'])];
}, $calls);
$res = $client->upsertUser('user/1', ['nickname' => '张三', 'avatar' => 'a.png']);
same('user/1', $res['uid'], 'upsertUser 返回 uid');
same('PUT', $calls[0]['method'], 'upsertUser 方法');
same('http://im.local/api/im/v1/users/user%2F1', $calls[0]['url'], 'upsertUser 路径编码');
same('app-1', $calls[0]['headers']['X-App-Id'], 'X-App-Id 头');
same('key-1', $calls[0]['headers']['X-App-Key'], 'X-App-Key 头');
same('application/json', $calls[0]['headers']['Content-Type'], 'Content-Type 头');
same(['nickname' => '张三', 'avatar' => 'a.png'], json_decode($calls[0]['body'], true), 'upsertUser 请求体');

// 2. issueToken / revokeToken
$calls = [];
$client = makeClient(function (array $req): array {
    if (substr($req['url'], -6) === '/token') {
        return ['status' => 200, 'body' => jsonEnvelope(['token' => 't', 'expires_at' => '2026-01-03T15:04:05Z'])];
    }
    return ['status' => 200, 'body' => jsonEnvelope(null)];
}, $calls);
$token = $client->issueToken('123');
same('t', $token['token'], 'issueToken 返回 token');
same('POST', $calls[0]['method'], 'issueToken 方法');
same('http://im.local/api/im/v1/users/123/token', $calls[0]['url'], 'issueToken 路径');
$client->revokeToken('123');
same('http://im.local/api/im/v1/users/123/logout', $calls[1]['url'], 'revokeToken 路径');

// 3. sendSystemMessage
$calls = [];
$client = makeClient(function (array $req): array {
    return ['status' => 200, 'body' => jsonEnvelope(['message_id' => 1, 'conversation_id' => 2, 'seq' => 3, 'created_at' => 'now', 'client_msg_id' => ''])];
}, $calls);
$msg = $client->sendSystemMessage(['from_uid' => 'system', 'to_uid' => '1001', 'content' => 'hi'], 'idem-1');
same(1, $msg['message_id'], 'sendSystemMessage 返回 message_id');
same('http://im.local/api/im/v1/messages/system', $calls[0]['url'], 'sendSystemMessage 路径');
same('idem-1', $calls[0]['headers']['Idempotency-Key'], 'Idempotency-Key 头');

// 4. push
$calls = [];
$client = makeClient(function (array $req): array {
    return ['status' => 200, 'body' => jsonEnvelope(['delivered' => true])];
}, $calls);
$delivered = $client->push('u1');
same(true, $delivered, 'push 返回 delivered');
check(strpos($calls[0]['body'], '"payload":{}') !== false, 'push 空 payload 为 JSON 对象');
same('u1', json_decode($calls[0]['body'], true)['uid'], 'push uid');

// 5. blocks / mutes
$calls = [];
$client = makeClient(function (array $req): array {
    return ['status' => 200, 'body' => jsonEnvelope(null)];
}, $calls);
$client->setBlock('a/1', 'b 2');
$client->deleteBlock('a/1', 'b 2');
$client->setMute('u 3', ['muted_until' => '2026-01-03T00:00:00Z', 'reason' => 'x']);
$client->deleteMute('u 3');
same('PUT', $calls[0]['method'], 'setBlock 方法');
same('http://im.local/api/im/v1/blocks/a%2F1/b%202', $calls[0]['url'], 'setBlock 路径编码');
same('DELETE', $calls[1]['method'], 'deleteBlock 方法');
same('http://im.local/api/im/v1/blocks/a%2F1/b%202', $calls[1]['url'], 'deleteBlock 路径编码');
same('http://im.local/api/im/v1/mutes/u%203', $calls[2]['url'], 'setMute 路径编码');
same(['muted_until' => '2026-01-03T00:00:00Z', 'reason' => 'x'], json_decode($calls[2]['body'], true), 'setMute 请求体');
same('DELETE', $calls[3]['method'], 'deleteMute 方法');

// 6. rate limit & events
$calls = [];
$client = makeClient(function (array $req): array {
    if (strpos($req['url'], '/config/rate-limit') !== false) {
        if ($req['method'] === 'PUT') {
            return ['status' => 200, 'body' => jsonEnvelope(json_decode($req['body'], true))];
        }
        return ['status' => 200, 'body' => jsonEnvelope(['per_minute' => 30, 'per_day' => 500])];
    }
    return ['status' => 200, 'body' => jsonEnvelope(['events' => [], 'next_cursor' => 42, 'has_more' => false])];
}, $calls);
$cfg = $client->getRateLimitConfig();
same(30, $cfg['per_minute'], 'getRateLimitConfig 返回');
$updated = $client->updateRateLimitConfig(['per_minute' => 10, 'per_day' => 0]);
same(0, $updated['per_day'], 'updateRateLimitConfig 返回');
same('PUT', $calls[1]['method'], 'updateRateLimitConfig 方法');
$events = $client->pullEvents(42, 7);
same(42, $events['next_cursor'], 'pullEvents 返回');
same('http://im.local/api/im/v1/events?after=42&limit=7', $calls[2]['url'], 'pullEvents 查询参数');

// 7. health（非统一响应包）
$calls = [];
$client = makeClient(function (array $req): array {
    return ['status' => 200, 'body' => json_encode(['status' => 'ok', 'mongo' => 'ok'])];
}, $calls);
$client->health();
same('http://im.local/api/im/v1/health', $calls[0]['url'], 'health 路径');

// 8. 业务错误
$calls = [];
$client = makeClient(function (array $req): array {
    return ['status' => 200, 'body' => json_encode(['code' => 1002, 'msg' => '参数错误'])];
}, $calls, ['retries' => 0]);
try {
    $client->issueToken('u1');
    check(false, '业务错误应抛出异常');
} catch (IMException $e) {
    same(1002, $e->getErrorCode(), '业务错误 code');
    same(200, $e->getHttpStatus(), '业务错误 status');
    check(strpos($e->getMessage(), '参数错误') !== false, '业务错误 msg');
}

// 9. 非 2xx 错误
$calls = [];
$client = makeClient(function (array $req): array {
    return ['status' => 403, 'body' => json_encode(['code' => 1003, 'msg' => '账号已被禁言'])];
}, $calls, ['retries' => 0]);
try {
    $client->issueToken('u1');
    check(false, '非 2xx 应抛出异常');
} catch (IMException $e) {
    same(403, $e->getHttpStatus(), '非 2xx status');
    same(1003, $e->getErrorCode(), '非 2xx code');
    check(strpos($e->getMessage(), '账号已被禁言') !== false, '非 2xx msg');
}

// 10. 重试策略
$calls = [];
$client = makeClient(function (array $req, int $n): array {
    if ($req['method'] === 'GET') {
        if ($n === 1) {
            return ['status' => 503, 'body' => json_encode(['code' => -1, 'msg' => 'unavailable'])];
        }
        return ['status' => 200, 'body' => jsonEnvelope(['per_minute' => 30, 'per_day' => 500])];
    }
    return ['status' => 503, 'body' => json_encode(['code' => -1, 'msg' => 'unavailable'])];
}, $calls, ['retries' => 2]);
$cfg = $client->getRateLimitConfig();
same(30, $cfg['per_minute'], 'GET 重试后成功');
same(2, count($calls), 'GET 重试次数');
$calls = [];
try {
    $client->issueToken('u1');
    check(false, 'POST 无幂等键应失败');
} catch (IMException $e) {
    same(503, $e->getHttpStatus(), 'POST 503 status');
}
same(1, count($calls), 'POST 无幂等键不重试');

$calls = [];
$client = makeClient(function (array $req, int $n): array {
    if ($n === 1) {
        return ['status' => 503, 'body' => json_encode(['code' => -1, 'msg' => 'unavailable'])];
    }
    return ['status' => 200, 'body' => jsonEnvelope(['message_id' => 1, 'conversation_id' => 2, 'seq' => 3, 'created_at' => 'now', 'client_msg_id' => ''])];
}, $calls, ['retries' => 2]);
$msg = $client->sendSystemMessage(['to_uid' => 'u1', 'content' => 'hi'], 'idem-2');
same(1, $msg['message_id'], '带幂等键 POST 重试成功');
same(2, count($calls), '带幂等键 POST 重试次数');

// 11. 超时/网络错误
$calls = [];
$client = makeClient(function (array $req): array {
    return ['status' => 0, 'body' => '', 'error' => '请求超时'];
}, $calls, ['retries' => 0]);
try {
    $client->issueToken('u1');
    check(false, '超时应抛出异常');
} catch (IMException $e) {
    same(0, $e->getHttpStatus(), '超时 status=0');
    check($e->isRetryable(), '超时标记为可重试');
}

echo "passed={$passed} failed={$failed}\n";
exit($failed === 0 ? 0 : 1);
