package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	stockval "market-thermometer/internal/valuation"
)

// 个股估值（V-D）：没有 stockdb 时，用本地不复权日线 × 股本变迁算市值，再配上按公告日对齐的财报算 PE(TTM)、PB，
// 写回 stock_daily_ext 的估值四列，选股、预设回测、因子研究与战绩照旧读取。口径见 docs/valuation.md。
//
// 三步都是增量、可中断续做的：
//  1. 财报文件：按清单哈希只下载变了的报告期（首次约 55 个文件、每个约 6MB；日常只有当季的一两个会变）；
//  2. 股本变迁：日常同步拉日线时已顺带取得；这里只补还没有记录的股票（首次每只约 0.3 秒）；
//  3. 计算：每只股票从上次算到的日期（回看 valuationRevisitDays 天）算到最新日线，只读本地数据。

const (
	// ValuationFrom 是估值回填起点：与扩展字段回填一致，近 10 年，够算 5 年分位。
	ValuationFrom = ExtBackfillFrom
	// valuationFinFrom：2015 年初的 TTM 要用 2014 年三季报、2013 年年报与三季报。
	valuationFinFrom = "2013-03-31"
	// valuationRevisitDays：增量计算回看的自然日，覆盖晚到的股本记录与财报。
	valuationRevisitDays = 10
	valuationBatch       = 100
	valuationShareConc   = 4
	// finFileConc：同时下载几个财报文件。服务器会把单条连接挂住几十秒（见 tdxfin.Client），一个一个下时
	// 每次挂起都整段算进总时间。2026-12-25 在测试机上用 curl 量过：4 条同时下 12 个文件全部 200，
	// 每条 2–4.5 秒，和单条时一样快；其中一条慢到 21 秒时另外三条不受影响。没有试更高的并发，不往上加。
	finFileConc = 4
	// finBlockCooldown：财报文件服务器回 403 或 429（拒绝、限速）之后，这么久之内不再向它发请求。
	// 继续发只会让限制更久；这些文件不急，隔半小时再试。
	finBlockCooldown = 30 * time.Minute
	// valuationDailyBudget：日常同步后顺带做估值的时间上限（首次回填没做完时分几天做完，不长时间占用任务槽）。
	valuationDailyBudget = 10 * time.Minute
)

// 估值任务三步各自的 Status.Current。
const (
	finFileCurrent = "财报 " // 后面跟报告期
	sharesCurrent  = "股本变迁"
	computeCurrent = "估值计算"
)

// valuationProgress 是估值任务现在做到哪了的一句话；还没有数字（例如正在取清单）时为空。
func valuationProgress(s *Status) string {
	if s.Total <= 0 {
		return ""
	}
	switch {
	case strings.HasPrefix(s.Current, finFileCurrent):
		return fmt.Sprintf("正在下载财报文件 %d / %d", s.Done, s.Total)
	case s.Current == sharesCurrent:
		return fmt.Sprintf("正在补股本记录 %d / %d 只", s.Done, s.Total)
	case s.Current == computeCurrent:
		return fmt.Sprintf("正在计算估值 %d / %d 只", s.Done, s.Total)
	}
	return ""
}

// ErrNoValuationInputs 表示没有能提供估值原料（股本与财报）的数据源。
var ErrNoValuationInputs = errors.New("没有能提供估值原料的数据源：请在 stocks.sources 中启用 tdx（通达信，提供股本与财报，由本地日线推算估值），或启用在清单 capabilities 中声明 valuation 的数据源")

// valuationSource 选择第一个提供估值原料的个股数据源（按 stocks.sources 顺序）。
func (r *Runner) valuationSource(ctx context.Context) ds.ValuationSource {
	for _, s := range r.runtime(ctx).stocks {
		if v, ok := s.(ds.ValuationSource); ok {
			return v
		}
	}
	return nil
}

// ValuationSourceName 返回估值原料数据源的名称（没有时为空）。
func (r *Runner) ValuationSourceName() string {
	if r == nil {
		return ""
	}
	if v := r.valuationSource(r.withRuntime(context.Background())); v != nil {
		return v.Name()
	}
	return ""
}

// StartValuation 在后台补齐个股估值；full=true 时从 ValuationFrom 起全部重算。
func (r *Runner) StartValuation(full bool) (*Status, error) {
	ctx := r.withRuntime(context.Background())
	if r.valuationSource(ctx) == nil {
		return nil, ErrNoValuationInputs
	}
	ctx, id, err := r.begin(ctx, "valuation")
	if err != nil {
		return nil, err
	}
	initial := r.Current()
	go r.runValuationJob(ctx, id, full)
	return initial, nil
}

// RunValuation 同步执行（供 CLI 使用）。
func (r *Runner) RunValuation(ctx context.Context, full bool) (*Status, error) {
	ctx = r.withRuntime(ctx)
	if r.valuationSource(ctx) == nil {
		return nil, ErrNoValuationInputs
	}
	ctx, id, err := r.begin(ctx, "valuation")
	if err != nil {
		return nil, err
	}
	return r.runValuationJob(ctx, id, full), nil
}

func (r *Runner) runValuationJob(ctx context.Context, id int64, full bool) *Status {
	r.update(func(s *Status) { s.Phase = "valuation" })
	state, detail := "done", "个股估值已更新"
	res, err := r.syncValuation(ctx, ctx, valuationOpts{full: full})
	switch {
	case err != nil:
		state, detail = "failed", err.Error()
		r.logf("✗ 个股估值：%v", err)
	case !res.complete:
		state, detail = "partial", res.summary()
	default:
		detail = res.summary()
	}
	if ctx.Err() == nil {
		r.noteDomainResult(ctx, HealthDomainValuation, err)
	}
	return r.finish(id, state, detail)
}

// valuationAfterSync 在日常全市场日线同步之后顺带更新估值（限时；首次回填没做完时下次接着做）。失败只记日志。
func (r *Runner) valuationAfterSync(ctx context.Context) {
	if ctx.Err() != nil || r.valuationSource(ctx) == nil {
		return
	}
	r.update(func(s *Status) { s.Phase = "valuation" })
	budget, cancel := context.WithTimeout(ctx, valuationDailyBudget)
	defer cancel()
	res, err := r.syncValuation(budget, ctx, valuationOpts{})
	switch {
	case err != nil && ctx.Err() == nil && budget.Err() == nil:
		r.logf("✗ 个股估值：%v", err)
		r.noteDomainResult(ctx, HealthDomainValuation, err)
	case err != nil || !res.complete:
		r.logf("个股估值本次未做完（%s），下次同步接着做", res.summary())
	default:
		r.noteDomainResult(ctx, HealthDomainValuation, nil)
	}
}

type valuationOpts struct {
	full    bool
	history bool // 升级订正，每批最多 20 只，批间让路
}

type valuationResult struct {
	complete             bool
	files, filesFailed   int
	shares, sharesFailed int
	codes                int   // 本次计算的股票数
	rows                 int64 // 写入的行数
	pending              int   // 还没算到最新日线的股票数
	// finCooling：这次因为还在冷却期，一个请求也没向财报文件服务器发。
	// finRefused：这次真的发了请求，被服务器拒绝（403 / 429）。
	finCooling, finRefused bool
}

func (v valuationResult) summary() string {
	s := fmt.Sprintf("财报文件更新 %d 个、股本补齐 %d 只、估值计算 %d 只（%d 行）", v.files, v.shares, v.codes, v.rows)
	if v.filesFailed > 0 || v.sharesFailed > 0 {
		s += fmt.Sprintf("；失败：财报文件 %d 个、股本 %d 只（下次重试）", v.filesFailed, v.sharesFailed)
	}
	if v.pending > 0 {
		s += fmt.Sprintf("；还有 %d 只待算", v.pending)
	}
	return s
}

// syncValuation 执行三步；ctx 结束（分片到时、限时或取消）时停止拉取与计算，已写入的保留。落库用 saveCtx。
func (r *Runner) syncValuation(ctx, saveCtx context.Context, opts valuationOpts) (res valuationResult, err error) {
	src := r.valuationSource(ctx)
	if src == nil {
		return res, ErrNoValuationInputs
	}
	began := r.now()
	finOK, err := r.syncFinFiles(ctx, saveCtx, src, &res)
	if err != nil {
		return res, err
	}
	targets, err := r.store.ValuationTargets(saveCtx, ValuationFrom)
	if err != nil {
		return res, err
	}
	if len(targets) == 0 {
		r.logf("个股估值：本地还没有 %s 以后的 A 股日线，跳过", ValuationFrom)
		res.complete = true
		return res, nil
	}
	if err := r.syncShares(ctx, saveCtx, src, targets, &res); err != nil {
		return res, err
	}
	if ctx.Err() != nil {
		return res, nil
	}
	if err := r.computeValuation(ctx, saveCtx, targets, opts, finOK, &res); err != nil {
		return res, err
	}
	res.complete = ctx.Err() == nil && res.pending == 0 && res.filesFailed == 0 && res.sharesFailed == 0
	if res.complete {
		// 估值任务把待重算的也算完了：收尾（日线、基金没取完时它什么也不会清）。
		if _, ferr := r.finishLongHistory(ctx, saveCtx); ferr != nil {
			r.logf("✗ %v", ferr)
		}
	}
	r.logf("✓ 个股估值：%s，耗时 %v", res.summary(), r.now().Sub(began).Round(time.Second))
	return res, nil
}

// syncFinFiles 下载哈希变了的报告期文件。返回财报是否齐全：每个报告期本地都有某个版本（更新失败的沿用旧版本；
// 清单暂时不可用时沿用本地财报）。清单不可用、本地也没有任何财报时报错。
func (r *Runner) syncFinFiles(ctx, saveCtx context.Context, src ds.ValuationSource, res *valuationResult) (bool, error) {
	// 同一时刻只有一处在下财报文件：首次初始化在取日线时就在后台先下（PrefetchFinFiles），估值阶段到了要等它，
	// 不能两边各下一遍。等的时候分片到时就先返回。
	select {
	case r.finSem() <- struct{}{}:
		defer func() { <-r.finSem() }()
	case <-ctx.Done():
		return false, nil
	}
	// 后台预取不属于当前任务：不动任务的进度，日志也不写进任务记录。
	update, logf := r.update, r.logf
	if quiet, _ := ctx.Value(finQuietKey{}).(bool); quiet {
		update = func(func(*Status)) {}
		logf = func(format string, args ...any) { log.Printf("财报文件预取："+format, args...) }
	}
	if until, why := r.finBlocked(); r.now().Before(until) {
		// 不知道清单就不知道财报齐不齐：按“不齐”返回，只续算已有估值的股票，不做首次计算。
		res.filesFailed++
		res.finCooling = true
		logf("财报文件服务器之前%s，%s 之前不再请求", why, until.In(ds.Shanghai).Format("15:04"))
		return false, nil
	}
	update(func(s *Status) { s.Current = "财报文件清单" })
	files, err := src.FinFiles(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return false, nil
		}
		// 清单被拒绝或限速：和文件被拒一样冷却，这段时间不再向它发请求。
		if why, refused := finRefusal(err); refused {
			until := r.blockFin(why)
			res.filesFailed++
			res.finRefused = true
			logf("✗ 财报文件清单：服务器%s，%s 之前不再请求", why, until.In(ds.Shanghai).Format("15:04"))
			return false, nil
		}
		// 清单暂时取不到：本地财报曾经下齐过才沿用（之后只会多出新的报告期）。没下齐过的（首次回填中途）
		// 不能当成齐了：拿缺了几个报告期的财报做首次估值，TTM 会算错，而且之后只回看十天，改不回来。
		codes, _, serr := r.store.FinReportStats(saveCtx)
		complete, _ := r.store.Setting(saveCtx, settingFinFilesComplete)
		if serr == nil && codes > 0 {
			logf("✗ 财报文件清单不可用，沿用本地财报：%v", err)
			res.filesFailed++
			return complete != "", nil
		}
		return false, fmt.Errorf("财报文件清单：%w", err)
	}
	known, err := r.store.FinFiles(saveCtx)
	if err != nil {
		return false, err
	}
	var todo []ds.FinFile
	total := 0
	for _, f := range files {
		if f.Period < valuationFinFrom {
			continue
		}
		total++
		if finFileDue(f, known[f.Name], r.now()) {
			todo = append(todo, f)
		}
	}
	if len(todo) == 0 {
		return true, r.noteFinFilesComplete(saveCtx)
	}
	logf("个股估值：财报文件 %d 个需要下载（%s 至 %s）", len(todo), todo[0].Period, todo[len(todo)-1].Period)
	// 进度按全部报告期算：首次回填分片执行，每片从头数的话数字会倒退。剩余时间仍按这次要下载的估。
	update(func(s *Status) { s.Total, s.Done, s.planned, s.processed = total, total-len(todo), len(todo), 0 })
	defer update(func(s *Status) { s.planned, s.processed = 0, 0 })
	// 下载与解析并行，入库仍然一个一个来（写库本来就串行）。下好的结果一定交到下面的循环里：
	// 分片到时、让路时别的文件正在入库，这个结果只是在排队，丢掉的话下一片要整个重下。
	type fetched struct {
		file    ds.FinFile
		reports []ds.FinReport
		err     error
	}
	fetchCtx, stop := context.WithCancel(ctx)
	jobs, results := make(chan ds.FinFile), make(chan fetched)
	var wg sync.WaitGroup
	for range min(finFileConc, len(todo)) {
		wg.Go(func() {
			for f := range jobs {
				update(func(s *Status) { s.Current = finFileCurrent + f.Period })
				reports, err := src.FinReports(fetchCtx, f)
				if err == nil && len(reports) == 0 {
					err = errors.New("文件里没有任何股票")
				}
				results <- fetched{f, reports, err}
			}
		})
	}
	go func() {
		defer close(jobs)
		for _, f := range todo {
			select {
			case jobs <- f:
			case <-fetchCtx.Done():
				return
			}
		}
	}()
	go func() { wg.Wait(); close(results) }()
	defer func() { // 提前返回（入库出错）时停掉下载、收走还在路上的结果，不留下还在改任务状态的协程
		stop()
		for range results {
		}
	}()
	missing, blocked := 0, false
	for got := range results {
		f := got.file
		if got.err != nil {
			if fetchCtx.Err() != nil {
				continue // 分片到时、取消，或服务器拒绝后停掉的下载：不算失败
			}
			if why, refused := finRefusal(got.err); refused {
				// 被拒绝或限速：其余几个同时在下的也停掉，过一阵再来。
				blocked = true
				until := r.blockFin(why)
				stop()
				res.filesFailed++
				res.finRefused = true
				logf("✗ 财报 %s：服务器%s，已停掉其余下载，%s 之前不再请求", f.Period, why, until.In(ds.Shanghai).Format("15:04"))
				continue
			}
			res.filesFailed++
			if known[f.Name].Hash == "" {
				missing++ // 这个报告期本地还没有任何版本
			}
			logf("✗ 财报 %s：%v", f.Period, got.err)
			continue
		}
		stored := f
		stored.Hash = finParseVersion + f.Hash
		if err := r.store.SaveFinFile(saveCtx, stored, got.reports, r.now()); err != nil {
			return false, err
		}
		res.files++
		update(func(s *Status) { s.Done, s.processed = s.Done+1, s.processed+1 })
	}
	if ctx.Err() != nil || blocked {
		return false, nil
	}
	if missing > 0 {
		return false, nil
	}
	return true, r.noteFinFilesComplete(saveCtx)
}

type finQuietKey struct{}

// finSem 是下载财报文件的互斥名额（容量 1 的通道：等的时候可以被 ctx 打断）。
func (r *Runner) finSem() chan struct{} {
	r.finBlockMu.Lock()
	defer r.finBlockMu.Unlock()
	if r.finSlot == nil {
		r.finSlot = make(chan struct{}, 1)
	}
	return r.finSlot
}

// PrefetchFinFiles 在后台把个股估值要用的财报文件先下好：它走 HTTP，不占通达信的行情连接，也不占任务槽。
// 首次初始化取全市场日线时调用，日线取完时财报多半已经在本地，估值阶段直接开始算。
// 失败只记日志：估值阶段自己还会再走一遍同样的下载逻辑（已下好的跳过）。返回本地财报是不是齐了。
func (r *Runner) PrefetchFinFiles(ctx context.Context) bool {
	ctx = r.withRuntime(ctx)
	src := r.valuationSource(ctx)
	if src == nil {
		return false
	}
	var res valuationResult
	ok, err := r.syncFinFiles(context.WithValue(ctx, finQuietKey{}, true), context.WithoutCancel(ctx), src, &res)
	if err != nil {
		log.Printf("财报文件预取：%v", err)
	} else if res.files > 0 || res.filesFailed > 0 {
		log.Printf("财报文件预取：下好 %d 个，失败 %d 个", res.files, res.filesFailed)
	}
	return ok && err == nil
}

// settingFinFilesComplete：清单里每个报告期本地都有某个版本时记下时间。之后清单暂时取不到时，据此判断本地财报
// 是不是可以沿用（见 syncFinFiles）。
const settingFinFilesComplete = "valuation.fin_files_complete_at"

func (r *Runner) noteFinFilesComplete(ctx context.Context) error {
	if at, err := r.store.Setting(ctx, settingFinFilesComplete); err == nil && at != "" {
		return nil
	}
	return r.store.SetSetting(ctx, settingFinFilesComplete, r.now().UTC().Format(time.RFC3339))
}

// finRefusal 判断错误是不是服务器明确拒绝或限速（403 / 429），返回给用户看的原因。
func finRefusal(err error) (string, bool) {
	var he *ds.HTTPError
	if errors.As(err, &he) && (he.Status == http.StatusForbidden || he.Status == http.StatusTooManyRequests) {
		return fmt.Sprintf("拒绝了请求（HTTP %d）", he.Status), true
	}
	return "", false
}

// finBlocked 返回财报文件服务器的冷却截止时间与原因（没有在冷却时截止时间为零值）。
func (r *Runner) finBlocked() (time.Time, string) {
	r.finBlockMu.Lock()
	defer r.finBlockMu.Unlock()
	return r.finBlockUntil, r.finBlockWhy
}

func (r *Runner) blockFin(why string) time.Time {
	r.finBlockMu.Lock()
	defer r.finBlockMu.Unlock()
	r.finBlockUntil, r.finBlockWhy = r.now().Add(finBlockCooldown), why
	return r.finBlockUntil
}

// syncShares 补齐还没有股本记录的股票（日常同步拉日线时会顺带更新已有的）。
func (r *Runner) syncShares(ctx, saveCtx context.Context, src ds.ValuationSource, targets []store.ValuationTarget, res *valuationResult) error {
	have, err := r.store.ShareCodes(saveCtx)
	if err != nil {
		return err
	}
	var codes []string
	for _, t := range targets {
		if !have[t.Code] {
			codes = append(codes, t.Code)
		}
	}
	if len(codes) == 0 {
		return nil
	}
	r.logf("个股估值：%d 只股票还没有股本记录，逐只补齐", len(codes))
	r.update(func(s *Status) { s.Total, s.Done, s.Current = len(codes), 0, sharesCurrent })
	conc := min(max(1, r.runtime(ctx).stockConc), valuationShareConc)
	jobs := make(chan string)
	var mu sync.Mutex
	batch := map[string][]ds.ShareChange{}
	var saveErr error
	flush := func() {
		if len(batch) == 0 || saveErr != nil {
			return
		}
		saveErr = r.saveShares(saveCtx, batch)
		batch = map[string][]ds.ShareChange{}
	}
	var wg sync.WaitGroup
	for range conc {
		wg.Go(func() {
			for code := range jobs {
				list, err := src.ShareChanges(ctx, code)
				mu.Lock()
				switch {
				case err != nil && ctx.Err() == nil:
					res.sharesFailed++
					if res.sharesFailed <= 5 {
						r.logf("✗ %s 股本：%v", code, err)
					}
				case err == nil && len(list) > 0:
					batch[code] = list
					res.shares++
					if len(batch) >= 200 {
						flush()
					}
				}
				mu.Unlock()
				r.update(func(s *Status) { s.Done++ })
			}
		})
	}
	for _, code := range codes {
		if ctx.Err() != nil {
			break
		}
		mu.Lock()
		failed := saveErr != nil
		mu.Unlock()
		if failed {
			break
		}
		jobs <- code
	}
	close(jobs)
	wg.Wait()
	flush()
	return saveErr
}

// recomputeValuationLocal 只做估值计算这一步：不取财报清单、不补股本，只读本地数据。首次初始化第二遍把日线取完后用它
// 把估值按完整历史重算；财报没下齐过时不做首次计算（与 syncFinFiles 的口径一致）。返回还没算完的股票数。
func (r *Runner) recomputeValuationLocal(ctx, saveCtx context.Context) (valuationResult, error) {
	return r.recomputeValuationCodes(ctx, saveCtx, nil)
}

// recomputeValuationCodes 同 recomputeValuationLocal，only 不为 nil 时只算其中的股票（单只策略回测前补这一只）。
func (r *Runner) recomputeValuationCodes(ctx, saveCtx context.Context, only map[string]bool) (valuationResult, error) {
	var res valuationResult
	targets, err := r.store.ValuationTargets(saveCtx, ValuationFrom)
	if err != nil {
		return res, err
	}
	if only != nil {
		targets = slices.DeleteFunc(targets, func(t store.ValuationTarget) bool { return !only[t.Code] })
	}
	complete, _ := r.store.Setting(saveCtx, settingFinFilesComplete)
	err = r.computeValuation(ctx, saveCtx, targets, valuationOpts{}, complete != "", &res)
	return res, err
}

// computeValuation 逐批计算并写入。finOK=false（财报文件没下全）时不做首次计算，只续算已有估值的股票。
func (r *Runner) computeValuation(ctx, saveCtx context.Context, targets []store.ValuationTarget, opts valuationOpts, finOK bool, res *valuationResult) error {
	have, err := r.store.ShareCodes(saveCtx)
	if err != nil {
		return err
	}
	// 日线补上了更早历史的股票（stock_list.val_redo）要从头重算：平时只从上次算到的日期往后算，
	// 首次初始化第一遍先按最近一年多的日线算过，之后补上的更早日线不重算就一直没有市值和 PE。
	redo, err := r.store.ValuationRedoCodes(saveCtx)
	if err != nil {
		return err
	}
	// “要从头重算”只对已经算过估值的股票有意义：从来没算过的，第一次算本来就从头算；不在估值范围里的
	//（基金、2015 年以后没有日线的）没有估值可重算。这两种的标记直接清掉，不让它们挡着长历史就绪。
	valued := make(map[string]bool, len(targets))
	for _, t := range targets {
		valued[t.Code] = t.LastVal > 0
	}
	var moot []string
	for code := range redo {
		if !valued[code] {
			moot = append(moot, code)
			delete(redo, code)
		}
	}
	if err := r.store.ClearValuationRedo(saveCtx, moot); err != nil {
		return err
	}
	start := dateInt(ValuationFrom)
	from := map[string]int{}
	versions := map[string]int64{}
	var codes []string
	for _, t := range targets {
		if !have[t.Code] && !opts.history {
			continue // 股本还没取到：下次再算，不用财报期末股本凑数
		}
		f := start
		switch {
		case t.LastVal == 0 && !finOK:
			continue
		case opts.full, t.LastVal == 0:
		case redo[t.Code]:
			// 日线补上了更早的历史：从头重算（f 保持 start）
		case t.LastVal >= t.LastBar && (t.DirtyAfter == 0 || t.DirtyAfter >= t.LastBar):
			continue
		default:
			f = max(start, addDaysInt(t.LastVal, -valuationRevisitDays))
		}
		// 日常增量保留升级订正任务（DirtyAfter=0），只有整段重算才能清掉。
		if t.Revision != 0 && (opts.full || t.DirtyAfter != 0) {
			versions[t.Code] = t.Revision
			if t.DirtyAfter != 0 {
				f = min(f, max(start, addDaysInt(t.DirtyAfter, 1)))
			}
		}
		from[t.Code] = f
		codes = append(codes, t.Code)
	}
	res.pending = len(codes)
	if len(codes) == 0 {
		return nil
	}
	r.logf("个股估值：%d 只股票需要计算", len(codes))
	r.update(func(s *Status) { s.Total, s.Done, s.Current = len(codes), 0, computeCurrent })
	defer func() {
		if res.rows > 0 {
			r.stocksUpdated()
			r.mu.Lock()
			callbacks := slices.Clone(r.onValuationUpdated)
			r.mu.Unlock()
			for _, fn := range callbacks {
				fn()
			}
		}
	}()
	batch := valuationBatch
	if opts.history {
		batch = 20
	}
	for part := range slices.Chunk(codes, batch) {
		if ctx.Err() != nil {
			return nil
		}
		in, err := r.store.LoadValuationInputs(saveCtx, part, from)
		if err != nil {
			return err
		}
		out := make(map[string][]stockval.Row, len(part))
		for _, code := range part {
			if have[code] {
				out[code] = stockval.Compute(in.Bars[code], in.Shares[code], in.Reports[code])
			} else {
				out[code] = nil
			}
		}
		n, err := r.store.SaveComputedValuation(saveCtx, out, versions)
		if err != nil {
			return err
		}
		// 这一批从头算完并落库了：清掉“要从头重算”的标记。清不掉只是下次多算一遍，不丢数。
		var redone []string
		for _, code := range part {
			if redo[code] {
				redone = append(redone, code)
			}
		}
		if err := r.store.ClearValuationRedo(saveCtx, redone); err != nil {
			return err
		}
		res.rows += n
		res.codes += len(part)
		res.pending -= len(part)
		var yield bool
		r.update(func(s *Status) {
			s.Done += len(part)
			yield = s.yield
		})
		if yield {
			break
		}
	}
	return nil
}

func dateInt(s string) int {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return 0
	}
	return t.Year()*10000 + int(t.Month())*100 + t.Day()
}

func addDaysInt(d, days int) int {
	t := time.Date(d/10000, time.Month(d/100%100), d%100, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
	return t.Year()*10000 + int(t.Month())*100 + t.Day()
}

// dividendFrom：现金分红只记这天以后的（股息率按近一年派现算，估值从 2015 年起）。
const dividendFrom = "2014-01-01"

// saveShares 保存股本记录，并把除权除息事件里的每股派现记为现金分红（未确认口径：报告期为空，
// 有财报源给出的已确认记录时以已确认为准），供选股的股息率使用。
func (r *Runner) saveShares(ctx context.Context, shares map[string][]ds.ShareChange) error {
	if err := r.store.SaveShareChanges(ctx, shares); err != nil {
		return err
	}
	var divs []ds.CashDividend
	for code, list := range shares {
		for _, c := range list {
			if c.Cash > 0 && c.Date >= dividendFrom {
				divs = append(divs, ds.CashDividend{Code: code, ExDate: c.Date, CashPerShare: c.Cash})
			}
		}
	}
	if len(divs) == 0 {
		return nil
	}
	return r.store.SaveCashDividends(ctx, divs)
}

const (
	// finOpenRefresh：还在披露期内的报告期文件，哈希变了时最多隔这么久重下一次（财报季每天都有新公告）。
	finOpenRefresh = 12 * time.Hour
	// finClosedRefresh：已过披露期的报告期文件，哈希变了时最多隔这么久重下一次（补登的新股往期、更正）。
	finClosedRefresh = 30 * 24 * time.Hour
	// finOpenAfterDeadline：法定披露截止日之后多久仍按“披露期内”对待（补发、延期披露）。
	finOpenAfterDeadline = 60 * 24 * time.Hour
)

// finParseVersion 是入库时记在文件哈希前的解析版本：解析出的字段变了（如 v2 起写入财务指标）就升级它，
// 已入库的文件会各重新下载解析一次。
const finParseVersion = "v2:"

// finFileDue 判断财报文件要不要下载。通达信每天会重新生成全部文件（实测同一天内 55 个文件的 MD5 全变、
// 大小差一两个字节），只看哈希会天天重下几百 MB：没下过的一定下；披露期内的哈希变了隔 12 小时重下；
// 已过披露期的哈希变了每 30 天才重下一次。
func finFileDue(f ds.FinFile, known store.FinFileState, now time.Time) bool {
	if known.Hash == "" || !strings.HasPrefix(known.Hash, finParseVersion) {
		return true // 没下过，或按旧版解析入库（新版多取了字段，要重新解析一遍）
	}
	if known.Hash == finParseVersion+f.Hash {
		return false
	}
	age := now.Sub(known.SyncedAt)
	deadline := stockval.EffectiveDate(f.Period, "")
	dl := time.Date(deadline/10000, time.Month(deadline/100%100), deadline%100, 0, 0, 0, 0, ds.Shanghai)
	if now.Before(dl.Add(finOpenAfterDeadline)) {
		return age >= finOpenRefresh
	}
	return age >= finClosedRefresh
}
