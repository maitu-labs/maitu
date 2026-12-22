package quote

import (
	"context"
	"time"
)

// 停牌（v7 终审 P2-11）。腾讯报价带交易状态（字段 40 为 S），通达信没有；而“今天零成交”不等于停牌
// （全市场每天有几十只冷门基金一笔都没成交），所以通达信报价里没有成交也没有盘口的证券，向带状态的源问一次再下结论。

// TencentHalted 是腾讯报价交易状态字段里的停牌标记（D 退市、U / I / N 未上市，都不算停牌）。
const TencentHalted = "S"

const (
	haltRecheck   = time.Minute     // 问过、没有停牌（或没问到）的证券多久再问一次
	haltedRecheck = 5 * time.Minute // 已确认停牌的多久复核一次
	haltTimeout   = 2 * time.Second
)

type haltState struct {
	halted bool
	at     time.Time
}

// quiet：今天没有开盘价、没有成交，也没有任何买卖挂单（个股与场内基金）。只有这种报价才可能是停牌。
func (q Quote) quiet() bool {
	return q.Kind != KindIndex && !q.Suspect && q.Open == 0 && q.Volume == 0 && q.Amount == 0 && len(q.Bids) == 0 && len(q.Asks) == 0
}

// stampedSource 是能给出交易状态的源（腾讯）；没有时返回 nil，停牌只能不判。
func (e *Engine) stampedSource() Source {
	for _, s := range e.sources {
		if s.Stamped() {
			return s
		}
	}
	return nil
}

// markHalts 给一批报价填停牌标记（就地修改），返回还需要向带状态的源确认的证券。
// 有成交或有挂单的一律不是停牌，之前记下的状态同时作废（盘中复牌立即恢复）。
func (e *Engine) markHalts(quotes map[Key]Quote, stamped bool) []Key {
	now := e.now()
	var ask []Key
	e.mu.Lock()
	defer e.mu.Unlock()
	for k, q := range quotes {
		if !q.quiet() {
			delete(e.halts, k)
			if q.Halted {
				q.Halted = false
				quotes[k] = q
			}
			continue
		}
		if stamped {
			e.halts[k] = haltState{halted: q.Halted, at: now}
			continue
		}
		st, ok := e.halts[k]
		if q.Halted != st.halted {
			q.Halted = st.halted
			quotes[k] = q
		}
		ttl := haltRecheck
		if st.halted {
			ttl = haltedRecheck
		}
		if !ok || now.Sub(st.at) >= ttl {
			ask = append(ask, k)
		}
	}
	return ask
}

// confirmHalts 向带状态的源问这些证券是否停牌并记下。没问到的保留原来的结论，过 haltRecheck 再问。
func (e *Engine) confirmHalts(ctx context.Context, keys []Key) {
	src := e.stampedSource()
	if src == nil || len(keys) == 0 {
		return
	}
	for start := 0; start < len(keys); start += src.MaxBatch() {
		chunk := keys[start:min(start+src.MaxBatch(), len(keys))]
		reqCtx, cancel := context.WithTimeout(ctx, haltTimeout)
		got, _ := src.Quotes(reqCtx, LaneList, chunk)
		cancel()
		if ctx.Err() != nil {
			return
		}
		now := e.now()
		e.mu.Lock()
		for _, k := range chunk {
			st := e.halts[k]
			st.at = now
			if q, ok := got[k]; ok {
				st.halted = q.Halted && q.quiet()
			}
			e.halts[k] = st
		}
		e.mu.Unlock()
	}
}

// confirmHaltsAsync 在后台确认（轮询用）：这一轮照常推送，下一轮带上结论，不拖慢行情。同一时间只跑一个。
func (e *Engine) confirmHaltsAsync(keys []Key) {
	if len(keys) == 0 || e.stampedSource() == nil || e.ctx.Err() != nil {
		return
	}
	e.mu.Lock()
	if e.haltAsking {
		e.mu.Unlock()
		return
	}
	e.haltAsking = true
	e.mu.Unlock()
	e.wg.Go(func() {
		e.confirmHalts(e.ctx, keys)
		e.mu.Lock()
		e.haltAsking = false
		e.mu.Unlock()
	})
}
