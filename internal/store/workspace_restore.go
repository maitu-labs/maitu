package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
)

var ErrWorkspaceConfirmation = errors.New("请先预览同一份备份和恢复范围，再确认合并")

type WorkspaceCount struct {
	Added    int `json:"added"`
	Skipped  int `json:"skipped"`
	Unlinked int `json:"unlinked,omitempty"`
}

type WorkspaceReport struct {
	ThermoWarnings    []string                  `json:"thermoWarnings,omitempty"`
	SkippedBindings   int                       `json:"skippedBindings,omitempty"`
	IncompletePresets int                       `json:"incompletePresets,omitempty"`
	Groups            map[string]WorkspaceCount `json:"groups"`
	Confirm           string                    `json:"confirm"`
}

type WorkspaceValidationError struct{ Message string }

func (e *WorkspaceValidationError) Error() string { return e.Message }

func invalidWorkspace(message string, args ...any) error {
	return &WorkspaceValidationError{Message: fmt.Sprintf(message, args...)}
}

type workspaceMerge struct {
	ctx           context.Context
	tx            *sql.Tx
	now           time.Time
	report        *WorkspaceReport
	thermoRefs    map[string]WorkspaceThermo
	portfolioRefs map[string]int64
}

// RestoreWorkspace runs preview against the same transaction as a merge, rolling back the preview.
func (s *Store) RestoreWorkspace(ctx context.Context, backup WorkspaceBackup, selected []string, preview bool, confirmed string, now time.Time) (WorkspaceReport, error) {
	defer s.bumpData()
	var out WorkspaceReport
	if backup.SchemaVersion != WorkspaceVersion {
		return out, invalidWorkspace("仅支持版本 %d 的投研工作区备份", WorkspaceVersion)
	}
	if selected == nil {
		selected = slices.Clone(WorkspaceGroups)
	} else {
		selected = slices.Clone(selected)
	}
	if len(selected) == 0 || len(selected) > len(WorkspaceGroups) {
		return out, invalidWorkspace("请选择要恢复的投研资产")
	}
	slices.Sort(selected)
	for i, key := range selected {
		if !slices.Contains(WorkspaceGroups, key) || (i > 0 && selected[i-1] == key) {
			return out, invalidWorkspace("恢复范围中含未知或重复的资产类别")
		}
	}
	backup.ExportedAt = ""
	encoded, err := json.Marshal(struct {
		Backup   WorkspaceBackup
		Selected []string
	}{backup, selected})
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(encoded)
	out = WorkspaceReport{Groups: map[string]WorkspaceCount{}, Confirm: hex.EncodeToString(sum[:])}
	if !preview && confirmed != out.Confirm {
		return out, ErrWorkspaceConfirmation
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	m := workspaceMerge{ctx: ctx, tx: tx, now: now, report: &out, thermoRefs: map[string]WorkspaceThermo{}, portfolioRefs: map[string]int64{}}
	for _, group := range WorkspaceGroups {
		if !slices.Contains(selected, group) {
			continue
		}
		out.Groups[group] = WorkspaceCount{}
		switch group {
		case "strategies":
			if err = m.strategies(group, backup.Strategies); err == nil {
				err = m.hiddenBuiltins(backup.HiddenBuiltins)
			}
		case "rotations":
			err = m.strategies(group, backup.Rotations)
		case "params":
			err = m.params(backup.Params, backup.SimBindings)
		case "portfolios":
			err = m.portfolios(backup.Portfolios, true)
		case "watchlist":
			err = m.watchlist(backup.Watchlist)
		case "presets":
			err = m.presets(backup.Presets)
		case "alerts":
			err = m.alerts(backup.Alerts)
		case "notes":
			if !slices.Contains(selected, "portfolios") {
				if err = m.portfolios(backup.Portfolios, false); err != nil {
					break
				}
			}
			err = m.notes(backup.Notes)
		}
		if err != nil {
			return WorkspaceReport{}, err
		}
	}
	// v6-W1b：策略跟踪绑定跟着策略类资产恢复（恢复了策略、轮动或温度计参数中任一类时）。
	if slices.ContainsFunc(selected, func(g string) bool { return g == "strategies" || g == "rotations" || g == "params" }) {
		if err := m.simBindings(backup.SimBindings, selected); err != nil {
			return WorkspaceReport{}, err
		}
	}
	if preview {
		return out, nil
	}
	return out, tx.Commit()
}

func (m *workspaceMerge) warnThermo(group string, index int, reason string) {
	m.report.ThermoWarnings = append(m.report.ThermoWarnings, fmt.Sprintf("%s第 %d 项%s", group, index+1, reason))
}

func validWorkspaceBinding(v WorkspaceBinding) bool {
	return validWorkspaceName(strings.TrimSpace(v.AccountName), 40) && ValidSimBindingMode(v.Mode) && v.AllocPct >= 0.01 && v.AllocPct <= 1
}

// simBindings 把绑定挂回同名的现有账户：找不到账户或策略的跳过；不超过每账户 4 条、资金上限合计 100%；
// “自动模拟”一律恢复成“提案审批”（换了机器、数据和体检都要重新确认，不在恢复时开启无人值守下单）。
func (m *workspaceMerge) simBindings(items []WorkspaceBinding, selected []string) error {
	for i, v := range items {
		if !validWorkspaceBinding(v) {
			if strings.HasPrefix(v.StrategyKey, StrategyKeyThermo) {
				if slices.Contains(selected, "params") {
					m.report.SkippedBindings++
					m.warnThermo("模拟跟踪", i, "的账户名、模式或分配比例无效，已跳过。")
				}
				continue
			}
			return invalidWorkspace("备份中的策略跟踪设置无效")
		}
		key := ""
		switch {
		case strings.HasPrefix(v.StrategyKey, "builtin:") && slices.Contains(selected, "strategies"):
			if workspaceBuiltinKey.MatchString(v.StrategyKey) {
				key = v.StrategyKey
			}
		case strings.HasPrefix(v.StrategyKey, "cs:") && v.Spec != nil:
			group := "strategies"
			if v.Spec.Rotation != nil {
				group = "rotations"
			}
			if !slices.Contains(selected, group) {
				continue
			}
			if err := backtest.ValidateCustomSpec(v.Spec); err != nil {
				return invalidWorkspace("备份中有无效的跟踪策略：%s", err)
			}
			spec, err := json.Marshal(v.Spec)
			if err != nil {
				return err
			}
			var id int64
			err = m.tx.QueryRowContext(m.ctx, `SELECT MIN(id) FROM custom_strategy WHERE name=? AND spec_json=? HAVING COUNT(*)=1`, strings.TrimSpace(v.StrategyName), string(spec)).Scan(&id)
			if err == nil {
				key = StrategyKeyCustom + strconv.FormatInt(id, 10)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		case strings.HasPrefix(v.StrategyKey, "thermo:") && slices.Contains(selected, "params"):
			// 只有这次恢复中核实了身份与参数版本的策略才可跟踪。旧备份只接受唯一匹配。
			if ref, ok := m.thermoRefs[v.StrategyKey]; ok && ref.SID != "" && ref.Name == v.StrategyName {
				key = StrategyKeyThermo + ref.SID
			} else {
				m.warnThermo("模拟跟踪", i, "无法唯一匹配温度计策略的名称和版本，已跳过。")
			}
		default:
			continue
		}
		if key == "" {
			m.report.SkippedBindings++
			continue
		}
		var account int64
		if err := m.tx.QueryRowContext(m.ctx, `SELECT COALESCE(MIN(id),0) FROM sim_account WHERE name=? HAVING COUNT(*)=1`, strings.TrimSpace(v.AccountName)).Scan(&account); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if account == 0 || v.Ambiguous {
			m.report.SkippedBindings++
			continue
		}
		var count int
		var total float64
		if err := m.tx.QueryRowContext(m.ctx, `SELECT COUNT(*), COALESCE(SUM(alloc_pct),0) FROM sim_binding WHERE account_id=? AND strategy_key<>?`, account, key).Scan(&count, &total); err != nil {
			return err
		}
		if count >= SimBindingMax || total+v.AllocPct > 1+1e-9 {
			m.report.SkippedBindings++
			continue
		}
		mode := v.Mode
		if mode == SimFollowAuto {
			mode = SimFollowProposal
		}
		if _, err := m.tx.ExecContext(m.ctx, `INSERT OR IGNORE INTO sim_binding(account_id,strategy_key,alloc_pct,mode,created_at,updated_at) VALUES(?,?,?,?,?,?)`,
			account, key, v.AllocPct, mode, ts(m.now), ts(m.now)); err != nil {
			return err
		}
	}
	return nil
}

func validWorkspaceName(name string, limit int) bool {
	return name != "" && len([]rune(name)) <= limit
}

func (m *workspaceMerge) count(group string, added, unlinked bool) {
	v := m.report.Groups[group]
	if added {
		v.Added++
	} else {
		v.Skipped++
	}
	if unlinked {
		v.Unlinked++
	}
	m.report.Groups[group] = v
}

func (m *workspaceMerge) insert(group, query string, args ...any) error {
	r, err := m.tx.ExecContext(m.ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil {
		m.count(group, n > 0, false)
	}
	return err
}

func (m *workspaceMerge) strategies(group string, items []WorkspaceStrategy) error {
	for _, v := range items {
		v.Name = strings.TrimSpace(v.Name)
		if !validWorkspaceName(v.Name, 40) || (v.Spec.Rotation != nil) != (group == "rotations") {
			return invalidWorkspace("备份中的策略名称或类别无效")
		}
		if v.Spec.Plugin != "" && !workspacePluginID.MatchString(v.Spec.Plugin) {
			return invalidWorkspace("备份中的插件标识无效")
		}
		for key := range v.Spec.PluginSettings {
			if workspaceSensitiveKey(key) || !workspacePluginID.MatchString(strings.ToLower(key)) {
				return invalidWorkspace("备份中的策略插件参数包含不支持的字段")
			}
		}
		if err := backtest.ValidateCustomSpec(&v.Spec); err != nil {
			return invalidWorkspace("备份中有无效策略：%s", err)
		}
		spec, err := json.Marshal(v.Spec)
		if err != nil {
			return err
		}
		source := v.Source
		if source != StrategySourceAI {
			source = StrategySourceUser
		}
		origin := "{}"
		if len(v.Origin) <= 4096 {
			origin = normalizeOrigin(v.Origin)
		}
		version := CustomSpecVersion(v.Spec)
		r, err := m.tx.ExecContext(m.ctx, `INSERT INTO custom_strategy(name,description,spec_json,created_at,updated_at,watch_enabled,source,origin_json,spec_version,track_only)
			SELECT ?,?,?,?,?,?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM custom_strategy WHERE name=? AND description=? AND spec_json=?)`,
			v.Name, v.Description, string(spec), ts(m.now), ts(m.now), v.WatchEnabled, source, origin, version, v.TrackOnly, v.Name, v.Description, string(spec))
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		m.count(group, n > 0, false)
		if n == 0 {
			continue
		}
		id, err := r.LastInsertId()
		if err != nil {
			return err
		}
		key := StrategyKeyCustom + strconv.FormatInt(id, 10)
		if _, err := appendStrategyVersion(m.ctx, m.tx, key, version, string(spec), "", origin, m.now); err != nil {
			return err
		}
		if v.Hidden {
			if err := m.hide(key); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *workspaceMerge) hide(key string) error {
	_, err := m.tx.ExecContext(m.ctx, `INSERT INTO strategy_pref(key,hidden,updated_at) VALUES(?,1,?) ON CONFLICT(key) DO UPDATE SET hidden=1, updated_at=excluded.updated_at`, key, ts(m.now))
	return err
}

var workspaceBuiltinKey = regexp.MustCompile(`^builtin:[a-z0-9-]{1,40}$`)

// hiddenBuiltins 恢复内置策略的隐藏状态（随“单标的策略”一起恢复，不单独计数）。
func (m *workspaceMerge) hiddenBuiltins(keys []string) error {
	if len(keys) > 100 {
		return invalidWorkspace("备份中的隐藏策略过多")
	}
	for _, key := range keys {
		if !workspaceBuiltinKey.MatchString(key) {
			return invalidWorkspace("备份中的隐藏策略标识无效")
		}
		if err := m.hide(key); err != nil {
			return err
		}
	}
	return nil
}

var workspaceSID = regexp.MustCompile(`^[0-9a-f]{12}$`)

// 旧备份只在当前版本上保存策略名，原 sid 仅见于跟踪。只接受名称和跟踪键一一对应的匹配。
// 如果 sid 恰为旧参数的哈希，它是升级前的首版。其他历史归属无法从旧文件可靠推断。
func legacyThermoIDs(items []WorkspaceParams, bindings []WorkspaceBinding) (map[string]string, map[string]bool) {
	names := map[string]int{}
	reserved := map[string]bool{}
	for _, v := range items {
		for _, ref := range v.Identities {
			reserved[ref.SID] = true
		}
		if v.Identities == nil && v.Strategy != "" {
			names[v.Strategy]++
		}
	}
	ids := map[string]string{}
	owners := map[string]string{}
	for _, b := range bindings {
		sid, ok := strings.CutPrefix(b.StrategyKey, StrategyKeyThermo)
		if !ok || !workspaceSID.MatchString(sid) || !validWorkspaceBinding(b) || reserved[sid] || names[b.StrategyName] != 1 {
			continue
		}
		if prev, seen := ids[b.StrategyName]; seen && prev != sid {
			ids[b.StrategyName] = ""
		} else {
			ids[b.StrategyName] = sid
		}
		if prev, seen := owners[sid]; seen && prev != b.StrategyName {
			owners[sid] = ""
		} else {
			owners[sid] = b.StrategyName
		}
	}
	for name, id := range ids {
		if owners[id] != name {
			delete(ids, name)
		} else {
			reserved[id] = true
		}
	}
	return ids, reserved
}

// 无跟踪的旧策略只能按名称和当前参数去重。首版哈希可能已归跟踪中的另一条策略，
// 本地删除策略留下的版本历史也不能让重建的策略继承。
func (m *workspaceMerge) legacyThermoSID(name, version string, reserved map[string]bool) (string, error) {
	var exists bool
	if err := m.tx.QueryRowContext(m.ctx, "SELECT EXISTS(SELECT 1 FROM strategy_thermo WHERE version=? AND name=?)", version, name).Scan(&exists); err != nil || exists {
		return "", err
	}
	for sid := version; ; sid = newStrategySID() {
		if reserved[sid] {
			continue
		}
		if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS(SELECT 1 FROM strategy_thermo WHERE sid=?)
			OR EXISTS(SELECT 1 FROM strategy_version WHERE key=?)`, sid, StrategyKeyThermo+sid).Scan(&exists); err != nil {
			return "", err
		}
		if !exists {
			return sid, nil
		}
	}
}

func (m *workspaceMerge) restoreLegacyThermo(i int, v WorkspaceParams, sid string, reserved map[string]bool, params map[string]string) error {
	if v.Strategy == "" {
		return nil
	}
	if !validWorkspaceName(strings.TrimSpace(v.Strategy), 40) {
		m.count("thermoStrategies", false, false)
		m.warnThermo("参数集", i, "的策略名无效，已跳过策略。")
		return nil
	}
	version := v.Params.Version()
	tracked := sid != ""
	if !tracked {
		var err error
		sid, err = m.legacyThermoSID(v.Strategy, version, reserved)
		if err != nil {
			return err
		}
		if sid == "" {
			m.count("thermoStrategies", false, false)
			return nil
		}
	} else {
		var deleted bool
		if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS(SELECT 1 FROM strategy_version WHERE key=?)
			AND NOT EXISTS(SELECT 1 FROM strategy_thermo WHERE sid=?)`, StrategyKeyThermo+sid, sid).Scan(&deleted); err != nil {
			return err
		}
		if deleted {
			m.count("thermoStrategies", false, false)
			m.warnThermo("参数集", i, "对应的策略已在本地删除，已跳过旧身份。")
			return nil
		}
	}
	ref := WorkspaceThermo{SID: sid, Name: v.Strategy, Hidden: v.Hidden}
	if tracked && sid != version && params[sid] != "" {
		ref.History = []string{sid}
	}
	if err := m.thermoStrategy(ref, version, params); err != nil {
		return err
	}
	key := StrategyKeyThermo + sid
	if !tracked {
		delete(m.thermoRefs, key)
	} else if m.thermoRefs[key].SID == "" {
		m.warnThermo("参数集", i, "对应的本地策略已改名或更换版本，未覆盖。")
	}
	return nil
}

func (m *workspaceMerge) thermoStrategy(ref WorkspaceThermo, version string, params map[string]string) error {
	if !workspaceSID.MatchString(ref.SID) || !validWorkspaceName(strings.TrimSpace(ref.Name), 40) {
		return invalidWorkspace("备份中的温度计策略标识或名称无效")
	}
	key := StrategyKeyThermo + ref.SID
	if _, exists := m.thermoRefs[key]; exists {
		return invalidWorkspace("备份中有重复的温度计策略标识")
	}
	var localName, localVersion string
	err := m.tx.QueryRowContext(m.ctx, "SELECT name,version FROM strategy_thermo WHERE sid=?", ref.SID).Scan(&localName, &localVersion)
	added := errors.Is(err, sql.ErrNoRows)
	m.count("thermoStrategies", added, false)
	if added {
		if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO strategy_thermo(sid,name,version,created_at,updated_at) VALUES(?,?,?,?,?)`, ref.SID, ref.Name, version, ts(m.now), ts(m.now)); err != nil {
			return err
		}
		if ref.Hidden {
			if err := m.hide(key); err != nil {
				return err
			}
		}
	} else if err != nil {
		return err
	} else if localName != ref.Name || localVersion != version {
		// 占住冲突键，但不把跟踪挂到已修改的本地策略上。
		m.thermoRefs[key] = WorkspaceThermo{}
		return nil
	}
	if !added {
		m.thermoRefs[key] = ref
		return nil
	}
	for _, v := range append(slices.Clone(ref.History), version) {
		raw, ok := params[v]
		if !ok {
			return invalidWorkspace("备份中的温度计策略缺少历史参数")
		}
		if _, err := appendStrategyVersion(m.ctx, m.tx, key, v, raw, "", "{}", m.now); err != nil {
			return err
		}
	}
	m.thermoRefs[key] = ref
	return nil
}

func (m *workspaceMerge) params(items []WorkspaceParams, bindings []WorkspaceBinding) error {
	params := map[string]string{}
	var added []string
	m.report.Groups["thermoStrategies"] = WorkspaceCount{}
	skipped := map[int]bool{}
	for i, v := range items {
		v.Name = strings.TrimSpace(v.Name)
		if err := v.Params.Validate(); err != nil || !validWorkspaceName(v.Name, 80) {
			if v.Identities != nil {
				if err != nil {
					return invalidWorkspace("备份中有无效参数集：%s", err)
				}
				return invalidWorkspace("备份中的参数集名称无效")
			}
			skipped[i] = true
			m.count("params", false, false)
			if v.Strategy != "" {
				m.count("thermoStrategies", false, false)
			}
			m.warnThermo("参数集", i, "的名称或参数无效，已跳过该项及其策略。")
			continue
		}
		raw, err := json.Marshal(v.Params)
		if err != nil {
			return err
		}
		version := v.Params.Version()
		params[version] = string(raw)
		result, err := m.tx.ExecContext(m.ctx, `INSERT INTO param_set(version,name,params_json,is_active,created_at) VALUES(?,?,?,0,?) ON CONFLICT(version) DO NOTHING`, version, v.Name, string(raw), ts(m.now))
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		m.count("params", n > 0, false)
		if n > 0 {
			added = append(added, version)
		}
	}
	// 参数行的顺序与身份无关。先收齐各版本，再恢复当前身份和历史，最后才允许解析跟踪。
	ids, reserved := legacyThermoIDs(items, bindings)
	for i, v := range items {
		if skipped[i] {
			continue
		}
		if v.Identities != nil {
			version := v.Params.Version()
			for _, ref := range v.Identities {
				if err := m.thermoStrategy(ref, version, params); err != nil {
					return err
				}
			}
			continue
		}
		if err := m.restoreLegacyThermo(i, v, ids[v.Strategy], reserved, params); err != nil {
			return err
		}
	}
	// 旧文件中无法归属的历史、跳过的冲突及未绑定参数仍可查看，后续对账不能将其注册成新策略。
	for _, version := range added {
		if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO meta(key,value)
 SELECT 'workspace.param_only.'||version,created_at FROM param_set p
 WHERE version=? AND NOT EXISTS (SELECT 1 FROM strategy_thermo WHERE version=p.version)
 AND NOT EXISTS(SELECT 1 FROM strategy_version v JOIN strategy_thermo t ON v.key='thermo:'||t.sid WHERE v.spec_version=p.version)
 ON CONFLICT(key) DO UPDATE SET value=excluded.value`, version); err != nil {
			return err
		}
	}
	return nil
}

func validWorkspaceWatch(kind, code string) bool {
	if kind == SecUS {
		return IsIntlSymbol(code) // 美股自选随备份导出，恢复时按美股代码校验
	}
	return (kind == SecStock || kind == SecFund || kind == SecOFund) && alertCNCode.MatchString(code)
}

func (m *workspaceMerge) portfolios(items []WorkspacePortfolio, write bool) error {
	for _, v := range items {
		v.Name = strings.TrimSpace(v.Name)
		if !validWorkspaceName(v.Name, 40) || !validWorkspaceName(v.Ref, 40) || len([]rune(v.Note)) > 500 || len(v.Items) < 1 || len(v.Items) > 100 {
			return invalidWorkspace("备份中的投资组合名称、引用或持仓数量无效")
		}
		if _, duplicate := m.portfolioRefs[v.Ref]; duplicate {
			return invalidWorkspace("备份中有重复的组合引用")
		}
		if v.Start != "" {
			if _, err := time.Parse(time.DateOnly, v.Start); err != nil {
				return invalidWorkspace("备份中的组合起始日期无效")
			}
		}
		positions := slices.Clone(v.Items)
		slices.SortFunc(positions, func(a, b PortfolioItem) int { return strings.Compare(a.Kind+":"+a.Code, b.Kind+":"+b.Code) })
		for i := range positions {
			p := &positions[i]
			if !validWorkspaceWatch(p.Kind, p.Code) || !(p.Weight > 0 && p.Weight <= 1e6) || (i > 0 && positions[i-1].Kind == p.Kind && positions[i-1].Code == p.Code) {
				return invalidWorkspace("备份中的组合持仓类别、代码或权重无效")
			}
			p.Name = ""
		}
		candidates, err := workspaceRows(m.ctx, m.tx, `SELECT id FROM portfolio WHERE name=? AND note=? AND start_date=? ORDER BY id`, func(row scanner) (int64, error) {
			var id int64
			err := row.Scan(&id)
			return id, err
		}, v.Name, v.Note, v.Start)
		if err != nil {
			return err
		}
		var id int64
		for _, candidate := range candidates {
			existing, err := workspacePortfolioItems(m.ctx, m.tx, candidate)
			if err != nil {
				return err
			}
			if slices.Equal(existing, positions) {
				id = candidate
				break
			}
		}
		if write {
			added := id == 0
			if added {
				id, err = savePortfolioTx(m.ctx, m.tx, Portfolio{Name: v.Name, Note: v.Note, Start: v.Start, Items: positions}, m.now)
				if err != nil {
					return err
				}
			}
			m.count("portfolios", added, false)
		}
		m.portfolioRefs[v.Ref] = id
	}
	return nil
}

func (m *workspaceMerge) watchlist(items []WorkspaceWatch) error {
	for _, v := range items {
		if !validWorkspaceWatch(v.Kind, v.Code) {
			return invalidWorkspace("备份中的自选证券代码或类别无效")
		}
		if err := m.insert("watchlist", `INSERT INTO stock_watch(kind,code,added_at) VALUES(?,?,?) ON CONFLICT DO NOTHING`, v.Kind, v.Code, ts(m.now)); err != nil {
			return err
		}
		if v.Kind == SecOFund {
			if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO fund_watch(code,added_at) VALUES(?,?) ON CONFLICT DO NOTHING`, v.Code, ts(m.now)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *workspaceMerge) presets(items []WorkspacePreset) error {
	for _, v := range items {
		v.Name = strings.TrimSpace(v.Name)
		if v.Omitted {
			m.report.IncompletePresets++
		}
		clean := cleanWorkspaceFilters(v.Filters)
		if !validWorkspaceName(v.Name, 32) || len(clean) != len(v.Filters) {
			return invalidWorkspace("备份中的选股方案名称或筛选字段无效")
		}
		filter, err := json.Marshal(clean)
		if err != nil {
			return err
		}
		if len(filter) > 8192 {
			return invalidWorkspace("备份中的选股条件数据过大")
		}
		if err := m.insert("presets", `INSERT INTO screener_preset(name,filters_json,created_at) VALUES(?,?,?) ON CONFLICT(name) DO NOTHING`, v.Name, string(filter), ts(m.now)); err != nil {
			return err
		}
	}
	return nil
}

func (m *workspaceMerge) alerts(items []WorkspaceAlert) error {
	for _, v := range items {
		a := PriceAlert{Kind: v.Kind, Code: v.Code, Name: v.Name, Metric: v.Metric, Op: v.Op, Threshold: v.Threshold, CooldownMin: v.CooldownMin, Enabled: v.Enabled, Note: v.Note}
		if err := a.Validate(); err != nil {
			return invalidWorkspace("备份中有无效告警：%s", err)
		}
		if err := m.insert("alerts", `INSERT INTO price_alert(kind,code,name,metric,op,threshold,cooldown_min,enabled,note,created_at)
			SELECT ?,?,?,?,?,?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM price_alert WHERE kind=? AND code=? AND name=? AND metric=? AND op=? AND threshold=? AND cooldown_min=? AND note=?)`,
			a.Kind, a.Code, a.Name, a.Metric, a.Op, a.Threshold, a.CooldownMin, a.Enabled, a.Note, m.now.UnixMilli(), a.Kind, a.Code, a.Name, a.Metric, a.Op, a.Threshold, a.CooldownMin, a.Note); err != nil {
			return err
		}
	}
	return nil
}

func (m *workspaceMerge) notes(items []WorkspaceNote) error {
	for _, v := range items {
		v.Title, v.Target, v.Tags = strings.TrimSpace(v.Title), strings.TrimSpace(v.Target), strings.TrimSpace(v.Tags)
		if !validWorkspaceName(v.Title, 120) || len([]rune(v.Content)) > 20000 || strings.HasPrefix(v.Target, "portfolio:") {
			return invalidWorkspace("备份中的研究笔记标题、内容或绑定无效")
		}
		if v.PortfolioRef != "" {
			id := m.portfolioRefs[v.PortfolioRef]
			if id == 0 {
				m.count("notes", false, true)
				continue
			}
			v.Target = fmt.Sprintf("portfolio:%d", id)
		} else if v.Target == "" {
			v.Target = "general"
		}
		for _, date := range []*string{&v.CreatedAt, &v.UpdatedAt} {
			if *date == "" {
				*date = ts(m.now)
			} else if at, err := time.Parse(time.RFC3339, *date); err != nil {
				return invalidWorkspace("备份中的研究笔记时间无效")
			} else {
				*date = ts(at)
			}
		}
		if err := m.insert("notes", `INSERT INTO research_note(target,title,content,tags,created_at,updated_at)
			SELECT ?,?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM research_note WHERE target=? AND title=? AND content=? AND tags=?)`,
			v.Target, v.Title, v.Content, v.Tags, v.CreatedAt, v.UpdatedAt, v.Target, v.Title, v.Content, v.Tags); err != nil {
			return err
		}
	}
	return nil
}
