package web

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// marketBreadthCache 的互斥锁只保护缓存字段；扫描经 singleflight 合并，等待方可按 ctx 提前返回。
type marketBreadthCache struct {
	mu     sync.Mutex
	cutoff string
	result store.MarketBreadth
	gen    uint64
	flight singleflight.Group
}

const marketBreadthBuildTimeout = 2 * time.Minute

func (s *Server) invalidateMarketBreadth() {
	s.marketBreadth.mu.Lock()
	defer s.marketBreadth.mu.Unlock()
	s.marketBreadth.gen++
	s.marketBreadth.cutoff = ""
}

func (s *Server) marketBreadthDetail(w http.ResponseWriter, r *http.Request) {
	s.promoteWarmup()
	result, err := s.loadMarketBreadth(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "本地市场广度计算失败")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) loadMarketBreadth(ctx context.Context) (store.MarketBreadth, error) {
	cutoff := ds.LatestFinalDate(s.now())
	cache := &s.marketBreadth
	cache.mu.Lock()
	if cache.cutoff == cutoff {
		result := cache.result
		cache.mu.Unlock()
		return result, nil
	}
	gen := cache.gen
	cache.mu.Unlock()
	key := strconv.FormatUint(gen, 10) + "|" + cutoff
	return sharedLoad(ctx, s, &cache.flight, key, marketBreadthBuildTimeout, func(ctx context.Context) (store.MarketBreadth, error) {
		result, err := s.store.MarketBreadthDetail(ctx, cutoff)
		if err != nil {
			return store.MarketBreadth{}, err
		}
		cache.mu.Lock()
		if cache.gen == gen {
			cache.cutoff, cache.result = cutoff, result
		}
		cache.mu.Unlock()
		return result, nil
	})
}
