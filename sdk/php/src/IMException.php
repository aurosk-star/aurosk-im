<?php

declare(strict_types=1);

namespace Aurosk\IM;

/**
 * 统一错误类型：httpStatus 为 HTTP 状态码（网络错误/超时为 0），errorCode 为业务码。
 */
class IMException extends \RuntimeException
{
    /** @var int */
    private $httpStatus;

    /** @var int */
    private $errorCode;

    /** @var string|null */
    private $responseBody;

    public function __construct(string $message, int $errorCode = -1, int $httpStatus = 0, ?string $responseBody = null)
    {
        parent::__construct($message, $errorCode);
        $this->errorCode = $errorCode;
        $this->httpStatus = $httpStatus;
        $this->responseBody = $responseBody;
    }

    public function getErrorCode(): int
    {
        return $this->errorCode;
    }

    public function getHttpStatus(): int
    {
        return $this->httpStatus;
    }

    public function getResponseBody(): ?string
    {
        return $this->responseBody;
    }

    /** 是否适合重试：网络错误/超时、429、5xx。 */
    public function isRetryable(): bool
    {
        return $this->httpStatus === 0 || $this->httpStatus === 429 || $this->httpStatus >= 500;
    }
}
