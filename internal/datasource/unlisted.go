package datasource

import "errors"

// ErrSymbolNotListed 表示交易所没有上架这个交易对（不是网络、限流或参数错误）。
// 由数据源按交易所自己的错误码判断后包进返回的错误（errors.Is 可识别），同步器只认这个哨兵：
//   - 币安：HTTP 400 且正文 code=-1121（Invalid symbol.）；其它 400（-1100 非法字符、-1120 周期非法等）不算；
//   - OKX：业务码 51001（Instrument ID doesn't exist）。2026-12-22 实测现货、永续 K 线对不存在的交易对回 HTTP 200
//     加 code=51001；HTTP 400 加同样业务码的形式也一并认。
var ErrSymbolNotListed = errors.New("交易所没有上架这个交易对")
