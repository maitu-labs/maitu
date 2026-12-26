package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/screen"
)

// 内置选股方案的回测每个调仓日都要重建一次全市场选股截面，慢机器上一次跑不完。逐期的筛选结果存在 mt.db：
// 超时或重启后只算还没算的日子；同一天的截面一次把几个方案都筛好，后面的方案不用再建。

func (s *Store) migratePresetScreenSteps() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS preset_screen_step (
		d TEXT NOT NULL, filter TEXT NOT NULL, version TEXT NOT NULL, codes TEXT NOT NULL, PRIMARY KEY (d, filter))`)
	return err
}

// SaveScreens 让 ScreenCodes 对 filters 里的条件存下并复用逐期结果。只收只看当时数据的条件：
// 依赖当前行业 / 板块成分或自选的条件，名单一变结果就变，不存。
func (m *MultiFactorSource) SaveScreens(filters []screen.Filter) {
	for _, f := range filters {
		if f.UsesCurrentState() {
			continue
		}
		f.Kind = "stock"
		m.saved = append(m.saved, f)
	}
}

func screenStepKey(f screen.Filter) (string, error) {
	// 旧缓存只有无序集合。把排序列与方向也放入键，不能把旧代码顺序当作名次。
	if p, ok := screen.StockPresetFor(f); ok {
		return p.Query.Encode(), nil
	}
	raw, err := json.Marshal(f)
	return string(raw), err
}

// savedScreen 返回 date 当天条件 f 的筛选结果：库里有就用，没有就建截面，把 saved 里全部条件（连同计划里后面的决策日）的结果一起存下。
// 不在 saved 里的条件、以及最近 30 天内的日子（当天的数据还可能补齐）返回 ok=false，由调用方照常计算。m 须已 init。
func (m *MultiFactorSource) savedScreen(ctx context.Context, date string, f screen.Filter) ([]string, bool, error) {
	key, err := screenStepKey(f)
	if err != nil || len(m.saved) == 0 || dateInt(date) >= screenerHistoryBefore(time.Now()) {
		return nil, false, err
	}
	if now, err := m.s.screenerHistoryVersion(ctx); err != nil || now == "" || now != m.version {
		return nil, false, err
	}
	keys, known := make([]string, len(m.saved)), false
	for i, other := range m.saved {
		if keys[i], err = screenStepKey(other); err != nil {
			return nil, false, err
		}
		known = known || keys[i] == key
	}
	if !known {
		return nil, false, nil
	}
	var codes string
	err = m.s.db.QueryRowContext(ctx, `SELECT codes FROM preset_screen_step WHERE d=? AND filter=? AND version=?`, date, key, m.version).Scan(&codes)
	if err == nil {
		if codes == "" {
			return nil, true, nil
		}
		return strings.Split(codes, ","), true, nil
	}
	if err != sql.ErrNoRows {
		return nil, false, err
	}
	out, err := m.screenPlanned(ctx, date, m.saved, keys)
	if err != nil {
		return nil, false, err
	}
	// 读数据之后历史又变了：这份是按旧数据算的，只交出去、不存，也不去清别的计算按新版本存好的行。
	if now, err := m.s.screenerHistoryVersion(ctx); err != nil || now != m.version {
		return out[screenStep{date, key}], true, err
	}
	var values [][]any
	for step, list := range out {
		if dateInt(step.date) < screenerHistoryBefore(time.Now()) {
			values = append(values, []any{step.date, step.filter, m.version, strings.Join(list, ",")})
		}
	}
	tx, err := m.s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM preset_screen_step WHERE version<>?`, m.version); err != nil {
		return nil, false, err
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO preset_screen_step(d,filter,version,codes) VALUES `,
		` ON CONFLICT(d,filter) DO UPDATE SET version=excluded.version, codes=excluded.codes`, 4, values, sqliteBulkChunk); err != nil {
		return nil, false, err
	}
	return out[screenStep{date, key}], true, tx.Commit()
}

func orderedCodes(matched []ScreenerRow, f screen.Filter) []string {
	if p, ok := screen.StockPresetFor(f); ok {
		key, desc := p.Sort()
		SortScreenerRows(matched, key, desc)
	}
	codes := make([]string, len(matched))
	for i, row := range matched {
		codes[i] = row.Code
	}
	return codes
}

// PresetStocks 直接保留页面的完整候选顺序，名称只供撮合判断涨跌停。
func (m *MultiFactorSource) PresetStocks(ctx context.Context, date string, f screen.Filter) ([]backtest.MFStock, error) {
	codes, err := m.screenCodes(ctx, date, f)
	if err != nil {
		return nil, err
	}
	out := make([]backtest.MFStock, len(codes))
	for i, code := range codes {
		meta := m.meta[code]
		out[i] = backtest.MFStock{Code: code, Name: meta.name, Industry: meta.industry}
	}
	return out, nil
}
