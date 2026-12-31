package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// v4 P14：上手清单与“新功能”已读版本（方案第 9 节①④）。
// 进度存 app_config 的独立一行（key='onboarding'），不进主配置 JSON：配置保存、重置不会把它冲掉，跨浏览器生效。

// Onboarding 是上手清单的服务端进度。
type Onboarding struct {
	// FirstSeenAt 第一次读取清单的时间（部署 v4 后的第一次打开也算，已有数据的实例同样出现一次清单）。
	FirstSeenAt string `json:"firstSeenAt,omitempty"`
	// Done 已完成的项 → 完成时间。只增不减：自选从 3 只删到 2 只，已打的勾不会消失。
	Done map[string]string `json:"done"`
	// Collapsed 首页的上手条收起（只在顶栏留“上手 n/m”）。
	Collapsed bool `json:"collapsed,omitempty"`
	// Dismissed 整个清单不再显示（顶栏也隐藏，仍可从 ? 帮助或 ⌘K 重新打开）。
	Dismissed bool `json:"dismissed,omitempty"`
	// WhatsNewSeen 用户最后看过的“新功能”版本号（web/src/help/whatsNew.ts 的 id）。
	WhatsNewSeen string `json:"whatsNewSeen,omitempty"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
}

const onboardingKey = "onboarding"

// LoadOnboarding 读取上手进度；没有记录时 ok=false（调用方据此判断“第一次打开”）。
func (s *Store) LoadOnboarding(ctx context.Context) (Onboarding, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM app_config WHERE key=?`, onboardingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Onboarding{}, false, nil
	}
	if err != nil {
		return Onboarding{}, false, err
	}
	var out Onboarding
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		// 记录损坏时按“没有记录”重建，不让首页因此报错。
		return Onboarding{}, false, nil
	}
	return out, true, nil
}

// SaveOnboarding 写入上手进度。
func (s *Store) SaveOnboarding(ctx context.Context, v Onboarding, now time.Time) error {
	v.UpdatedAt = ts(now)
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO app_config(key, value_json, source, updated_at) VALUES(?, ?, 'db', ?)
		ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`, onboardingKey, string(b), ts(now))
	return err
}

// WatchSearchReady 与搜索使用同一份名单。仅有零星补录的名称、还没有股票清单时不能引导用户搜索。
func (s *Store) WatchSearchReady(ctx context.Context) (bool, error) {
	var ready bool
	err := s.readDB.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM stock_list l JOIN security_name n ON l.code=n.code
		WHERE l.kind='stock' AND l.delisted=0 AND n.name<>'')`).Scan(&ready)
	return ready, err
}

// StockWatchCount 返回 A 股自选（股票、场内基金、场外基金）数量；美股自选（kind=us）不算，上手引导只看 A 股自选。
func (s *Store) StockWatchCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM stock_watch WHERE kind<>'us'`).Scan(&n)
	return n, err
}

// ListedByName 按名称（完全一致，忽略空格与英文大小写）查在市的股票与场内基金；重名时返回多只，查不到的名称不返回。
// 键是 NormalizeSecurityName 之后的名称。
func (s *Store) ListedByName(ctx context.Context, names []string) (map[string][]Security, error) {
	want := make(map[string]bool, len(names))
	for _, n := range names {
		if key := NormalizeSecurityName(n); key != "" {
			want[key] = true
		}
	}
	out := map[string][]Security{}
	if len(want) == 0 {
		return out, nil
	}
	// 名称里夹着全角、半角空格（“万 科Ａ”），没法直接用等号查；清单约 8,000 行，取出来比对即可。
	rows, err := s.db.QueryContext(ctx, `SELECT l.code, l.kind, n.name FROM stock_list l JOIN security_name n ON n.code=l.code
		WHERE l.delisted=0 AND l.kind IN ('stock','fund') ORDER BY l.code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x Security
		if err := rows.Scan(&x.Code, &x.Kind, &x.Name); err != nil {
			return nil, err
		}
		if key := NormalizeSecurityName(x.Name); want[key] {
			out[key] = append(out[key], x)
		}
	}
	return out, rows.Err()
}

// NormalizeSecurityName 去掉全部空格、全角字母数字转半角、英文转大写，用于按名称比对。
func NormalizeSecurityName(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= '！' && r <= '～' {
			r -= '！' - '!'
		}
		if unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToUpper(r)
	}, name)
}

// ListedSecurities 按代码查证券清单（stock_list）里的股票与场内基金，带名称；查不到的代码不返回。
// 用于“粘贴代码批量加自选”的预览：只认本地清单里有的代码，避免把日期、编号之类的 6 位数字加进自选。
func (s *Store) ListedSecurities(ctx context.Context, codes []string) (map[string]Security, error) {
	out := make(map[string]Security, len(codes))
	if len(codes) == 0 {
		return out, nil
	}
	args := make([]any, len(codes))
	for i, c := range codes {
		args[i] = c
	}
	q := fmt.Sprintf(`SELECT l.code, l.kind, COALESCE(n.name,''), l.delisted FROM stock_list l
		LEFT JOIN security_name n ON n.code=l.code WHERE l.code IN (%s)`, strings.TrimSuffix(strings.Repeat("?,", len(codes)), ","))
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x Security
		var delisted int
		if err := rows.Scan(&x.Code, &x.Kind, &x.Name, &delisted); err != nil {
			return nil, err
		}
		x.Delisted = delisted != 0
		out[x.Code] = x
	}
	return out, rows.Err()
}
