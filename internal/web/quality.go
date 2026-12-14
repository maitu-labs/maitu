package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
)

func (s *Server) quality(w http.ResponseWriter, r *http.Request) {
	rep, err := job.Quality(r.Context(), s.store, s.hub, market.CN, s.now())
	if err != nil {
		if errors.Is(err, job.ErrNeedSync) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// startExtBackfill 回填 A 股估值：有估值原料数据源（tdx）时由股本与财报按本地日线推算（不依赖 stockdb）；
// 否则从直接提供估值的数据源（stockdb）回填扩展字段（OHLC、成交、估值），默认 2015 年起。
func (s *Server) startExtBackfill(w http.ResponseWriter, r *http.Request) {
	var st *job.Status
	var err error
	if s.runner.ValuationSourceName() != "" {
		st, err = s.runner.StartValuation(false)
	} else {
		st, err = s.runner.StartExtBackfill(job.ExtBackfillFrom)
	}
	switch {
	case errors.Is(err, job.ErrBusy):
		writeInternal(w, http.StatusConflict, err)
	case err != nil:
		writeInternal(w, http.StatusBadRequest, err)
	default:
		writeJSON(w, http.StatusAccepted, st)
	}
}

// startOHLCBackfill 补齐只有收盘价、没有开高低与成交量的日线（数据健康页“补齐开高低”同一任务）。
func (s *Server) startOHLCBackfill(w http.ResponseWriter, r *http.Request) {
	st, err := s.runner.StartOHLCBackfill()
	switch {
	case errors.Is(err, job.ErrBusy):
		writeInternal(w, http.StatusConflict, err)
	case errors.Is(err, job.ErrNoStockSource):
		writeErr(w, http.StatusBadRequest, "没有配置个股数据源，无法补齐")
	case err != nil:
		writeInternal(w, http.StatusBadRequest, err)
	default:
		s.invalidateDataHealth()
		s.audit(r.Context(), "job.ohlc-backfill", "", nil)
		writeJSON(w, http.StatusAccepted, st)
	}
}

// startGapFill 用指定数据源补齐这些股票的缺口（通常来自交叉核对中“本地缺、来源有”的差异）。
func (s *Server) startGapFill(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source string   `json:"source"`
		Codes  []string `json:"codes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Codes) == 0 || len(req.Codes) > 50 {
		writeErr(w, http.StatusBadRequest, "须提供 1–50 只股票")
		return
	}
	for _, c := range req.Codes {
		if !reFundCode.MatchString(c) {
			writeErr(w, http.StatusBadRequest, "证券代码应为 6 位数字")
			return
		}
	}
	st, err := s.runner.StartGapFill(req.Source, req.Codes)
	switch {
	case errors.Is(err, job.ErrBusy):
		writeInternal(w, http.StatusConflict, err)
	case err != nil:
		writeInternal(w, http.StatusBadRequest, err)
	default:
		writeJSON(w, http.StatusAccepted, st)
	}
}

// startCrossCheck 启动交叉核对；codes 为空时随机抽样。
func (s *Server) startCrossCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Codes []string `json:"codes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if len(req.Codes) > 50 {
		writeErr(w, http.StatusBadRequest, "一次最多核对 50 只")
		return
	}
	for _, c := range req.Codes {
		if !reFundCode.MatchString(c) {
			writeErr(w, http.StatusBadRequest, "证券代码应为 6 位数字")
			return
		}
	}
	st, err := s.runner.StartCrossCheck(req.Codes)
	switch {
	case errors.Is(err, job.ErrBusy):
		writeInternal(w, http.StatusConflict, err)
	case errors.Is(err, job.ErrNoStockSource):
		writeInternal(w, http.StatusBadRequest, err)
	case err != nil:
		writeInternal(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusAccepted, st)
	}
}
