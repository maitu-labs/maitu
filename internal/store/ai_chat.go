package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// P10-C1：AI 投研副驾会话持久化。ai_message 外键级联删除；删除会话时仍在同一事务内显式删除消息，
// 不依赖连接级 foreign_keys 开关。工具轨迹只存工具名、参数摘要、成败与耗时，不存工具原始结果。
const aiChatSchema = `
CREATE TABLE IF NOT EXISTS ai_session (
  id INTEGER PRIMARY KEY,
  title TEXT NOT NULL,
  context_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS ai_session_updated ON ai_session(updated_at, id);
CREATE TABLE IF NOT EXISTS ai_message (
  id INTEGER PRIMARY KEY,
  session_id INTEGER NOT NULL REFERENCES ai_session(id) ON DELETE CASCADE,
  role TEXT NOT NULL,
  content TEXT NOT NULL,
  tool_calls_json TEXT NOT NULL DEFAULT '[]',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS ai_message_session ON ai_message(session_id, id);
`

func (s *Store) migrateAIChat() error {
	if _, err := s.db.Exec(aiChatSchema); err != nil {
		return err
	}
	// v6 尾项：助手消息的思考内容（reasoning_content），后续轮次按服务商规则回传，不返回给前端。
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('ai_message') WHERE name='reasoning'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.db.Exec(`ALTER TABLE ai_message ADD COLUMN reasoning TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// 产生这段思考的服务与模型（接口主机/模型 id）：换了模型或服务商后，旧模型的思考不发给新模型。
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('ai_message') WHERE name='reasoning_model'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.db.Exec(`ALTER TABLE ai_message ADD COLUMN reasoning_model TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return nil
}

// AISession 是一个副驾会话。ContextJSON 为创建时的页面上下文（已由 Web 层白名单校验）。
type AISession struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	ContextJSON string `json:"contextJson"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

// AIMessage 是会话中的一条消息（role 为 user / assistant）。
type AIMessage struct {
	ID            int64  `json:"id"`
	SessionID     int64  `json:"sessionId"`
	Role          string `json:"role"`
	Content       string `json:"content"`
	ToolCallsJSON string `json:"toolCallsJson"`
	CreatedAt     string `json:"createdAt"`
	// Reasoning 是模型的思考内容：只用于后续轮次回传给模型，永远不出现在 API 响应里。
	Reasoning string `json:"-"`
	// ReasoningModel 是产生这段思考的服务与模型（ai.ReasoningOwner），同样不出现在 API 响应里。
	ReasoningModel string `json:"-"`
}

// CreateAISession 新建会话。
func (s *Store) CreateAISession(ctx context.Context, title, contextJSON string, now time.Time) (AISession, error) {
	if contextJSON == "" {
		contextJSON = "{}"
	}
	t := ts(now)
	r, err := s.db.ExecContext(ctx, `INSERT INTO ai_session(title, context_json, created_at, updated_at) VALUES(?,?,?,?)`, title, contextJSON, t, t)
	if err != nil {
		return AISession{}, err
	}
	id, err := r.LastInsertId()
	if err != nil {
		return AISession{}, err
	}
	return AISession{ID: id, Title: title, ContextJSON: contextJSON, CreatedAt: t, UpdatedAt: t}, nil
}

// AISessions 按最近更新倒序列出会话。
func (s *Store) AISessions(ctx context.Context, limit int) ([]AISession, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, title, context_json, created_at, updated_at FROM ai_session ORDER BY updated_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AISession{}
	for rows.Next() {
		var item AISession
		if err := rows.Scan(&item.ID, &item.Title, &item.ContextJSON, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// AISessionByID 返回会话；不存在时返回 sql.ErrNoRows。
func (s *Store) AISessionByID(ctx context.Context, id int64) (AISession, error) {
	var item AISession
	err := s.db.QueryRowContext(ctx, `SELECT id, title, context_json, created_at, updated_at FROM ai_session WHERE id=?`, id).
		Scan(&item.ID, &item.Title, &item.ContextJSON, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

// AIMessages 按时间正序返回会话的消息；limit>0 时只返回最近 limit 条。
func (s *Store) AIMessages(ctx context.Context, sessionID int64, limit int) ([]AIMessage, error) {
	q := `SELECT id, session_id, role, content, tool_calls_json, created_at, reasoning, reasoning_model FROM ai_message WHERE session_id=? ORDER BY id`
	args := []any{sessionID}
	if limit > 0 {
		q = `SELECT * FROM (SELECT id, session_id, role, content, tool_calls_json, created_at, reasoning, reasoning_model FROM ai_message WHERE session_id=? ORDER BY id DESC LIMIT ?) ORDER BY id`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AIMessage{}
	for rows.Next() {
		var m AIMessage
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Role, &m.Content, &m.ToolCallsJSON, &m.CreatedAt, &m.Reasoning, &m.ReasoningModel); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteAISession 删除会话及其全部消息；不存在时返回 sql.ErrNoRows。
func (s *Store) DeleteAISession(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM ai_message WHERE session_id=?`, id); err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, `DELETE FROM ai_session WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

// AppendAITurn 在一个事务内写入一问一答并刷新会话更新时间；会话不存在时返回 sql.ErrNoRows。
func (s *Store) AppendAITurn(ctx context.Context, sessionID int64, user, assistant AIMessage, now time.Time) (userID, assistantID int64, err error) {
	if user.Role != "user" || assistant.Role != "assistant" {
		return 0, 0, errors.New("invalid ai turn roles")
	}
	t := ts(now)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, `UPDATE ai_session SET updated_at=? WHERE id=?`, t, sessionID)
	if err != nil {
		return 0, 0, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return 0, 0, sql.ErrNoRows
	}
	ids := [2]int64{}
	for i, m := range []AIMessage{user, assistant} {
		if m.ToolCallsJSON == "" {
			m.ToolCallsJSON = "[]"
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO ai_message(session_id, role, content, tool_calls_json, created_at, reasoning, reasoning_model) VALUES(?,?,?,?,?,?,?)`, sessionID, m.Role, m.Content, m.ToolCallsJSON, t, m.Reasoning, m.ReasoningModel)
		if err != nil {
			return 0, 0, err
		}
		if ids[i], err = r.LastInsertId(); err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return ids[0], ids[1], nil
}
