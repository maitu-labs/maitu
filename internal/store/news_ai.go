package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// v4 P10：资讯 AI 摘要与影响判断（方案 7.4，决策 D4）。
//
// 摘要整体以一段 JSON 存在 news_item.llm_digest（只加列，旧库兼容，幂等）：
// 一句话摘要（≤40 字）、影响对象（证券或行业）、方向（利好 / 利空 / 中性 / 不确定）、依据句（原文子串）。
// 同一事件的多个来源只摘要一次：读的时候按资讯簇取任意一条已有摘要（簇头往往是后到的来源）。
// 采集重写同一 id 时 SaveNewsChanges 不触碰这一列，摘要不会被冲掉。

// SignalNewsAI 是资讯 AI 方向判断的信号类别（signal_log.kind）。按 1/5/20 日相对行业超额评估。
const SignalNewsAI = "news_ai"

// 资讯 AI 方向。
const (
	NewsDirUp      = "利好"
	NewsDirDown    = "利空"
	NewsDirNeutral = "中性"
	NewsDirUnsure  = "不确定"
)

// 影响对象类型。
const (
	NewsTargetStock    = "stock"
	NewsTargetIndustry = "industry"
)

// NewsAITarget 是一条摘要的影响对象：个股给六位代码；行业给通达信行业板块代码（已按库里的板块核实）。
type NewsAITarget struct {
	Type string `json:"type"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// NewsAIDigest 是模型给出、已通过校验的资讯摘要。
type NewsAIDigest struct {
	Summary   string         `json:"summary"`
	Targets   []NewsAITarget `json:"targets"`
	Direction string         `json:"direction"`
	Evidence  string         `json:"evidence"`
	NewsID    string         `json:"newsId"` // 摘要依据的那条原文（同簇其他来源共用这份摘要）
	At        int64          `json:"at"`     // 生成时刻（Unix 毫秒）
}

// Directional 报告摘要是否给出了利好 / 利空方向（只有这两种进信号战绩）。
func (d NewsAIDigest) Directional() bool {
	return d.Direction == NewsDirUp || d.Direction == NewsDirDown
}

// ValidNewsDirection 校验方向取值。
func ValidNewsDirection(dir string) bool {
	switch dir {
	case NewsDirUp, NewsDirDown, NewsDirNeutral, NewsDirUnsure:
		return true
	}
	return false
}

func (s *Store) migrateNewsAIColumns() error {
	has, err := s.tableColumns("news_item")
	if err != nil {
		return err
	}
	if !has["llm_digest"] {
		if _, err := s.db.Exec(`ALTER TABLE news_item ADD COLUMN llm_digest TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) tableColumns(table string) (map[string]bool, error) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	has := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var def any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
			return nil, err
		}
		has[name] = true
	}
	return has, rows.Err()
}

// newsDigestSQL 取这条资讯所在簇里任意一条已有的摘要（本条优先，其次同簇最新的一条）。
const newsDigestSQL = `CASE WHEN n.llm_digest<>'' OR n.cluster_id='' THEN n.llm_digest
 ELSE COALESCE((SELECT d.llm_digest FROM news_item d WHERE d.cluster_id=n.cluster_id AND d.llm_digest<>'' ORDER BY d.ts DESC, d.id DESC LIMIT 1),'') END`

func parseNewsDigest(raw string) *NewsAIDigest {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var d NewsAIDigest
	if json.Unmarshal([]byte(raw), &d) != nil || d.Summary == "" || !ValidNewsDirection(d.Direction) {
		return nil
	}
	if d.Targets == nil {
		d.Targets = []NewsAITarget{}
	}
	return &d
}

// NewsDigested 报告这条资讯（或同簇任意来源）是否已有摘要，供跳过重复的模型调用。
func (s *Store) NewsDigested(ctx context.Context, id string) (bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT `+newsDigestSQL+` FROM news_item n WHERE n.id=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return raw != "", err
}

// NewsIsMine 报告资讯是否关联自选或持仓。
func (s *Store) NewsIsMine(ctx context.Context, id string) (bool, error) {
	var mine bool
	err := s.db.QueryRowContext(ctx, `SELECT `+newsMineSQL+` FROM news_item n WHERE n.id=?`, id).Scan(&mine)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return mine, err
}

// SaveNewsAIDigest 写入摘要，并同步旧的情感与板块标签列（列表小标签、调仓排雷沿用它们）：
// 方向“不确定”记为“中性”；行业对象的名称记为板块标签。只更新标签列，不触碰正文与重要度。
func (s *Store) SaveNewsAIDigest(ctx context.Context, id string, d NewsAIDigest, confidence float64) error {
	if !ValidNewsDirection(d.Direction) || strings.TrimSpace(d.Summary) == "" {
		return errors.New("news digest: 摘要或方向无效")
	}
	if d.Targets == nil {
		d.Targets = []NewsAITarget{}
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	sentiment := d.Direction
	if sentiment == NewsDirUnsure {
		sentiment = NewsDirNeutral
	}
	sectors := []string{}
	for _, t := range d.Targets {
		if t.Type == NewsTargetIndustry {
			sectors = append(sectors, t.Name)
		}
	}
	if err := s.SaveNewsLLMTag(ctx, id, sentiment, sectors, confidence); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE news_item SET llm_digest=? WHERE id=?`, string(raw), id)
	return err
}

// NewsMineUniverse 返回“与我相关”的证券数（自选股、各组合持仓与模拟盘持仓去重；v7 N2b 起含模拟盘），用于空状态给下一步。
func (s *Store) NewsMineUniverse(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT code FROM stock_watch WHERE kind<>'us' UNION SELECT code FROM portfolio_item UNION SELECT code FROM sim_order WHERE status IN ('filled','pending') GROUP BY account_id, code, kind HAVING SUM(CASE WHEN side='buy' THEN qty WHEN status='filled' THEN -qty ELSE 0 END) > 0)`).Scan(&n)
	return n, err
}
