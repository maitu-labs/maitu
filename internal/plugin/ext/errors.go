package ext

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// 协议 v2 标准错误码（docs/plugin-protocol.md §错误码）。只对协商为 v2 的插件按下述语义处理；
// v1 插件返回这些码时仍按普通业务错误处理（错误文字不变）。
const (
	CodeMethodNotFound = -32601 // 方法不存在：记住该能力缺失
	CodeServerError    = -32000 // 普通业务错误（可带本地额度排队的重试提示）
	CodeNotConfigured  = -32001 // 未配置（如没填 Key）：整块隐藏，插件页提示填写后启用
	CodeUnauthorized   = -32002 // 无权限：隐藏对应模块，24 小时后再试
	CodeUpstreamDown   = -32003 // 上游不可用：按 1、3、10 秒退避重试，连续失败 5 次后冷却 10 分钟
	CodeNotSupported   = -32004 // 不支持该操作（沿用 v1）
	CodeRateLimited    = -32029 // 限流：按 data.retryAfterSec 冷却，期间走备用源
)

// 可用 errors.Is 判断的错误类别。插件返回的错误与宿主在冷却期内直接拒绝的调用都能匹配。
var (
	ErrMethodNotFound = errors.New("插件不支持该方法")
	ErrNotConfigured  = errors.New("插件未配置")
	ErrUnauthorized   = errors.New("插件未获授权")
	ErrUpstreamDown   = errors.New("插件上游不可用")
	ErrRateLimited    = errors.New("插件上游限流")
)

// rpcError 是插件返回的业务错误。
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("插件返回错误 %d：%s", e.Code, truncate(e.Message, 500))
}

// Is 让 errors.Is(err, ErrRateLimited) 等按错误码匹配。
func (e *rpcError) Is(target error) bool {
	switch target {
	case ErrMethodNotFound:
		return e.Code == CodeMethodNotFound
	case ErrNotConfigured:
		return e.Code == CodeNotConfigured
	case ErrUnauthorized:
		return e.Code == CodeUnauthorized
	case ErrUpstreamDown:
		return e.Code == CodeUpstreamDown
	case ErrRateLimited:
		return e.Code == CodeRateLimited
	}
	return false
}

// errorData 是 error.data 中宿主认识的字段。
type errorData struct {
	RetryAfterSec int    `json:"retryAfterSec"`
	Upstream      string `json:"upstream"`
	Capability    string `json:"capability"`
}

func (e *rpcError) data() errorData {
	var d errorData
	if len(e.Data) > 0 {
		_ = json.Unmarshal(e.Data, &d)
	}
	return d
}

// LocalRetrySeconds 只接受普通业务错误附带的短重试提示，不覆盖上游限流的冷却时间。
func LocalRetrySeconds(err error) int {
	var re *rpcError
	if !errors.As(err, &re) || re.Code != CodeServerError {
		return 0
	}
	if n := re.data().RetryAfterSec; n > 0 {
		return min(n, 10)
	}
	return 0
}

// RetryAfter 返回限流错误建议的冷却时间（没有时为 0）。
func RetryAfter(err error) time.Duration {
	var re *rpcError
	if errors.As(err, &re) {
		return time.Duration(re.data().RetryAfterSec) * time.Second
	}
	return 0
}

// messageError 只显示插件给出的错误文字，同时保留错误码（errors.Is / ErrorCode 仍然可用）。
type messageError struct{ rpc *rpcError }

func (e *messageError) Error() string { return e.rpc.Message }
func (e *messageError) Unwrap() error { return e.rpc }

// unwrapRPC 把插件返回的错误换成只含插件文字的错误（v1 起的行为），错误码保留在错误链里。
func unwrapRPC(err error) error {
	var re *rpcError
	if errors.As(err, &re) {
		return &messageError{rpc: re}
	}
	return err
}
