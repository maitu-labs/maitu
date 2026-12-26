package web

import (
	"net/http"
	"strconv"

	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

type openComparison struct {
	Group string                `json:"group"`
	Hold  int                   `json:"hold"`
	Watch int                   `json:"watch"`
	Page  int                   `json:"page"`
	Rows  []job.OvernightResult `json:"rows,omitempty"`
}

// 不接受任意代码或方向，先重新核对事实窗口。跨开盘边界、行情修订时不把旧摘要配给新样本。
func (s *Server) homeOvernightOpen(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	window, err := s.overnightRange(ctx, s.now(), q.Get("recent") == "1")
	facts := overnightContext{overnightWindow: window}
	if err == nil && len(window.Sessions) == 1 {
		err = s.overnightPrices(ctx, &facts)
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if facts.NDX == nil || q.Get("date") != window.Sessions[0] ||
		!((facts.NDX.Change >= 1 && q.Get("side") == "up") || (facts.NDX.Change <= -1 && q.Get("side") == "down")) {
		writeErr(w, http.StatusConflict, "隔夜行情已变化，请重新打开详情")
		return
	}
	const size = 10
	page, _ := strconv.Atoi(q.Get("page"))
	mine, _, _ := s.loadMine(ctx)
	groups := map[string][]store.Security{}
	for _, m := range mine {
		if m.Kind == store.SecStock || m.Kind == store.SecFund {
			groups[m.Group] = append(groups[m.Group], store.Security{Code: m.Code, Kind: m.Kind})
		}
	}
	out := openComparison{Group: mydayGroupHold, Hold: len(groups[mydayGroupHold]), Watch: len(groups[mydayGroupWatch])}
	if out.Hold == 0 || q.Get("group") == mydayGroupWatch && out.Watch > 0 {
		out.Group = mydayGroupWatch
	}
	if items := groups[out.Group]; len(items) > 0 {
		out.Page = min(max(page, 0), (len(items)-1)/size)
		start := out.Page * size
		out.Rows, err = job.OvernightOpens(ctx, s.store, window.Open, facts.NDX.Change > 0, items[start:min(start+size, len(items))], overseasCloseTolerance)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}
