package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
)

const WorkspaceVersion = 1

var WorkspaceGroups = []string{"strategies", "rotations", "params", "portfolios", "watchlist", "presets", "alerts", "notes"}

type WorkspaceBackup struct {
	SchemaVersion int                  `json:"schemaVersion"`
	ExportedAt    string               `json:"exportedAt,omitempty"`
	Strategies    []WorkspaceStrategy  `json:"strategies"`
	Rotations     []WorkspaceStrategy  `json:"rotations"`
	Params        []WorkspaceParams    `json:"params"`
	Portfolios    []WorkspacePortfolio `json:"portfolios"`
	Watchlist     []WorkspaceWatch     `json:"watchlist"`
	Presets       []WorkspacePreset    `json:"presets"`
	Alerts        []WorkspaceAlert     `json:"alerts"`
	Notes         []WorkspaceNote      `json:"notes"`
	// v6-W2：已隐藏的内置策略（builtin:*）。用户策略的隐藏状态跟着各自的条目走（id 换机后会变）。
	HiddenBuiltins []string `json:"hiddenBuiltins,omitempty"`
	// v6-W1b：模拟盘的策略跟踪绑定。账户本身不在备份里，恢复时只挂到同名的现有账户上；策略按可移植的引用找回
	// （内置按 key，自定义 / 轮动按名称 + spec，温度计按原策略键及参数版本；多因子方案不在备份里，跳过）。
	SimBindings []WorkspaceBinding `json:"simBindings,omitempty"`
}

// WorkspaceBinding 是一条可移植的策略跟踪绑定。
type WorkspaceBinding struct {
	AccountName  string               `json:"accountName"`
	StrategyKey  string               `json:"strategyKey"`         // 导出时的 key（只有 builtin:* 能原样恢复）
	Ambiguous    bool                 `json:"ambiguous,omitempty"` // 源账户重名，不能仅按名称恢复
	StrategyName string               `json:"strategyName,omitempty"`
	Spec         *backtest.CustomSpec `json:"spec,omitempty"` // cs:*：按名称 + spec 找回恢复后的 id
	AllocPct     float64              `json:"allocPct"`
	Mode         string               `json:"mode"`
}

type WorkspaceStrategy struct {
	Name         string              `json:"name"`
	Description  string              `json:"description"`
	Spec         backtest.CustomSpec `json:"spec"`
	WatchEnabled bool                `json:"watchEnabled"`
	// v6-W2 策略注册表的新列与隐藏状态；旧备份没有这些字段时取默认值（来源“我的”、不隐藏）。
	Source    string          `json:"source,omitempty"`
	Origin    json.RawMessage `json:"origin,omitempty"`
	TrackOnly bool            `json:"trackOnly,omitempty"`
	Hidden    bool            `json:"hidden,omitempty"`
}

type WorkspaceParams struct {
	Name   string        `json:"name"`
	Params engine.Params `json:"params"`
	// 同一参数版本可以被多个独立策略引用。旧备份只有下面两个单策略字段。
	Identities []WorkspaceThermo `json:"identities"` // 新导出的非当前参数行也写空数组，区别于旧备份。
	// v6-W2：这组参数是某条用户温度计策略的当前版本时，记下策略名与隐藏状态，恢复时重建策略身份。
	Strategy string `json:"strategy,omitempty"`
	Hidden   bool   `json:"hidden,omitempty"`
}

type WorkspaceThermo struct {
	SID     string   `json:"sid"`
	History []string `json:"history,omitempty"` // 按登记顺序引用同一备份中的参数版本。
	Name    string   `json:"name"`
	Hidden  bool     `json:"hidden,omitempty"`
}

type WorkspacePortfolio struct {
	Ref   string          `json:"ref"`
	Name  string          `json:"name"`
	Note  string          `json:"note"`
	Start string          `json:"start"`
	Items []PortfolioItem `json:"items"`
}

type WorkspaceWatch struct {
	Kind string `json:"kind"`
	Code string `json:"code"`
}

type WorkspacePreset struct {
	Omitted bool                       `json:"omitted,omitempty"`
	Name    string                     `json:"name"`
	Filters map[string]json.RawMessage `json:"filters"`
}

type WorkspaceAlert struct {
	Kind        string  `json:"kind"`
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Metric      string  `json:"metric"`
	Op          string  `json:"op"`
	Threshold   float64 `json:"threshold"`
	CooldownMin int     `json:"cooldownMin"`
	Enabled     bool    `json:"enabled"`
	Note        string  `json:"note"`
}

type WorkspaceNote struct {
	Target       string `json:"target"`
	PortfolioRef string `json:"portfolioRef,omitempty"`
	Title        string `json:"title"`
	Content      string `json:"content"`
	Tags         string `json:"tags"`
	CreatedAt    string `json:"createdAt,omitempty"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
}

var workspacePluginID = regexp.MustCompile(`^[a-z0-9_-]{1,40}$`)
var workspaceFilterKeys = strings.Fields(`kind q asOf roeMin divYieldMin profitYoYMin debtRatioMax vol20Max peMin peMax pbMin pbMax pePctMax pbPctMax mvMin mvMax amtMin amtMax priceMin priceMax chgMin chgMax turnoverMin turnoverMax prefix market industry board exclude industryPePctMax factorWeights aboveMa200 watched ret20Min ret20Max sort desc limit`)

func workspaceSensitiveKey(key string) bool {
	plain := strings.NewReplacer("_", "", "-", "", " ", "", ".", "").Replace(strings.ToLower(key))
	for _, word := range []string{"password", "passwd", "secret", "token", "webhook", "command", "apikey", "credential"} {
		if strings.Contains(plain, word) {
			return true
		}
	}
	return false
}

func workspaceRows[T any](ctx context.Context, tx *sql.Tx, query string, scan func(scanner) (T, error), args ...any) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		value, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

func workspacePortfolioItems(ctx context.Context, tx *sql.Tx, id int64) ([]PortfolioItem, error) {
	return workspaceRows(ctx, tx, `SELECT kind,code,weight FROM portfolio_item WHERE portfolio_id=? ORDER BY kind,code`, func(row scanner) (PortfolioItem, error) {
		var p PortfolioItem
		err := row.Scan(&p.Kind, &p.Code, &p.Weight)
		return p, err
	}, id)
}

// ExportWorkspace selects only portable research data, from one consistent SQLite snapshot.
func (s *Store) ExportWorkspace(ctx context.Context, now time.Time) (WorkspaceBackup, error) {
	out := WorkspaceBackup{SchemaVersion: WorkspaceVersion, ExportedAt: ts(now), Strategies: []WorkspaceStrategy{}, Rotations: []WorkspaceStrategy{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	strategies, err := workspaceRows(ctx, tx, `SELECT c.name,c.description,c.spec_json,c.watch_enabled,c.source,c.origin_json,c.track_only,
		COALESCE((SELECT hidden FROM strategy_pref p WHERE p.key='cs:'||c.id),0) FROM custom_strategy c ORDER BY c.id`, func(row scanner) (WorkspaceStrategy, error) {
		var v WorkspaceStrategy
		var raw, origin string
		if err := row.Scan(&v.Name, &v.Description, &raw, &v.WatchEnabled, &v.Source, &origin, &v.TrackOnly, &v.Hidden); err != nil {
			return v, err
		}
		if origin = normalizeOrigin(json.RawMessage(origin)); origin != "{}" {
			v.Origin = json.RawMessage(origin)
		}
		if err := json.Unmarshal([]byte(raw), &v.Spec); err != nil {
			return v, err
		}
		if v.Spec.Plugin != "" && !workspacePluginID.MatchString(v.Spec.Plugin) {
			v.Spec.Plugin = ""
		}
		for key := range v.Spec.PluginSettings {
			if workspaceSensitiveKey(key) || !workspacePluginID.MatchString(strings.ToLower(key)) {
				delete(v.Spec.PluginSettings, key)
			}
		}
		return v, nil
	})
	if err != nil {
		return out, err
	}
	for _, item := range strategies {
		if item.Spec.Rotation != nil {
			out.Rotations = append(out.Rotations, item)
		} else {
			out.Strategies = append(out.Strategies, item)
		}
	}
	history := map[string][]string{}
	versions, err := tx.QueryContext(ctx, `SELECT t.sid,v.spec_version FROM strategy_thermo t
 JOIN strategy_version v ON v.key='thermo:'||t.sid
 JOIN param_set p ON p.version=v.spec_version
 WHERE v.spec_version<>t.version ORDER BY v.created_at,v.rowid`)
	if err != nil {
		return out, err
	}
	defer versions.Close()
	for versions.Next() {
		var sid, version string
		if err := versions.Scan(&sid, &version); err != nil {
			return out, err
		}
		history[sid] = append(history[sid], version)
	}
	if err := versions.Err(); err != nil {
		return out, err
	}
	identities := map[string][]WorkspaceThermo{}
	rows, err := tx.QueryContext(ctx, `SELECT t.version,t.sid,t.name,COALESCE(f.hidden,0)
 FROM strategy_thermo t LEFT JOIN strategy_pref f ON f.key='thermo:'||t.sid ORDER BY t.sid`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var version string
		var v WorkspaceThermo
		if err := rows.Scan(&version, &v.SID, &v.Name, &v.Hidden); err != nil {
			return out, err
		}
		v.History = history[v.SID]
		identities[version] = append(identities[version], v)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.Params, err = workspaceRows(ctx, tx, `SELECT version,coalesce(name,''),params_json FROM param_set ORDER BY version`, func(row scanner) (WorkspaceParams, error) {
		var v WorkspaceParams
		var version, raw string
		if err := row.Scan(&version, &v.Name, &raw); err != nil {
			return v, err
		}
		v.Identities = identities[version]
		if v.Identities == nil {
			v.Identities = []WorkspaceThermo{}
		}
		v.Params = engine.DefaultParams()
		return v, json.Unmarshal([]byte(raw), &v.Params)
	})
	if err != nil {
		return out, err
	}
	out.HiddenBuiltins, err = workspaceRows(ctx, tx, `SELECT key FROM strategy_pref WHERE hidden=1 AND key LIKE 'builtin:%' ORDER BY key`, func(row scanner) (string, error) {
		var key string
		err := row.Scan(&key)
		return key, err
	})
	if err != nil {
		return out, err
	}
	out.Portfolios, err = workspaceRows(ctx, tx, `SELECT id,name,note,start_date FROM portfolio ORDER BY id`, func(row scanner) (WorkspacePortfolio, error) {
		var v WorkspacePortfolio
		var id int64
		err := row.Scan(&id, &v.Name, &v.Note, &v.Start)
		v.Ref = strconv.FormatInt(id, 10)
		return v, err
	})
	if err != nil {
		return out, err
	}
	refs := map[string]bool{}
	for i := range out.Portfolios {
		p := &out.Portfolios[i]
		refs[p.Ref] = true
		id, _ := strconv.ParseInt(p.Ref, 10, 64)
		if p.Items, err = workspacePortfolioItems(ctx, tx, id); err != nil {
			return out, err
		}
	}
	out.Watchlist, err = workspaceRows(ctx, tx, `SELECT kind,code FROM stock_watch UNION SELECT 'ofund',code FROM fund_watch ORDER BY 1,2`, func(row scanner) (WorkspaceWatch, error) {
		var v WorkspaceWatch
		err := row.Scan(&v.Kind, &v.Code)
		return v, err
	})
	if err != nil {
		return out, err
	}
	out.Presets, err = workspaceRows(ctx, tx, `SELECT name,filters_json FROM screener_preset ORDER BY id`, func(row scanner) (WorkspacePreset, error) {
		var v WorkspacePreset
		var raw string
		if err := row.Scan(&v.Name, &raw); err != nil {
			return v, err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			return v, err
		}
		v.Filters = cleanWorkspaceFilters(fields)
		v.Omitted = len(v.Filters) != len(fields)
		return v, nil
	})
	if err != nil {
		return out, err
	}
	out.Alerts, err = workspaceRows(ctx, tx, `SELECT kind,code,name,metric,op,threshold,cooldown_min,enabled,note FROM price_alert ORDER BY id`, func(row scanner) (WorkspaceAlert, error) {
		var v WorkspaceAlert
		err := row.Scan(&v.Kind, &v.Code, &v.Name, &v.Metric, &v.Op, &v.Threshold, &v.CooldownMin, &v.Enabled, &v.Note)
		return v, err
	})
	if err != nil {
		return out, err
	}
	out.SimBindings, err = workspaceRows(ctx, tx, `SELECT a.name, (SELECT COUNT(*) FROM sim_account x WHERE x.name=a.name)>1, b.strategy_key, b.alloc_pct, b.mode,
		COALESCE((SELECT c.name FROM custom_strategy c WHERE 'cs:'||c.id=b.strategy_key), (SELECT t.name FROM strategy_thermo t WHERE 'thermo:'||t.sid=b.strategy_key), ''),
		COALESCE((SELECT c.spec_json FROM custom_strategy c WHERE 'cs:'||c.id=b.strategy_key), '')
		FROM sim_binding b JOIN sim_account a ON a.id=b.account_id ORDER BY b.account_id, b.id`, func(row scanner) (WorkspaceBinding, error) {
		var v WorkspaceBinding
		var spec string
		if err := row.Scan(&v.AccountName, &v.Ambiguous, &v.StrategyKey, &v.AllocPct, &v.Mode, &v.StrategyName, &spec); err != nil {
			return v, err
		}
		if spec != "" {
			v.Spec = &backtest.CustomSpec{}
			if err := json.Unmarshal([]byte(spec), v.Spec); err != nil {
				return v, err
			}
		}
		return v, nil
	})
	if err != nil {
		return out, err
	}
	if len(out.SimBindings) == 0 {
		out.SimBindings = nil
	}
	out.Notes, err = workspaceRows(ctx, tx, `SELECT target,title,content,tags,created_at,updated_at FROM research_note ORDER BY id`, func(row scanner) (WorkspaceNote, error) {
		var v WorkspaceNote
		if err := row.Scan(&v.Target, &v.Title, &v.Content, &v.Tags, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return v, err
		}
		if id, ok := strings.CutPrefix(v.Target, "portfolio:"); ok {
			v.Target = "general"
			if refs[id] {
				v.PortfolioRef = id
			}
		}
		return v, nil
	})
	if err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func cleanWorkspaceFilters(fields map[string]json.RawMessage) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for _, key := range workspaceFilterKeys {
		raw, exists := fields[key]
		if !exists {
			continue
		}
		if key == "factorWeights" {
			var weights map[string]*float64
			if json.Unmarshal(raw, &weights) != nil || len(weights) != 6 {
				continue
			}
			valid := true
			for _, name := range []string{"value", "quality", "dividend", "growth", "momentum", "lowVol"} {
				if w := weights[name]; w == nil || *w < 0 || *w > 100 {
					valid = false
					break
				}
			}
			if valid {
				out[key] = raw
			}
		} else if key == "watched" {
			var value *bool
			if json.Unmarshal(raw, &value) == nil && value != nil {
				out[key] = raw
			}
		} else if key == "limit" {
			var value *int
			if json.Unmarshal(raw, &value) == nil && value != nil {
				out[key] = raw
			}
		} else {
			var value *string
			if json.Unmarshal(raw, &value) == nil && value != nil {
				out[key] = raw
			}
		}
	}
	return out
}
