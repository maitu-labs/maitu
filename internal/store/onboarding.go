package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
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

// StockWatchCount 返回 A 股自选（股票、场内基金、场外基金）数量；美股自选（kind=us）不算，上手引导只看 A 股自选。
func (s *Store) StockWatchCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM stock_watch WHERE kind<>'us'`).Scan(&n)
	return n, err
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
