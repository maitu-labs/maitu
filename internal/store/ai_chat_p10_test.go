package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/store/storetest"
)

func TestAIChatSessionsCascadeAndOrder(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "ai-chat.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	now := time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC)
	a, err := st.CreateAISession(ctx, "A", "", now)
	if err != nil || a.ContextJSON != "{}" {
		t.Fatalf("create = %+v %v", a, err)
	}
	b, _ := st.CreateAISession(ctx, "B", `{"page":"quote"}`, now.Add(time.Minute))
	if _, _, err := st.AppendAITurn(ctx, a.ID, AIMessage{Role: "user", Content: "q1"}, AIMessage{Role: "assistant", Content: "a1", ToolCallsJSON: `[{"tool":"x"}]`}, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AppendAITurn(ctx, a.ID, AIMessage{Role: "user", Content: "q2"}, AIMessage{Role: "assistant", Content: "a2"}, now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	list, _ := st.AISessions(ctx, 0)
	if len(list) != 2 || list[0].ID != a.ID || list[1].ID != b.ID {
		t.Fatalf("order = %+v", list)
	}
	all, _ := st.AIMessages(ctx, a.ID, 0)
	last, _ := st.AIMessages(ctx, a.ID, 3)
	if len(all) != 4 || all[1].ToolCallsJSON != `[{"tool":"x"}]` || all[3].ToolCallsJSON != "[]" || len(last) != 3 || last[0].Content != "a1" || last[2].Content != "a2" {
		t.Fatalf("messages = %+v / %+v", all, last)
	}
	if _, _, err := st.AppendAITurn(ctx, 999, AIMessage{Role: "user"}, AIMessage{Role: "assistant"}, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("append to missing session = %v", err)
	}
	if _, _, err := st.AppendAITurn(ctx, a.ID, AIMessage{Role: "assistant"}, AIMessage{Role: "user"}, now); err == nil {
		t.Fatal("roles must be validated")
	}
	if err := st.DeleteAISession(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	var orphans int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ai_message`).Scan(&orphans); err != nil || orphans != 0 {
		t.Fatalf("orphans = %d %v", orphans, err)
	}
	if err := st.DeleteAISession(ctx, a.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("second delete = %v", err)
	}
	// 外键级联：直接删会话行也会带走消息
	if _, _, err := st.AppendAITurn(ctx, b.ID, AIMessage{Role: "user", Content: "q"}, AIMessage{Role: "assistant", Content: "a"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, `DELETE FROM ai_session WHERE id=?`, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ai_message`).Scan(&orphans); err != nil || orphans != 0 {
		t.Fatalf("cascade orphans = %d %v", orphans, err)
	}
}
