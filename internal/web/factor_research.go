package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// 因子研究接口：结果优先从缓存取；要算时在后台算，同一区间只算一份，不同区间排队（见 job/compute_gate.go）。

// factorResearchDefaultFrom 是不填起点时的起点（与 store.FactorResearchMonthly 一致）。
const factorResearchDefaultFrom = "2015-01-01"

var (
	// factorResearchWait：没有任何结果可给时，请求最多等这么久；还没算完就先回“正在算 / 在排队”，页面隔几秒再问。
	// 不一直挂着请求：全市场要算几十秒到几分钟，反向代理会先断开，页面也说不清是在算还是在排队。
	factorResearchWait = 2 * time.Second
	// factorResearchLease：用户在等的那份，这么久没人再来问就当作人走了。还在排队的撤掉，已经在算的改成后台任务算完留作缓存。
	// 切到后台的标签页，浏览器会把定时器放慢到一分钟一次，所以要比一分钟长。
	factorResearchLease = 90 * time.Second
	// factorResearchErrorHold：算失败后这么久之内先把原因告诉页面、不自动重算，免得页面轮询时一遍遍重试；用户点重试时再算。
	factorResearchErrorHold = time.Minute
)

// factorResearchResponse 是因子研究接口的返回：结果本身，加 v7-W5 的“这份是不是最新、后台在不在更新”。
type factorResearchResponse struct {
	store.FactorResearch
	// Pending 表示还没有任何结果可给，正在算或在排队；其余字段没有意义，页面隔几秒重取。
	Pending bool `json:"pending,omitempty"`
	// Stale 表示这是上一次算好的结果（数据日期是 asOf），本地数据已经更新，最新一期在后台计算。
	Stale bool `json:"stale"`
	// Updating 表示后台正在算最新一期；页面隔几秒重取，算完 stale 变 false。
	Updating bool `json:"updating"`
	// QueuedBehind 非空时这一份还在排队，写的是前面正在算什么。
	QueuedBehind string `json:"queuedBehind,omitempty"`
	// WaitedSec 是这一份从提交到现在的秒数。
	WaitedSec int `json:"waitedSec,omitempty"`
	// UpdateError 是后台上一次计算失败的原因（已脱敏）；页面照旧显示上次结果。
	UpdateError string `json:"updateError,omitempty"`
	ComputedAt  string `json:"computedAt,omitempty"`
}

// factorResearchFlight 是一段区间正在进行的计算。
type factorResearchFlight struct {
	key     string
	result  *store.FactorResearch // done 关闭后可读，不依赖可选缓存落盘
	task    *job.ComputeTask
	done    chan struct{}
	started time.Time
	asked   time.Time // 用户最近一次来问的时间；没有用户在等时为零值
}

// factorResearchFlights 记录正在后台计算的区间（同一区间只算一份），以及上一次后台计算的错误。
type factorResearchFlights struct {
	lease   time.Duration
	mu      sync.Mutex
	running map[string]*factorResearchFlight
	errs    map[string]factorResearchFailure
}

type factorResearchFailure struct {
	text string
	at   time.Time
}

var factorResearchFlightMap sync.Map // *Server → *factorResearchFlights

func (s *Server) factorResearchFlights() *factorResearchFlights {
	f, _ := factorResearchFlightMap.LoadOrStore(s, &factorResearchFlights{lease: factorResearchLease, running: map[string]*factorResearchFlight{}, errs: map[string]factorResearchFailure{}})
	return f.(*factorResearchFlights)
}

func factorResearchKey(from, to string) string { return from + "|" + to }

// startFactorResearch 在后台算一段区间（不跟请求的生命周期走）；已经在算就用同一份。waiting 表示有用户在等这一份的结果，
// 排队时排在后台任务前面。服务正在关闭时返回 nil。
func (s *Server) startFactorResearch(from, to string, waiting bool) *factorResearchFlight {
	f := s.factorResearchFlights()
	key := factorResearchKey(from, to)
	f.mu.Lock()
	fl, ok := f.running[key]
	if !ok {
		fl = &factorResearchFlight{key: key, task: job.NewFactorResearchTask(!waiting), done: make(chan struct{}), started: time.Now()}
		f.running[key] = fl
	}
	if waiting {
		fl.asked = time.Now()
		if ok {
			fl.task.SetBackground(false)
		}
	}
	f.mu.Unlock()
	if ok {
		return fl
	}
	finish := func(errText string) {
		f.mu.Lock()
		if f.running[key] == fl { // 撤掉的那份已经不在表里，同一区间可能又排了新的一份
			delete(f.running, key)
			if errText == "" {
				delete(f.errs, key)
			} else {
				f.errs[key] = factorResearchFailure{errText, time.Now()}
			}
		}
		f.mu.Unlock()
		close(fl.done)
	}
	if !s.goBackground(func(ctx context.Context) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go f.watchLease(ctx, cancel, fl)
		err := fl.task.Run(ctx, func(ctx context.Context) error {
			out, err := s.store.FactorResearchMonthly(ctx, from, to)
			if err == nil {
				fl.result = &out
			}
			return err
		})
		switch {
		case err == nil, errors.Is(err, context.Canceled): // 没人等了撤掉，或服务关闭：不算出错
			finish("")
		default:
			log.Printf("web: factor research %s: %v", key, err)
			finish("最新一期没有算出来，稍后再试")
		}
	}) {
		finish("服务正在关闭")
		return nil
	}
	return fl
}

// watchLease 看着用户在等的那份：没人再来问时，还在排队就撤掉，已经在算就改成后台任务。
func (f *factorResearchFlights) watchLease(ctx context.Context, cancel context.CancelFunc, fl *factorResearchFlight) {
	tick := time.NewTicker(f.lease / 6)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if f.expire(fl, now) {
				cancel()
				return
			}
		}
	}
}

// expire 处理等的人已经走了的计算；返回 true 表示还没轮到、可以撤掉。撤掉的当场从表里删除：
// 等它自己退出再删的话，这中间来的请求会接到一份正在结束的计算，拿不到结果。
func (f *factorResearchFlights) expire(fl *factorResearchFlight, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fl.asked.IsZero() || now.Sub(fl.asked) < f.lease {
		return false
	}
	if queued, _ := fl.task.Queued(); queued {
		delete(f.running, fl.key)
		return true
	}
	fl.asked = time.Time{}
	fl.task.SetBackground(true)
	return false
}

// recentFactorResearchError 返回这段区间刚刚没算出来的原因；取走后再来问就会重新算。
func (s *Server) recentFactorResearchError(from, to string) string {
	f := s.factorResearchFlights()
	key := factorResearchKey(from, to)
	f.mu.Lock()
	defer f.mu.Unlock()
	failure, ok := f.errs[key]
	if !ok || f.running[key] != nil {
		return ""
	}
	delete(f.errs, key)
	if time.Since(failure.at) > factorResearchErrorHold {
		return ""
	}
	return failure.text
}

// describe 把计算的进展填进返回值。
func (fl *factorResearchFlight) describe(out *factorResearchResponse) {
	if queued, behind := fl.task.Queued(); queued {
		out.QueuedBehind = behind
	}
	out.WaitedSec = int(time.Since(fl.started).Seconds())
}

// GET /api/screener/factor-research：当前数据已经算过就直接返回；没算过但有上一次的结果时先返回上一次的（stale=true），
// 同时在后台算最新一期；一次都没算过时短暂等一下，还没算完就回 pending=true，页面隔几秒再问。
func (s *Server) factorResearch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	from, to := strings.TrimSpace(r.URL.Query().Get("from")), strings.TrimSpace(r.URL.Query().Get("to"))
	if from == factorResearchDefaultFrom {
		from = "" // 和不填是同一段区间，共用一份
	}
	// 全市场更早的历史还在补：直接说明，不排队去算，也不拿上一次的结果顶着。
	if pending, shallow, n, err := s.store.HistoryPending(ctx); err == nil && pending {
		writeJSON(w, http.StatusOK, factorResearchResponse{FactorResearch: store.FactorResearch{From: from, To: to,
			Sufficiency: store.Lacking("%s", store.HistoryPendingReason(shallow, n)), Factors: []store.FactorResearchFactor{}}})
		return
	}
	if out, ok, err := s.store.FactorResearchCached(ctx, from, to); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	} else if ok {
		writeJSON(w, http.StatusOK, factorResearchResponse{FactorResearch: out})
		return
	}
	last, ok, err := s.store.FactorResearchLastResult(ctx, from, to)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if ok {
		out := factorResearchResponse{FactorResearch: last.Result, Stale: true, UpdateError: s.recentFactorResearchError(from, to), ComputedAt: last.ComputedAt}
		if out.UpdateError == "" {
			if fl := s.startFactorResearch(from, to, false); fl != nil {
				out.Updating = true
				fl.describe(&out)
			}
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	if errText := s.recentFactorResearchError(from, to); errText != "" {
		writeErr(w, http.StatusInternalServerError, errText)
		return
	}
	fl := s.startFactorResearch(from, to, true)
	if fl == nil {
		writeErr(w, http.StatusServiceUnavailable, "服务正在关闭")
		return
	}
	select {
	case <-fl.done:
	case <-ctx.Done():
		return
	case <-time.After(factorResearchWait):
		out := factorResearchResponse{Pending: true, Updating: true}
		fl.describe(&out)
		writeJSON(w, http.StatusOK, out)
		return
	}
	if out, ok, err := s.store.FactorResearchCached(ctx, from, to); err == nil && ok {
		writeJSON(w, http.StatusOK, factorResearchResponse{FactorResearch: out})
		return
	}
	// 版本已变化或缓存写入失败时，当前请求仍能直接取得本次算完的结果。
	if fl.result != nil {
		writeJSON(w, http.StatusOK, factorResearchResponse{FactorResearch: *fl.result, Stale: true})
		return
	}
	errText := s.recentFactorResearchError(from, to)
	if errText == "" {
		errText = "因子研究没有算出结果"
	}
	writeErr(w, http.StatusInternalServerError, errText)
}
