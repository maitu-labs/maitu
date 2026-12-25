package web

import (
	"context"
	"net/http"
	"sync"

	"market-thermometer/internal/store"
)

// boardIndex 缓存「个股 → 通达信主行业」映射，板块表版本戳变化（重新同步）时重建。
type boardIndex struct {
	mu      sync.Mutex
	stamp   string
	primary map[string]store.Board
	// 行业内估值分位只随截面和行业归属变，改条件、改排序时按上一次的截面复用。
	statsOf []store.ScreenerRow
	stats   map[string]store.ScreenerIndustryStat
}

func (s *Server) primaryIndustries(ctx context.Context) (map[string]store.Board, error) {
	stamp, err := s.store.BoardStamp(ctx)
	if err != nil {
		return nil, err
	}
	b := &s.boardIndex
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.primary != nil && b.stamp == stamp {
		return b.primary, nil
	}
	primary, err := s.store.AllPrimaryIndustries(ctx)
	if err != nil {
		return nil, err
	}
	b.primary, b.stamp = primary, stamp
	b.statsOf, b.stats = nil, nil
	return primary, nil
}

// industryStats 返回 rows 的行业内估值分位；rows 是共享的只读截面，同一份切片只算一次。
func (s *Server) industryStats(ctx context.Context, rows []store.ScreenerRow) (map[string]store.ScreenerIndustryStat, error) {
	if _, err := s.primaryIndustries(ctx); err != nil || len(rows) == 0 {
		return nil, err
	}
	b := &s.boardIndex
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.statsOf) != len(rows) || &b.statsOf[0] != &rows[0] {
		b.statsOf, b.stats = rows, store.ScreenerIndustryStats(rows, b.primary)
	}
	return b.stats, nil
}

// boardsList 返回通达信行业 / 概念板块及成分股数量，供选股器筛选器使用。
func (s *Server) boardsList(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if kind != "" && kind != store.BoardIndustry && kind != store.BoardConcept {
		writeErr(w, http.StatusBadRequest, "板块类别须为 industry 或 concept")
		return
	}
	items, err := s.store.BoardsWithCounts(r.Context(), kind)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
