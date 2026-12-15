package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"market-thermometer/internal/indicator/readbar"
)

// RiskMapSettings 读取风险地图参数（账户规模、每笔风险、止损与目标倍数）；没保存过时返回默认值。
func (s *Store) RiskMapSettings(ctx context.Context) (readbar.RiskSettings, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM app_config WHERE key='risk_map'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return readbar.DefaultRiskSettings(), nil
	}
	if err != nil {
		return readbar.DefaultRiskSettings(), err
	}
	var v readbar.RiskSettings
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return readbar.DefaultRiskSettings(), nil
	}
	return v.Normalize(), nil
}

// SetRiskMapSettings 保存风险地图参数（先夹到合理范围），返回实际保存的值。
func (s *Store) SetRiskMapSettings(ctx context.Context, v readbar.RiskSettings, now time.Time) (readbar.RiskSettings, error) {
	v = v.Normalize()
	b, err := json.Marshal(v)
	if err != nil {
		return v, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO app_config(key, value_json, source, updated_at) VALUES('risk_map', ?, 'db', ?)
		ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, source=excluded.source, updated_at=excluded.updated_at`, string(b), ts(now))
	return v, err
}
