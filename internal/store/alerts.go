package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/numfmt"
)

const alertSchema = `
CREATE TABLE IF NOT EXISTS price_alert (
  id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, code TEXT NOT NULL, name TEXT NOT NULL,
  metric TEXT NOT NULL, op TEXT NOT NULL, threshold REAL NOT NULL,
  cooldown_min INTEGER NOT NULL DEFAULT 60, enabled INTEGER NOT NULL DEFAULT 1,
  last_triggered_at INTEGER NOT NULL DEFAULT 0, last_value REAL,
  last_observed_at INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS price_alert_log (
  id INTEGER PRIMARY KEY, alert_id INTEGER NOT NULL, kind TEXT NOT NULL, code TEXT NOT NULL,
  name TEXT NOT NULL, metric TEXT NOT NULL, value REAL NOT NULL, message TEXT NOT NULL,
  triggered_at INTEGER NOT NULL
);`

type PriceAlert struct {
	ID              int64   `json:"id"`
	Kind            string  `json:"kind"`
	Code            string  `json:"code"`
	Name            string  `json:"name"`
	Metric          string  `json:"metric"`
	Op              string  `json:"op"`
	Threshold       float64 `json:"threshold"`
	CooldownMin     int     `json:"cooldownMin"`
	Enabled         bool    `json:"enabled"`
	LastTriggeredAt int64   `json:"lastTriggeredAt"`
	Note            string  `json:"note"`
	CreatedAt       int64   `json:"createdAt"`
}

type PriceAlertLog struct {
	ID          int64   `json:"id"`
	AlertID     int64   `json:"alertId"`
	Kind        string  `json:"kind"`
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Metric      string  `json:"metric"`
	Value       float64 `json:"value"`
	Message     string  `json:"message"`
	TriggeredAt int64   `json:"triggeredAt"`
	// Push 是外发消息用的正文：不带报价时间，只有刚触发的那条有（不入库）；为空时用 Message。
	Push string `json:"-"`
}

var alertCode = regexp.MustCompile(`^[A-Z0-9]{4,24}$`)
var alertCNCode = regexp.MustCompile(`^[0-9]{6}$`)

func (a *PriceAlert) Validate() error {
	a.Code = strings.ToUpper(strings.TrimSpace(a.Code))
	a.Name, a.Note = strings.TrimSpace(a.Name), strings.TrimSpace(a.Note)
	switch a.Kind {
	case "stock", "fund":
		if !alertCNCode.MatchString(a.Code) || ds.KindOf(a.Code) != a.Kind {
			return fmt.Errorf("证券代码与类别不匹配")
		}
	case "crypto":
		if !alertCode.MatchString(a.Code) {
			return fmt.Errorf("无效的加密交易对")
		}
	case "us": // v8-G4：美股代码沿用美股页的写法（大写字母打头，可带点号类股后缀；BRK-B、BRK/B 统一成 BRK.B）
		a.Code = strings.NewReplacer("-", ".", "/", ".").Replace(a.Code)
		if !IsIntlSymbol(a.Code) {
			return fmt.Errorf("无效的美股代码")
		}
		if a.Metric != "price" && a.Metric != "change_pct" {
			return fmt.Errorf("美股告警只支持价格和当日涨跌幅")
		}
	default:
		return fmt.Errorf("无效的标的类别")
	}
	if a.Op != "gte" && a.Op != "lte" {
		return fmt.Errorf("比较条件须为大于等于或小于等于")
	}
	if math.IsNaN(a.Threshold) || math.IsInf(a.Threshold, 0) {
		return fmt.Errorf("阈值须为有限数字")
	}
	switch a.Metric {
	case "price":
		if a.Threshold <= 0 {
			return fmt.Errorf("价格阈值须大于零")
		}
	case "change_pct":
		if a.Threshold < -100 {
			return fmt.Errorf("涨跌幅阈值不能小于 -100%%")
		}
	case "pe_pct", "rsi14":
		if a.Threshold < 0 || a.Threshold > 100 || (a.Metric == "pe_pct" && a.Kind != "stock") {
			return fmt.Errorf("指标须适用于所选标的且阈值介于 0 和 100 之间")
		}
	default:
		return fmt.Errorf("无效的告警指标")
	}
	if a.CooldownMin == 0 {
		a.CooldownMin = 60
	}
	if a.CooldownMin < 1 || a.CooldownMin > 10080 {
		return fmt.Errorf("冷却时间须为 1–10080 分钟")
	}
	if len([]rune(a.Name)) > 80 || len([]rune(a.Note)) > 300 {
		return fmt.Errorf("标的名称最多 80 字，备注最多 300 字")
	}
	return nil
}

func (s *Store) migrateAlerts() error {
	_, err := s.db.Exec(alertSchema)
	return err
}

const alertColumns = `id, kind, code, name, metric, op, threshold, cooldown_min, enabled, last_triggered_at, note, created_at`

func scanPriceAlert(row interface{ Scan(...any) error }) (PriceAlert, error) {
	var a PriceAlert
	err := row.Scan(&a.ID, &a.Kind, &a.Code, &a.Name, &a.Metric, &a.Op, &a.Threshold, &a.CooldownMin, &a.Enabled, &a.LastTriggeredAt, &a.Note, &a.CreatedAt)
	return a, err
}

func (s *Store) PriceAlerts(ctx context.Context, enabledOnly bool) ([]PriceAlert, error) {
	q := `SELECT ` + alertColumns + ` FROM price_alert`
	if enabledOnly {
		q += ` WHERE enabled=1`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PriceAlert{}
	for rows.Next() {
		a, err := scanPriceAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) SavePriceAlert(ctx context.Context, a PriceAlert, now time.Time) (PriceAlert, error) {
	args := []any{a.Kind, a.Code, a.Name, a.Metric, a.Op, a.Threshold, a.CooldownMin, a.Enabled, a.Note}
	if a.ID == 0 {
		return scanPriceAlert(s.db.QueryRowContext(ctx, `INSERT INTO price_alert(kind,code,name,metric,op,threshold,cooldown_min,enabled,note,created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?) RETURNING `+alertColumns, append(args, now.UnixMilli())...))
	}
	return scanPriceAlert(s.db.QueryRowContext(ctx, `UPDATE price_alert SET kind=?1, code=?2,name=?3, metric=?4, op=?5, threshold=?6, cooldown_min=?7, enabled=?8, note=?9,
		last_value=CASE WHEN kind=?1 AND code=?2 AND metric=?4 AND op=?5 AND threshold=?6 AND enabled=?8 THEN last_value END,
		last_observed_at=CASE WHEN kind=?1 AND code=?2 AND metric=?4 AND op=?5 AND threshold=?6 AND enabled=?8 THEN last_observed_at ELSE 0 END,
		last_triggered_at=CASE WHEN kind=?1 AND code=?2 AND metric=?4 AND op=?5 AND threshold=?6 THEN last_triggered_at ELSE 0 END
		WHERE id=?10 RETURNING `+alertColumns, append(args, a.ID)...))
}

func (s *Store) DeletePriceAlert(ctx context.Context, id int64) error {
	return s.db.QueryRowContext(ctx, `DELETE FROM price_alert WHERE id=? RETURNING id`, id).Scan(&id)
}

func (s *Store) ObservePriceAlert(ctx context.Context, a PriceAlert, value float64, observed, now time.Time) (*PriceAlertLog, error) {
	return s.ObservePriceAlertWith(ctx, a, value, observed, now, AlertObserveExtra{})
}

// AlertObserveExtra 是一次取值的补充（v8-G4 美股加入；v7 H5 起 A 股也传 DayStart）。加密不传，判断与文案都和原来逐字相同。
//   - PricePrefix 写在价格前（美股个股、ETF 为 $，指数是点数不写）；QuoteTime（“报价 美东 10:31 · 北京 23:31”）与 Note（延迟说明）
//     依次接在站内文案末尾，外发消息另写触发时间，不带 QuoteTime（见 PriceAlertLog.Push）。只有美股传。
//   - DayStart 是当天评估时段的起点（美股为常规时段开盘时刻；A 股为交易日北京时间 09:00，早于集合竞价，非交易日不传）：“当日涨跌幅”每天从 0 重新算，上一次取值早于它时把上一次按 0 处理——
//     否则第一天收在 −6%、第二天开盘直接 −7% 时，“上一次”已经满足条件，不算穿越，整天都不会再推送。
//     从没取过值的规则仍是“首次取值只建基线”；冷却时间照常生效；价格类规则不受影响。
//   - RolloverGuardUntil 是“数据源还没换日”防护的截止时刻（v7 H5，只有 A 股传，为当天 09:30）：上一次取值早于 DayStart、
//     这一帧取值时刻早于它、且涨跌幅与上一次完全相等时，这一帧跳过（不重置、不比较、不更新 last_observed_at）。
//     过了截止时刻照常重置并比较——连续两天一字跌停时次日每一帧都与前一天收盘相等，防护不能挡一整天。
//     美股不传：美股只评估常规时段内、不早于当天开盘的报价，不存在开盘前回前一天行情的帧。
type AlertObserveExtra struct {
	PricePrefix        string
	QuoteTime          string
	Note               string
	DayStart           time.Time
	RolloverGuardUntil time.Time
}

// ObservePriceAlertWith 同 ObservePriceAlert，按 extra 补充文案、重置当日涨跌幅的基线。
func (s *Store) ObservePriceAlertWith(ctx context.Context, a PriceAlert, value float64, observed, now time.Time, extra AlertObserveExtra) (*PriceAlertLog, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var last sql.NullFloat64
	var cooldown int
	var triggered, lastObserved int64
	err = tx.QueryRowContext(ctx, `SELECT last_value, last_observed_at, last_triggered_at, cooldown_min, name, note FROM price_alert
		WHERE id=? AND kind=? AND code=? AND metric=? AND op=? AND threshold=? AND enabled=1 AND last_observed_at<?`,
		a.ID, a.Kind, a.Code, a.Metric, a.Op, a.Threshold, observed.UnixMilli()).Scan(&last, &lastObserved, &triggered, &cooldown, &a.Name, &a.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	compare := func(v float64) bool {
		if a.Op == "gte" {
			return v >= a.Threshold
		}
		return v <= a.Threshold
	}
	if a.Metric == "change_pct" && last.Valid && !extra.DayStart.IsZero() && lastObserved < extra.DayStart.UnixMilli() {
		if value == last.Float64 && observed.Before(extra.RolloverGuardUntil) {
			// v7 H5：开盘前新一天的帧和上一次取值一模一样，多半是数据源还没换日（例如通达信报价时间取服务器时钟，
			// 集合竞价时仍回前一天的涨跌幅）。这一帧不重置、不比较，也不更新 last_observed_at，等下一帧再按新的一天算。
			// 截止时刻（RolloverGuardUntil）之后照常重置：连续一字跌停时次日的值本来就与前一天相等。
			return nil, nil
		}
		last.Float64 = 0 // v8-G4：新的一个常规时段，当日涨跌幅从 0 起算
	}
	var entry *PriceAlertLog
	if last.Valid && !compare(last.Float64) && compare(value) && now.UnixMilli()-triggered >= int64(cooldown)*time.Minute.Milliseconds() {
		triggered = now.UnixMilli()
		message := priceAlertMessage(a, value, extra)
		entry = &PriceAlertLog{AlertID: a.ID, Kind: a.Kind, Code: a.Code, Name: a.Name, Metric: a.Metric,
			Value: value, Message: message, TriggeredAt: triggered}
		extra.QuoteTime = ""
		entry.Push = priceAlertMessage(a, value, extra)
		if err := tx.QueryRowContext(ctx, `INSERT INTO price_alert_log(alert_id,kind,code,name,metric,value,message,triggered_at)
			VALUES(?,?,?,?,?,?,?,?) RETURNING id`, a.ID, a.Kind, a.Code, a.Name, a.Metric, value, message, triggered).Scan(&entry.ID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE price_alert SET last_value=?, last_observed_at=?, last_triggered_at=? WHERE id=?`, value, observed.UnixMilli(), triggered, a.ID); err != nil {
		return nil, err
	}
	return entry, tx.Commit()
}

// secLabel 是后端拼句子时的证券写法：名称在前、代码在后（“贵州茅台 600519”）；没有名称（或名称就是代码）时只写代码。
func secLabel(name, code string) string {
	if name = CleanSecurityName(name); name == "" || name == code {
		return code
	}
	return name + " " + code
}

// AlertMessageBody 去掉触发说明开头的证券名称与代码，只留“价格 …（阈值 …）”。旧记录是代码在前，两种写法都认。
func AlertMessageBody(message, code, name string) string {
	for _, head := range []string{secLabel(name, code), code + " " + name, code} {
		if body, ok := strings.CutPrefix(message, head+"，"); ok {
			return body
		}
	}
	return message
}

func priceAlertMessage(a PriceAlert, value float64, extra AlertObserveExtra) string {
	if a.Kind != "us" {
		return fmt.Sprintf("%s，%s %s（阈值 %s）", secLabel(a.Name, a.Code), alertMetricLabel(a.Metric), numfmt.Thousands(value, -1), numfmt.Thousands(a.Threshold, -1))
	}
	// v8-G4：美股价格写到美分（不足 1 美元写到 0.0001），当日涨跌幅带百分号；时间与延迟说明接在后面。
	var body string
	if a.Metric == "change_pct" {
		body = fmt.Sprintf("当日涨跌幅 %s%%（阈值 %g%%）", strconv.FormatFloat(value, 'f', 2, 64), a.Threshold)
	} else {
		digits := 2
		if math.Abs(value) < 1 {
			digits = 4
		}
		body = fmt.Sprintf("价格 %s%s（阈值 %s%s）", extra.PricePrefix, numfmt.Thousands(value, digits), extra.PricePrefix, numfmt.Thousands(a.Threshold, -1))
	}
	message := secLabel(a.Name, a.Code) + "，" + body
	for _, part := range []string{extra.QuoteTime, extra.Note} {
		if part != "" {
			message += " · " + part
		}
	}
	return message
}

func alertMetricLabel(metric string) string {
	switch metric {
	case "price":
		return "价格"
	case "change_pct":
		return "涨跌幅 (%)"
	case "pe_pct":
		return "近 5 年 PE 分位 (%)"
	default:
		return "RSI(14)"
	}
}

func (s *Store) PriceAlertLogs(ctx context.Context, limit int) ([]PriceAlertLog, error) {
	return s.PriceAlertLogsFor(ctx, "", "", 0, limit)
}

// PriceAlertLogsFor 在限量前筛选证券。深链里的 id 是触发记录号，不能串到同一规则的另一次触发。
func (s *Store) PriceAlertLogsFor(ctx context.Context, kind, code string, id int64, limit int) ([]PriceAlertLog, error) {
	query := `SELECT id,alert_id,kind,code,name,metric,value,message,triggered_at FROM price_alert_log WHERE 1=1`
	var args []any
	if kind != "" || code != "" {
		query += " AND kind=? AND code=?"
		args = append(args, kind, code)
	}
	if id > 0 {
		query += " AND id=?"
		args = append(args, id)
	}
	rows, err := s.readDB.QueryContext(ctx, query+" ORDER BY id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PriceAlertLog{}
	for rows.Next() {
		var l PriceAlertLog
		if err := rows.Scan(&l.ID, &l.AlertID, &l.Kind, &l.Code, &l.Name, &l.Metric, &l.Value, &l.Message, &l.TriggeredAt); err != nil {
			return nil, err
		}
		// 改文案之前的记录是代码在前，读出来统一成“名称 代码，…”（不改库）。
		if body := AlertMessageBody(l.Message, l.Code, l.Name); body != l.Message {
			l.Message = secLabel(l.Name, l.Code) + "，" + body
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) StockPEPercentile(ctx context.Context, code string, date time.Time) (*float64, error) {
	var rank sql.NullFloat64
	err := s.duckRead.QueryRowContext(ctx, `WITH current_pe AS (
		SELECT pe_ttm FROM stock_daily_ext WHERE code=? AND d=? AND pe_ttm>0
	) SELECT CASE WHEN count(*)>=60 THEN round(100.0 * count(*) FILTER (WHERE e.pe_ttm<=c.pe_ttm) / count(*), 1) END
	FROM stock_daily_ext e CROSS JOIN current_pe c WHERE e.code=? AND e.d BETWEEN ? AND ? AND e.pe_ttm>0`,
		code, dateInt(date.Format(time.DateOnly)), code, dateInt(date.AddDate(-5, 0, 0).Format(time.DateOnly)), dateInt(date.Format(time.DateOnly))).Scan(&rank)
	if err != nil || !rank.Valid {
		return nil, err
	}
	return &rank.Float64, nil
}
