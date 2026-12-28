package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// 模拟交易：账户、委托、调仓预览。与券商无关，只用本地日线撮合。

func (s *Server) simAccounts(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.SimAccounts(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": list, "defaults": sim.DefaultParams()})
}

func (s *Server) createSimAccount(w http.ResponseWriter, r *http.Request) {
	req := store.SimAccount{Params: sim.DefaultParams()}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	req.Name, req.Note = strings.TrimSpace(req.Name), strings.TrimSpace(req.Note)
	switch {
	case req.Name == "" || len([]rune(req.Name)) > 40:
		writeErr(w, http.StatusBadRequest, "账户名称须为 1–40 个字符")
		return
	case !(req.Cash >= 1000 && req.Cash <= 1e10):
		writeErr(w, http.StatusBadRequest, "初始资金须在 1,000 – 100 亿元之间")
		return
	}
	if err := req.Params.Validate(); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	if req.Start == "" {
		req.Start = s.now().In(ds.Shanghai).Format("2006-01-02")
	} else if _, err := time.Parse("2006-01-02", req.Start); err != nil {
		writeErr(w, http.StatusBadRequest, "起始日格式应为 YYYY-MM-DD")
		return
	}
	id, err := s.store.CreateSimAccount(r.Context(), req, s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"id": id})
}

func pathID(r *http.Request, key string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(key), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) deleteSimAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	if err := s.store.DeleteSimAccount(r.Context(), id); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// simAccount 回放账户（顺带保存新的撮合结果）并返回持仓、资金、净值、委托。
func (s *Server) simAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	now := s.now()
	v, prices, err := job.LoadSim(r.Context(), s.store, s.hub, market.CN, id, nil, now)
	if s.simErr(w, err) {
		return
	}
	for _, o := range v.Orders { // 持仓都来自委托：缺名称的交给后台补名
		if v.Names[o.Code] == "" {
			s.names.Request(o.Code)
		}
	}
	rules, err := s.store.SimRiskRules(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	// 风控额度占用随账户视图一起返回：下单后一次刷新同时更新持仓与进度条，数字与提交时的 sim.Checkers 同口径。
	usage := sim.NewRiskUsage(rules, v.State, v.Orders, now.In(ds.Shanghai).Format("2006-01-02"), prices)
	// v6-W1a：每只持仓按策略拆分的名下数量（与调仓同一口径），其余算手工。
	owned, err := job.HoldingOwners(r.Context(), s.store, v)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		*job.SimView
		ReplayVersion string                        `json:"replayVersion"`
		RiskUsage     sim.RiskUsage                 `json:"riskUsage"`
		Owned         map[string][]job.HoldingOwner `json:"owned"`
	}{v, replayVersion(v), usage, owned})
}

func (s *Server) simErr(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, sql.ErrNoRows):
		writeErr(w, http.StatusNotFound, "账户不存在")
	case errors.Is(err, job.ErrNeedSync):
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code": http.StatusBadRequest, "reason": "missing-core",
			"error": "模拟账户仍在，等待初始化补齐核心指标后才能查看持仓和策略跟踪。",
		})
	case errors.Is(err, store.ErrSimProposalChanged):
		writeInternal(w, http.StatusConflict, err)
	default:
		writeInternal(w, http.StatusBadRequest, err)
	}
	return true
}

// placeSimOrders 提交一批委托（手工或调仓预览确认后），整批通过风控检查才提交。
func (s *Server) placeSimOrders(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	var req struct {
		Source string      `json:"source"`
		Orders []sim.Order `json:"orders"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	switch req.Source {
	case "manual", "rebalance", "strategy":
	default:
		writeErr(w, http.StatusBadRequest, "来源须为 manual / rebalance / strategy")
		return
	}
	for i := range req.Orders {
		req.Orders[i].Note = truncateRunes(strings.TrimSpace(req.Orders[i].Note), 200)
	}
	ids, err := job.PlaceSimOrders(r.Context(), s.store, s.hub, market.CN, id, req.Orders, req.Source, s.now())
	if s.simErr(w, err) {
		return
	}
	s.audit(r.Context(), "sim.order", strconv.FormatInt(id, 10), map[string]any{"source": req.Source, "count": len(ids)})
	writeJSON(w, http.StatusOK, map[string]any{"ids": ids})
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func (s *Server) cancelSimOrder(w http.ResponseWriter, r *http.Request) {
	id, ok1 := pathID(r, "id")
	oid, ok2 := pathID(r, "oid")
	if !ok1 || !ok2 {
		writeErr(w, http.StatusNotFound, "委托不存在")
		return
	}
	if err := s.store.CancelSimOrder(r.Context(), id, oid, s.now()); errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusConflict, "只能撤销待成交的委托")
		return
	} else if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// planSimRebalance 生成调仓预览（不提交）：支持「按组合权重」「按组合权重 × 今日大盘温度计仓位」或「单只代理 ETF 跟踪温度计仓位」。
func (s *Server) planSimRebalance(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	var req struct {
		PortfolioID    int64  `json:"portfolioId"`
		StrategyCode   string `json:"strategyCode"`
		UseThermometer bool   `json:"useThermometer"`
		// FollowAdvice：首页“按建议调仓”。有持仓时把现有持仓等比例缩放到建议总仓位，空仓时用 StrategyCode（默认 510300）承接。
		FollowAdvice bool `json:"followAdvice"`
		// ConfirmSellOthers：目标组合（含单只代理 ETF）方式下同时卖出目标之外的持仓。不带时这些持仓不动，只列在 outOfTarget 里。
		ConfirmSellOthers bool `json:"confirmSellOthers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	var targets []sim.Target
	var note string
	var pos *job.StrategyPosition
	// 范围（方案 v6 §4.5）：只有“按首页建议”覆盖全部持仓；目标组合和代理 ETF 只动目标里的证券。
	opt := job.PlanOptions{Mode: job.PlanPortfolio, SellOthers: req.ConfirmSellOthers}
	// 提交时的委托来源：只按组合权重调仓、以及人工预览后确认的“按建议调仓”记为 rebalance，其余跟温度计仓位的记为 strategy。
	source := "strategy"
	switch {
	case req.FollowAdvice:
		proxy := req.StrategyCode
		if proxy == "" {
			proxy = "510300"
		}
		if !reFundCode.MatchString(proxy) {
			writeErr(w, http.StatusBadRequest, "证券代码应为 6 位数字")
			return
		}
		sp, err := job.ThermometerPosition(r.Context(), s.store, s.hub, market.CN, s.now())
		if err != nil {
			writeInternal(w, thermometerPositionStatus(err), err)
			return
		}
		pos = &sp
		v, err := job.PreviewSim(r.Context(), s.store, s.hub, market.CN, id, s.now())
		if s.simErr(w, err) {
			return
		}
		targets = job.AdviceTargets(v.State, sp.Weight, proxy)
		pct := strconv.Itoa(int(sp.Weight*100+0.5)) + "%"
		if len(targets) == 1 && targets[0].Code == proxy && len(v.State.Positions) == 0 {
			note = "按建议仓位 " + pct + " 买入 " + proxy + "（空仓时由宽基 ETF 承接）"
		} else {
			note = "按建议仓位 " + pct + " 等比例调整现有持仓"
		}
		source = "rebalance"
		opt = job.PlanOptions{Mode: job.PlanAll}
	case req.PortfolioID > 0:
		p, err := s.store.Portfolio(r.Context(), req.PortfolioID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "组合不存在")
			return
		}
		if targets, err = job.PortfolioTargets(p); err != nil {
			writeInternal(w, http.StatusBadRequest, err)
			return
		}
		if req.UseThermometer {
			sp, err := job.ThermometerPosition(r.Context(), s.store, s.hub, market.CN, s.now())
			if err != nil {
				writeInternal(w, thermometerPositionStatus(err), err)
				return
			}
			pos = &sp
			for i := range targets {
				targets[i].Weight *= sp.Weight
			}
			note = "按组合“" + p.Name + "” × 大盘温度目标仓位（" + strconv.Itoa(int(sp.Weight*100+0.5)) + "%）调仓"
		} else {
			note = "按组合“" + p.Name + "”的目标权重调仓"
			source = "rebalance"
		}
	case req.StrategyCode != "":
		if !reFundCode.MatchString(req.StrategyCode) {
			writeErr(w, http.StatusBadRequest, "证券代码应为 6 位数字")
			return
		}
		sp, err := job.ThermometerPosition(r.Context(), s.store, s.hub, market.CN, s.now())
		if err != nil {
			writeInternal(w, thermometerPositionStatus(err), err)
			return
		}
		pos = &sp
		targets = []sim.Target{{Code: req.StrategyCode, Weight: sp.Weight}}
		note = "按大盘温度目标仓位调仓（" + sp.Date + "）"
	default:
		writeErr(w, http.StatusBadRequest, "须指定组合或策略代理证券")
		return
	}
	plan, err := job.PlanRebalance(r.Context(), s.store, s.hub, market.CN, id, targets, note, s.now(), opt)
	if s.simErr(w, err) {
		return
	}
	if plan.Orders == nil {
		plan.Orders = []sim.Order{}
	}
	names := s.planNames(r.Context(), plan)
	// 逐笔预检风控（与提交同一套 sim.Checkers），预览里就告诉用户哪笔会被拒、为什么；提交时仍会完整重新校验。
	checks := []string{}
	if len(plan.Orders) > 0 {
		if checks, err = job.PreviewSimOrderChecks(r.Context(), s.store, s.hub, market.CN, id, plan.Orders, source, s.now()); s.simErr(w, err) {
			return
		}
	}
	resp := planResponse(plan)
	resp["plan"], resp["strategy"], resp["names"], resp["checks"], resp["source"] = plan, pos, names, checks, source
	if opt.Mode == job.PlanPortfolio && resp["outOfTarget"] == nil {
		resp["outOfTarget"] = []job.PlanHolding{}
	}
	writeJSON(w, http.StatusOK, resp)
}

// planNames 返回预览里出现的证券简称：委托、不会动的持仓、目标之外的持仓（股票与场内基金都查）。
func (s *Server) planNames(ctx context.Context, plan *job.RebalancePlan) map[string]string {
	return s.lookupPlanNames(ctx, plan, true)
}

func (s *Server) lookupPlanNames(ctx context.Context, plan *job.RebalancePlan, requestMissing bool) map[string]string {
	var codes []string
	for _, o := range plan.Orders {
		codes = append(codes, o.Code)
	}
	for _, h := range append(slices.Clone(plan.Protected), plan.OutOfTarget...) {
		codes = append(codes, h.Code)
	}
	secs := make([]store.Security, 0, len(codes)*2)
	for _, c := range codes {
		secs = append(secs, store.Security{Kind: store.SecStock, Code: c}, store.Security{Kind: store.SecFund, Code: c})
	}
	var rawNames map[string]string
	if requestMissing {
		rawNames = s.secNames(ctx, secs)
	} else {
		// 试算时名称缺失也不能触发后台补名写库。
		rawNames, _ = s.store.SecurityNames(ctx, secs)
	}
	names := map[string]string{}
	for _, c := range codes {
		if n := rawNames["stock:"+c]; n != "" {
			names[c] = n
		} else if n := rawNames["fund:"+c]; n != "" {
			names[c] = n
		}
	}
	return names
}

// simRisk 返回模拟盘全局风控规则（含熔断状态）。
func (s *Server) simRisk(w http.ResponseWriter, r *http.Request) {
	rules, err := s.store.SimRiskRules(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

// saveSimRisk 保存风控限额与名单；熔断状态只能经 /api/sim/halt 切换，这里保留原值。
func (s *Server) saveSimRisk(w http.ResponseWriter, r *http.Request) {
	var req sim.RiskRules
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "风控规则格式无效")
		return
	}
	req = req.Normalize()
	if err := req.Validate(); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	unlock := s.store.LockSimOrders()
	defer unlock()
	cur, err := s.store.SimRiskRules(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	req.Halted, req.HaltReason, req.HaltedAt = cur.Halted, cur.HaltReason, cur.HaltedAt
	if err := s.store.SaveSimRiskRules(r.Context(), req); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "sim.risk.update", "sim", map[string]any{"maxDailyBuy": req.MaxDailyBuy, "maxPositionPct": req.MaxPositionPct,
		"maxDailyOrders": req.MaxDailyOrders, "whitelist": len(req.Whitelist), "blacklist": len(req.Blacklist), "rejectST": req.RejectST})
	writeJSON(w, http.StatusOK, req.Normalize())
}

// simHalt 开启或解除模拟盘全局熔断：开启后拒绝一切买入与自动跟单，人工卖出仍可降仓。
func (s *Server) simHalt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Halted bool   `json:"halted"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	unlock := s.store.LockSimOrders()
	defer unlock()
	rules, err := s.store.SimRiskRules(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	rules.Halted, rules.HaltReason, rules.HaltedAt = req.Halted, "", ""
	if req.Halted {
		rules.HaltReason = truncateRunes(strings.TrimSpace(req.Reason), 100)
		rules.HaltedAt = s.now().In(ds.Shanghai).Format(time.DateTime)
	}
	if err := s.store.SaveSimRiskRules(r.Context(), rules); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	action := "sim.halt.off"
	if req.Halted {
		action = "sim.halt.on"
	}
	s.audit(r.Context(), action, "sim", map[string]any{"reason": rules.HaltReason})
	writeJSON(w, http.StatusOK, rules)
}

// thermometerPositionStatus：估值档未知是数据不足，返回 409 并把原因告诉用户；其余按内部错误处理。
func thermometerPositionStatus(err error) int {
	if errors.Is(err, job.ErrValuationUnknown) {
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}
