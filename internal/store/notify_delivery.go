package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"market-thermometer/internal/notify"
)

// 外发消息的发送队列，也是设置页“最近发送记录”的数据：每条消息在每个渠道上一行，先落库再发，等待重试期间重启不丢。
// 只存渠道 ID 与名称，不存 Webhook、密钥等配置；正文发完（成功或放弃）就清空。

// 发送状态。
const (
	DeliveryPending = "pending" // 等待发送或等待重试（NextAt 到点再发）
	DeliverySending = "sending" // 正在发送；NextAt 是认领到期时间，过期说明进程在发送途中没了
	DeliverySent    = "sent"
	DeliveryFailed  = "failed" // 不能重试的错误，或重试到时限仍没发出去
)

// NotifyDelivery 是一条消息在一个渠道上的发送情况；时间都是毫秒。
type NotifyDelivery struct {
	ID          int64  `json:"id"`
	Key         string `json:"-"`
	Category    string `json:"category"`
	ChannelID   int64  `json:"channelId"`
	ChannelName string `json:"channel"`
	Title       string `json:"title"`
	Message     string `json:"-"` // 待发正文（JSON）
	Status      string `json:"status"`
	Attempts    int    `json:"attempts"`
	Error       string `json:"error,omitempty"`  // 给人看的原因
	Detail      string `json:"detail,omitempty"` // 对方返回的原文（已擦掉渠道地址与密钥），页面放悬停
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
	NextAt      int64  `json:"nextAt"`
	ExpiresAt   int64  `json:"expiresAt"`
}

const deliveryColumns = `id, key, category, channel_id, channel_name, title, message, status, attempts, error, COALESCE(detail,''), created_at, updated_at, next_at, expires_at`

func scanDelivery(row interface{ Scan(...any) error }) (NotifyDelivery, error) {
	var d NotifyDelivery
	err := row.Scan(&d.ID, &d.Key, &d.Category, &d.ChannelID, &d.ChannelName, &d.Title, &d.Message, &d.Status, &d.Attempts, &d.Error, &d.Detail, &d.CreatedAt, &d.UpdatedAt, &d.NextAt, &d.ExpiresAt)
	d.Error = notify.MaskURLs(d.Error) // 早先的失败记录把对方原文直接写在这里，可能留着渠道的域名和路径
	return d, err
}

// AddDelivery 登记一条待发消息。同一 Key 在同一渠道只有一行：已存在时返回原来那行且 added=false，不会重复发；
// again 为 true 时，之前已经放弃的那行重新开始（同步任务重试时补发用）。
func (s *Store) AddDelivery(ctx context.Context, d NotifyDelivery, again bool) (row NotifyDelivery, added bool, err error) {
	return addDelivery(ctx, s.db, d, again)
}

func addDelivery(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, d NotifyDelivery, again bool) (row NotifyDelivery, added bool, err error) {
	q := `INSERT INTO notify_delivery(key,category,channel_id,channel_name,title,message,status,attempts,error,created_at,updated_at,next_at,expires_at)
		VALUES(?,?,?,?,?,?,?,?,'',?,?,?,?) ON CONFLICT(key,channel_id) DO UPDATE SET
		channel_name=excluded.channel_name, title=excluded.title, message=excluded.message, status=excluded.status, attempts=excluded.attempts, error='', detail=NULL,
		created_at=excluded.created_at, updated_at=excluded.updated_at, next_at=excluded.next_at, expires_at=excluded.expires_at
		WHERE ? AND notify_delivery.status='failed' RETURNING ` + deliveryColumns
	row, err = scanDelivery(db.QueryRowContext(ctx, q, d.Key, d.Category, d.ChannelID, d.ChannelName, d.Title, d.Message, d.Status, d.Attempts,
		d.CreatedAt, d.CreatedAt, d.NextAt, d.ExpiresAt, again))
	if errors.Is(err, sql.ErrNoRows) {
		row, err = scanDelivery(db.QueryRowContext(ctx, `SELECT `+deliveryColumns+` FROM notify_delivery WHERE key=? AND channel_id=?`, d.Key, d.ChannelID))
		return row, false, err
	}
	return row, err == nil, err
}

// DueDeliveryChannels 返回有到点消息的渠道 ID。
func (s *Store) DueDeliveryChannels(ctx context.Context, now time.Time) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT channel_id FROM notify_delivery WHERE status IN ('pending','sending') AND next_at<=?`, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// NextDeliveryAt 返回最早一条未完成消息的到点时间；没有时返回 0。
func (s *Store) NextDeliveryAt(ctx context.Context) (int64, error) {
	var at sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MIN(next_at) FROM notify_delivery WHERE status IN ('pending','sending')`).Scan(&at)
	return at.Int64, err
}

// ClaimDelivery 认领某渠道最早一条到点的消息并计一次尝试；没有时返回 sql.ErrNoRows。认领是原子的，多个进程不会同时发同一条。
func (s *Store) ClaimDelivery(ctx context.Context, channelID int64, now, lease time.Time) (NotifyDelivery, error) {
	return scanDelivery(s.db.QueryRowContext(ctx, `UPDATE notify_delivery SET status='sending', attempts=attempts+1, next_at=?1, updated_at=?2
		WHERE id=(SELECT id FROM notify_delivery WHERE channel_id=?3 AND status='pending' AND next_at<=?2 ORDER BY id LIMIT 1) AND status='pending'
		RETURNING `+deliveryColumns, lease.UnixMilli(), now.UnixMilli(), channelID))
}

// ClaimDeliveryByID 认领刚登记的一条（不看 NextAt）；已被别处认领时返回 sql.ErrNoRows。
func (s *Store) ClaimDeliveryByID(ctx context.Context, id int64, now, lease time.Time) (NotifyDelivery, error) {
	return scanDelivery(s.db.QueryRowContext(ctx, `UPDATE notify_delivery SET status='sending', attempts=attempts+1, next_at=?, updated_at=?
		WHERE id=? AND status='pending' RETURNING `+deliveryColumns, lease.UnixMilli(), now.UnixMilli(), id))
}

// LastDeliveredAt 返回各渠道最近一次发成功的时间（毫秒，含测试）。站内提示据此判断渠道是不是恢复过。
func (s *Store) LastDeliveredAt(ctx context.Context) (map[int64]int64, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT channel_id, MAX(updated_at) FROM notify_delivery WHERE status='sent' AND category<>'legacy' GROUP BY channel_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var id, at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// FinishDelivery 写入一次发送的结果；成功或放弃后清空正文。
func (s *Store) FinishDelivery(ctx context.Context, d NotifyDelivery) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notify_delivery SET status=?1, error=?2, next_at=?3, updated_at=?4, attempts=?6, detail=?7,
		message=CASE WHEN ?1 IN ('sent','failed') THEN '' ELSE message END WHERE id=?5`, d.Status, d.Error, d.NextAt, d.UpdatedAt, d.ID, d.Attempts, d.Detail)
	return err
}

// FailLostDeliveries 把认领过期（进程在发送途中没了）的消息记为失败并返回：对方可能已经收到，不重发。
func (s *Store) FailLostDeliveries(ctx context.Context, reason string, now time.Time) ([]NotifyDelivery, error) {
	return s.deliveries(ctx, s.db, `UPDATE notify_delivery SET status='failed', error=?, message='', updated_at=?
		WHERE status='sending' AND next_at<=? RETURNING `+deliveryColumns, reason, now.UnixMilli(), now.UnixMilli())
}

// RecentDeliveries 返回最近 limit 条发送记录，新的在前；failedSince 之后没发出去的一律带上，不会被大量资讯推送挤掉。
func (s *Store) RecentDeliveries(ctx context.Context, limit int, failedSince time.Time) ([]NotifyDelivery, error) {
	return s.deliveries(ctx, s.readDB, `SELECT `+deliveryColumns+` FROM notify_delivery
		WHERE id IN (SELECT id FROM notify_delivery ORDER BY created_at DESC, id DESC LIMIT ?) OR (status='failed' AND category<>'test' AND updated_at>=?)
		ORDER BY created_at DESC, id DESC`, limit, failedSince.UnixMilli())
}

// FailedDeliveries 返回 since 之后放弃的消息，最近放弃的在前；用户自己点的测试、试发当场就能看到结果，不算。
func (s *Store) FailedDeliveries(ctx context.Context, since time.Time, limit int) ([]NotifyDelivery, error) {
	return s.deliveries(ctx, s.readDB, `SELECT `+deliveryColumns+` FROM notify_delivery WHERE status='failed' AND category<>'test' AND updated_at>=?
		ORDER BY updated_at DESC, id DESC LIMIT ?`, since.UnixMilli(), limit)
}

func (s *Store) deliveries(ctx context.Context, db *sql.DB, q string, args ...any) ([]NotifyDelivery, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotifyDelivery{}
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// FailingChannels 返回最近一次真正发送（含测试）没成功的渠道 ID；还在重试的、没发就放弃的（渠道停用、过了时限）不算。
func (s *Store) FailingChannels(ctx context.Context) (map[int64]bool, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT channel_id FROM notify_delivery WHERE status='failed' AND id IN (
		SELECT MAX(id) FROM notify_delivery WHERE status IN ('sent','failed') AND attempts>0 AND category<>'legacy' GROUP BY channel_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// PruneDeliveries 删除 before 之前已完成的发送记录。去重仍看 notify_log，删了不会重发。
func (s *Store) PruneDeliveries(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM notify_delivery WHERE status IN ('sent','failed') AND updated_at<?`, before.UnixMilli())
	return err
}

// importNotifyLog 首次建表时把旧的发送记录（notify_log）搬最近 20 条过来，升级后设置页的记录不会突然变空。
func (s *Store) importNotifyLog() error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM notify_delivery LIMIT 1)`).Scan(&n); err != nil || n > 0 {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO notify_delivery(key,category,channel_id,channel_name,title,message,status,attempts,error,created_at,updated_at,next_at,expires_at)
		SELECT key,'legacy',0,result,title,'','sent',1,'',at,at,0,0 FROM (
			SELECT key,result,title,CAST(strftime('%s',sent_at) AS INTEGER)*1000 AS at FROM notify_log ORDER BY sent_at DESC LIMIT 20) WHERE at IS NOT NULL ORDER BY at`)
	return err
}

// SaveCalendarDeliveries 让站内批次、去重状态与本批所有渠道的队列行同时生效。
func (s *Store) SaveCalendarDeliveries(ctx context.Context, key, value string, rows []NotifyDelivery) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = setSetting(ctx, tx, key, value); err != nil {
		return err
	}
	for _, row := range rows {
		if _, _, err = addDelivery(ctx, tx, row, false); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// 用户已关闭或移出范围，撤销尚未外发的日历批次，不计发送失败。
func (s *Store) DiscardCalendarDelivery(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM notify_delivery WHERE id=? AND key LIKE 'calendar:%' AND status='sending'`, id)
	return err
}
