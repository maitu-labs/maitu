package ext

import "errors"

// ErrorCode 返回插件 JSON-RPC 业务错误的错误码；err 不是插件返回的业务错误（例如进程起不来、超时）时 ok 为 false。
func ErrorCode(err error) (code int, ok bool) {
	var re *rpcError
	if errors.As(err, &re) {
		return re.Code, true
	}
	return 0, false
}
