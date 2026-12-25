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
	return primary, nil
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
