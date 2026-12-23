package im

import (
	"errors"
	"fmt"
	"net/http"
)

// AppError 携带 HTTP 状态码与用户可读错误信息。
type AppError struct {
	Status int
	Msg    string
}

func (e *AppError) Error() string { return e.Msg }

func appErr(status int, msg string) *AppError {
	return &AppError{Status: status, Msg: msg}
}

func badRequest(msg string) *AppError   { return appErr(http.StatusBadRequest, msg) }
func unauthorized(msg string) *AppError { return appErr(http.StatusUnauthorized, msg) }
func forbidden(msg string) *AppError    { return appErr(http.StatusForbidden, msg) }
func notFound(msg string) *AppError     { return appErr(http.StatusNotFound, msg) }

// ErrRateLimit 表示触发发送限流。
type ErrRateLimit struct {
	Msg string
}

func (e *ErrRateLimit) Error() string { return e.Msg }

// AsAppError 将任意错误转换为 AppError。
func AsAppError(err error) *AppError {
	if err == nil {
		return nil
	}
	var ae *AppError
	if errors.As(err, &ae) {
		return ae
	}
	var rl *ErrRateLimit
	if errors.As(err, &rl) {
		return &AppError{Status: http.StatusTooManyRequests, Msg: rl.Msg}
	}
	switch {
	case errors.Is(err, ErrAppNotFound):
		return notFound("应用不存在")
	case errors.Is(err, ErrAppDisabled):
		return forbidden("应用已禁用")
	case errors.Is(err, ErrUserNotFound):
		return notFound("用户不存在")
	case errors.Is(err, ErrConversationNotFound):
		return notFound("会话不存在")
	}
	return &AppError{Status: http.StatusInternalServerError, Msg: "服务器内部错误"}
}

// 领域错误。
var (
	ErrConversationNotFound = fmt.Errorf("会话不存在")
	ErrUserNotFound         = fmt.Errorf("用户不存在")
	ErrAppNotFound          = fmt.Errorf("应用不存在")
	ErrAppDisabled          = fmt.Errorf("应用已禁用")
)
