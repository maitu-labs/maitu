package ext

import "errors"

// ErrorCode 从插件返回的 JSON-RPC 错误中取出错误码（err 不是插件返回的错误时 ok 为 false）。
func ErrorCode(err error) (code int, ok bool) {
	var re *rpcError
	if errors.As(err, &re) {
		return re.Code, true
	}
	return 0, false
}
