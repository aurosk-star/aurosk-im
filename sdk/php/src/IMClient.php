<?php

declare(strict_types=1);

namespace Aurosk\IM;

/**
 * aurosk-IM 服务端 API 客户端（PHP >= 7.4）。
 * 覆盖 /api/im/v1 下的全部服务端接口，统一错误类型、超时与幂等重试。
 */
class IMClient
{
    private const HEADER_APP_ID = 'X-App-Id';
    private const HEADER_APP_KEY = 'X-App-Key';
    private const HEADER_IDEMPOTENCY_KEY = 'Idempotency-Key';

    private const SERVER_PREFIX = '/api/im/v1';
    private const PATH_USERS = self::SERVER_PREFIX . '/users';
    private const PATH_MESSAGES_SYSTEM = self::SERVER_PREFIX . '/messages/system';
    private const PATH_PUSH = self::SERVER_PREFIX . '/push';
    private const PATH_BLOCKS = self::SERVER_PREFIX . '/blocks';
    private const PATH_MUTES = self::SERVER_PREFIX . '/mutes';
    private const PATH_RATE_LIMIT = self::SERVER_PREFIX . '/config/rate-limit';
    private const PATH_EVENTS = self::SERVER_PREFIX . '/events';
    private const PATH_HEALTH = self::SERVER_PREFIX . '/health';

    private const DEFAULT_TIMEOUT = 10.0;
    private const DEFAULT_RETRIES = 2;
    private const DEFAULT_RETRY_DELAY_MS = 200;
    private const MAX_ERROR_BODY = 512;

    /** @var string */
    private $baseUrl;

    /** @var string */
    private $appId;

    /** @var string */
    private $appKey;

    /** @var float */
    private $timeout;

    /** @var int */
    private $retries;

    /** @var int */
    private $retryDelayMs;

    /** @var callable|null */
    private $transport;

    /** @var array<string, string> */
    private $extraHeaders;

    /**
     * @param string $baseUrl IM 服务地址，如 http://127.0.0.1:8081
     * @param string $appId 应用 ID，对应请求头 X-App-Id
     * @param string $appKey 应用密钥，对应请求头 X-App-Key
     * @param array  $options 可选：timeout（秒，默认 10）、retries（默认 2）、
     *                        retry_delay_ms（默认 200）、transport（自定义传输函数）、headers（附加请求头）
     */
    public function __construct(string $baseUrl, string $appId, string $appKey, array $options = [])
    {
        if ($baseUrl === '') {
            throw new \InvalidArgumentException('IMClient: baseUrl 不能为空');
        }
        $this->baseUrl = rtrim($baseUrl, '/');
        $this->appId = $appId;
        $this->appKey = $appKey;
        $this->timeout = isset($options['timeout']) ? (float) $options['timeout'] : self::DEFAULT_TIMEOUT;
        $this->retries = isset($options['retries']) ? (int) $options['retries'] : self::DEFAULT_RETRIES;
        $this->retryDelayMs = isset($options['retry_delay_ms'])
            ? (int) $options['retry_delay_ms']
            : self::DEFAULT_RETRY_DELAY_MS;
        $this->transport = isset($options['transport']) ? $options['transport'] : null;
        if ($this->transport !== null && !is_callable($this->transport)) {
            throw new \InvalidArgumentException('IMClient: transport 必须是可调用对象');
        }
        $this->extraHeaders = isset($options['headers']) && is_array($options['headers'])
            ? $options['headers']
            : [];
    }

    // ---------- 3.1 同步用户资料 ----------

    /**
     * 同步用户资料，幂等 upsert。
     *
     * @param string|int $uid
     * @param array      $profile ['nickname' => string, 'avatar' => string, 'status' => string]
     * @return array ['uid' => string, 'nickname' => string, 'avatar' => string, 'status' => string]
     */
    public function upsertUser($uid, array $profile): array
    {
        $data = $this->request('PUT', self::PATH_USERS . '/' . $this->encode($uid), $profile);
        return is_array($data) ? $data : [];
    }

    // ---------- 3.2 签发 / 吊销客户端 Token ----------

    /**
     * @param string|int $uid
     * @return array ['token' => string, 'expires_at' => string]
     */
    public function issueToken($uid): array
    {
        $data = $this->request('POST', self::PATH_USERS . '/' . $this->encode($uid) . '/token');
        return is_array($data) ? $data : [];
    }

    /**
     * 强制登出：递增 token_version 并断开该用户全部在线连接。
     *
     * @param string|int $uid
     */
    public function revokeToken($uid): void
    {
        $this->request('POST', self::PATH_USERS . '/' . $this->encode($uid) . '/logout');
    }

    // ---------- 3.3 发送系统消息 ----------

    /**
     * 发送系统/通知类消息，跳过限流、禁言、拉黑检查。
     *
     * @param array  $req ['from_uid','to_uid','type','content','media_url','media_meta']
     * @param string $idempotencyKey 非空时携带 Idempotency-Key 请求头
     * @return array ['message_id','conversation_id','seq','created_at','client_msg_id']
     */
    public function sendSystemMessage(array $req, string $idempotencyKey = ''): array
    {
        $headers = $idempotencyKey !== '' ? [self::HEADER_IDEMPOTENCY_KEY => $idempotencyKey] : [];
        $data = $this->request('POST', self::PATH_MESSAGES_SYSTEM, $req, $headers);
        return is_array($data) ? $data : [];
    }

    // ---------- 3.4 实时通知推送 ----------

    /**
     * 向指定用户在线连接下发 notif 帧，返回是否已投递（离线返回 false，不持久化）。
     *
     * @param string|int $uid
     * @param mixed      $payload 任意可 JSON 序列化数据；null 时发送 {}
     */
    public function push($uid, $payload = null): bool
    {
        $body = [
            'uid' => (string) $uid,
            'payload' => $payload === null ? new \stdClass() : $payload,
        ];
        $data = $this->request('POST', self::PATH_PUSH, $body);
        return is_array($data) && !empty($data['delivered']);
    }

    // ---------- 3.5 拉黑关系同步 ----------

    /**
     * @param string|int $blocker
     * @param string|int $blocked
     */
    public function setBlock($blocker, $blocked): void
    {
        $this->request('PUT', self::PATH_BLOCKS . '/' . $this->encode($blocker) . '/' . $this->encode($blocked));
    }

    /**
     * @param string|int $blocker
     * @param string|int $blocked
     */
    public function deleteBlock($blocker, $blocked): void
    {
        $this->request('DELETE', self::PATH_BLOCKS . '/' . $this->encode($blocker) . '/' . $this->encode($blocked));
    }

    // ---------- 3.6 禁言同步 ----------

    /**
     * @param string|int $uid
     * @param array      $req ['muted_until' => RFC3339, 'reason' => string]
     */
    public function setMute($uid, array $req): void
    {
        $this->request('PUT', self::PATH_MUTES . '/' . $this->encode($uid), $req);
    }

    /**
     * @param string|int $uid
     */
    public function deleteMute($uid): void
    {
        $this->request('DELETE', self::PATH_MUTES . '/' . $this->encode($uid));
    }

    // ---------- 3.7 聊天限流配置 ----------

    /**
     * @return array ['per_minute' => int, 'per_day' => int]
     */
    public function getRateLimitConfig(): array
    {
        $data = $this->request('GET', self::PATH_RATE_LIMIT);
        return is_array($data) ? $data : [];
    }

    /**
     * @param array $config ['per_minute' => int, 'per_day' => int]
     * @return array 更新后的配置
     */
    public function updateRateLimitConfig(array $config): array
    {
        $data = $this->request('PUT', self::PATH_RATE_LIMIT, $config);
        return is_array($data) ? $data : [];
    }

    // ---------- 3.8 事件拉取 ----------

    /**
     * @param int $after 只返回 id > after 的事件
     * @param int $limit 单次上限，最大 500
     * @return array ['events' => array, 'next_cursor' => int, 'has_more' => bool]
     */
    public function pullEvents(int $after = 0, int $limit = 100): array
    {
        $path = self::PATH_EVENTS . '?after=' . $after . '&limit=' . $limit;
        $data = $this->request('GET', $path);
        return is_array($data) ? $data : [];
    }

    // ---------- 健康检查 ----------

    /**
     * 检查 IM 服务端健康状态；2xx 即视为健康（允许返回非统一响应包）。
     */
    public function health(): void
    {
        $maxAttempts = 1 + max(0, $this->retries);
        $last = null;
        for ($attempt = 0; $attempt < $maxAttempts; $attempt++) {
            try {
                $res = $this->execute('GET', self::PATH_HEALTH, null, []);
                if ($res['status'] < 200 || $res['status'] >= 300) {
                    throw new IMException(
                        'imclient: GET ' . self::PATH_HEALTH . ' 返回状态码 ' . $res['status'] . ': ' . self::truncate($res['body']),
                        -1,
                        $res['status'],
                        $res['body']
                    );
                }
                if (trim($res['body']) === '') {
                    return;
                }
                $decoded = json_decode($res['body'], true);
                if (json_last_error() !== JSON_ERROR_NONE) {
                    // 健康检查允许返回非统一响应包内容，2xx 即视为健康。
                    return;
                }
                if (
                    is_array($decoded)
                    && isset($decoded['code'])
                    && is_numeric($decoded['code'])
                    && (int) $decoded['code'] !== 0
                ) {
                    $msg = isset($decoded['msg']) && is_string($decoded['msg']) ? $decoded['msg'] : '';
                    throw new IMException(
                        'imclient: ' . self::PATH_HEALTH . ' 返回业务错误 code=' . (int) $decoded['code'] . ' msg=' . $msg,
                        (int) $decoded['code'],
                        $res['status'],
                        $res['body']
                    );
                }
                return;
            } catch (IMException $e) {
                $last = $e;
                if (!$e->isRetryable() || $attempt === $maxAttempts - 1) {
                    throw $e;
                }
                $this->sleepMs($this->retryDelayMs * (1 << $attempt));
            }
        }
        if ($last !== null) {
            throw $last;
        }
    }

    // ---------- 内部实现 ----------

    /**
     * @param string|int $value
     */
    private function encode($value): string
    {
        return rawurlencode((string) $value);
    }

    private function sleepMs(int $ms): void
    {
        if ($ms > 0) {
            usleep($ms * 1000);
        }
    }

    private static function truncate(string $text): string
    {
        $s = trim($text);
        if (strlen($s) > self::MAX_ERROR_BODY) {
            return substr($s, 0, self::MAX_ERROR_BODY) . '...';
        }
        return $s;
    }

    /**
     * 发送单次 HTTP 请求。
     *
     * @param mixed $body
     * @param array<string, string> $extraHeaders
     * @return array{status: int, body: string}
     */
    private function execute(string $method, string $path, $body, array $extraHeaders): array
    {
        $headers = array_merge(
            [
                self::HEADER_APP_ID => $this->appId,
                self::HEADER_APP_KEY => $this->appKey,
            ],
            $this->extraHeaders,
            $extraHeaders
        );

        $json = null;
        if ($body !== null) {
            $json = json_encode($body, JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES);
            if ($json === false) {
                throw new IMException('imclient: 序列化请求体失败: ' . json_last_error_msg(), -1, 0);
            }
            $headers['Content-Type'] = 'application/json';
        }

        $url = $this->baseUrl . $path;
        if ($this->transport !== null) {
            $res = call_user_func($this->transport, $method, $url, $headers, $json, $this->timeout);
        } else {
            $res = self::defaultTransport($method, $url, $headers, $json, $this->timeout);
        }

        if (!is_array($res) || !array_key_exists('status', $res)) {
            throw new IMException('imclient: 传输层返回结果无效', -1, 0);
        }
        if (isset($res['error']) && $res['error'] !== '' && $res['error'] !== null) {
            throw new IMException(
                'imclient: ' . $method . ' ' . $path . ' 请求失败: ' . (string) $res['error'],
                -1,
                0
            );
        }
        return [
            'status' => (int) $res['status'],
            'body' => isset($res['body']) ? (string) $res['body'] : '',
        ];
    }

    /**
     * 按统一响应包解析结果。
     *
     * @return mixed
     */
    private function parse(string $method, string $path, int $status, string $text)
    {
        $decoded = null;
        if (trim($text) !== '') {
            $decoded = json_decode($text, true);
            if (json_last_error() !== JSON_ERROR_NONE) {
                $decoded = null;
            }
        }

        if ($status < 200 || $status >= 300) {
            $msg = is_array($decoded) && isset($decoded['msg']) && is_string($decoded['msg']) && $decoded['msg'] !== ''
                ? $decoded['msg']
                : 'imclient: ' . $method . ' ' . $path . ' 返回状态码 ' . $status . ': ' . self::truncate($text);
            $code = is_array($decoded) && isset($decoded['code']) && is_numeric($decoded['code'])
                ? (int) $decoded['code']
                : -1;
            throw new IMException($msg, $code, $status, $text);
        }

        if (trim($text) === '') {
            return null;
        }

        if (!is_array($decoded)) {
            throw new IMException(
                'imclient: 解析 ' . $method . ' ' . $path . ' 响应失败: ' . self::truncate($text),
                -1,
                $status,
                $text
            );
        }

        $code = isset($decoded['code']) && is_numeric($decoded['code']) ? (int) $decoded['code'] : null;
        if ($code !== 0) {
            $msg = isset($decoded['msg']) && is_string($decoded['msg']) && $decoded['msg'] !== ''
                ? $decoded['msg']
                : 'imclient: ' . $method . ' ' . $path . ' 返回业务错误 code=' . var_export($code, true);
            throw new IMException($msg, $code === null ? -1 : $code, $status, $text);
        }

        return isset($decoded['data']) ? $decoded['data'] : null;
    }

    /**
     * 发送请求并按统一响应包解析；幂等请求失败自动重试。
     *
     * @param mixed                 $body
     * @param array<string, string> $extraHeaders
     * @return mixed
     */
    private function request(string $method, string $path, $body = null, array $extraHeaders = [])
    {
        $idempotent = in_array($method, ['GET', 'PUT', 'DELETE'], true)
            || isset($extraHeaders[self::HEADER_IDEMPOTENCY_KEY]);
        $maxAttempts = $idempotent ? 1 + max(0, $this->retries) : 1;
        $last = null;
        for ($attempt = 0; $attempt < $maxAttempts; $attempt++) {
            try {
                $res = $this->execute($method, $path, $body, $extraHeaders);
                return $this->parse($method, $path, $res['status'], $res['body']);
            } catch (IMException $e) {
                $last = $e;
                if (!$e->isRetryable() || $attempt === $maxAttempts - 1) {
                    throw $e;
                }
                $this->sleepMs($this->retryDelayMs * (1 << $attempt));
            }
        }
        if ($last !== null) {
            throw $last;
        }
        return null;
    }

    /**
     * 默认传输实现：优先 cURL，缺失时回退到 stream context。
     *
     * @param array<string, string> $headers
     * @return array{status: int, body: string, error?: string}
     */
    private static function defaultTransport(
        string $method,
        string $url,
        array $headers,
        ?string $body,
        float $timeout
    ): array {
        if (function_exists('curl_init')) {
            $ch = curl_init($url);
            if ($ch === false) {
                return ['status' => 0, 'body' => '', 'error' => 'curl_init 失败'];
            }
            $headerLines = [];
            foreach ($headers as $k => $v) {
                $headerLines[] = $k . ': ' . $v;
            }
            $timeoutMs = max(1, (int) round($timeout * 1000));
            curl_setopt_array($ch, [
                CURLOPT_CUSTOMREQUEST => $method,
                CURLOPT_HTTPHEADER => $headerLines,
                CURLOPT_RETURNTRANSFER => true,
                CURLOPT_TIMEOUT_MS => $timeoutMs,
                CURLOPT_CONNECTTIMEOUT_MS => $timeoutMs,
                CURLOPT_FOLLOWLOCATION => false,
                CURLOPT_HEADER => false,
            ]);
            if ($body !== null) {
                curl_setopt($ch, CURLOPT_POSTFIELDS, $body);
            }
            $resp = curl_exec($ch);
            if ($resp === false) {
                $err = curl_error($ch);
                $errno = curl_errno($ch);
                curl_close($ch);
                return [
                    'status' => 0,
                    'body' => '',
                    'error' => $errno === 28 ? '请求超时' : $err,
                ];
            }
            $status = (int) curl_getinfo($ch, CURLINFO_RESPONSE_CODE);
            curl_close($ch);
            return ['status' => $status, 'body' => (string) $resp];
        }

        $headerLines = [];
        foreach ($headers as $k => $v) {
            $headerLines[] = $k . ': ' . $v;
        }
        $context = stream_context_create([
            'http' => [
                'method' => $method,
                'header' => implode("\r\n", $headerLines),
                'content' => $body === null ? '' : $body,
                'timeout' => $timeout,
                'ignore_errors' => true,
            ],
        ]);
        $resp = @file_get_contents($url, false, $context);
        if ($resp === false) {
            $err = error_get_last();
            return ['status' => 0, 'body' => '', 'error' => isset($err['message']) ? $err['message'] : '请求失败'];
        }
        $status = 0;
        if (isset($http_response_header[0]) && preg_match('#\s(\d{3})\s#', $http_response_header[0], $m)) {
            $status = (int) $m[1];
        }
        return ['status' => $status, 'body' => (string) $resp];
    }
}
