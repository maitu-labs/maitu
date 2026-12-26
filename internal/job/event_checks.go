package job

import (
	"context"
	"encoding/json"
	"time"

	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/store"
)

// EventCalendarCheck 记录联网检查，不使用事件写入时间（导入 CSV 会改变它，查无新增却不会）。
type EventCalendarCheck struct {
	CheckedAt string `json:"checkedAt,omitempty"`
	Verified  bool   `json:"verified"`
}

type cnEventCheck struct {
	Appointments bool `json:"appointments"`
	EventCalendarCheck
	Codes map[string]string `json:"codes,omitempty"`
}

const eventCheckKey = "calendar.event_check."

func (e *EventSyncer) recordCheck(ctx context.Context, rep EventSyncReport, codes map[string]string, windows map[events.Kind]events.Query) {
	done := map[events.Kind]bool{}
	for _, r := range rep.Kinds {
		done[r.Kind] = r.Error == "" && r.Fetched < windows[r.Kind].Limit
	}
	check := cnEventCheck{Codes: codes, Appointments: done[events.KindAppointment]}
	check.CheckedAt = rep.Finished.UTC().Format(time.RFC3339)
	check.Verified = true
	for _, kind := range events.AllKinds {
		check.Verified = check.Verified && done[kind]
	}
	raw, err := json.Marshal(check)
	if err == nil {
		err = e.st.SetMeta(ctx, eventCheckKey+rep.Scope, string(raw))
	}
	if err != nil {
		e.logf("记录事件日历检查时间失败：%v", err)
	}
}

// CheckCNEvents 取最近一次适用的检查。新增自选、失败、只查一类或触及条数上限都不能断言零命中。
func CheckCNEvents(ctx context.Context, st *store.Store, codes map[string]string) EventCalendarCheck {
	var result EventCalendarCheck
	if len(codes) == 0 {
		return result
	}
	for _, scope := range []string{EventScopeMarket, EventScopeWatch} {
		var c cnEventCheck
		raw, err := st.Meta(ctx, eventCheckKey+scope)
		if err != nil || json.Unmarshal([]byte(raw), &c) != nil || c.CheckedAt <= result.CheckedAt {
			continue
		}
		if scope == EventScopeWatch {
			covered := 0
			for code, kind := range codes {
				if c.Codes[code] == kind {
					covered++
				}
			}
			if covered == 0 {
				continue
			}
			c.Verified = c.Verified && covered == len(codes)
		}
		c.Verified = c.Verified && c.Appointments
		result = c.EventCalendarCheck
	}
	return result
}

// CheckUSEvents 只看自选证券的财报日同步结果，不混入一致预期或其他证券的时间。
func CheckUSEvents(ctx context.Context, st *store.Store, codes []string) EventCalendarCheck {
	states, err := st.IntlFetchStates(ctx, USMarketID, store.IntlDatasetEvents)
	if err != nil {
		return EventCalendarCheck{}
	}
	c := EventCalendarCheck{Verified: len(codes) > 0}
	for _, code := range codes {
		row := states[code]
		c.CheckedAt = max(c.CheckedAt, row.CheckedAt)
		if row.CheckedAt == "" || row.Note != "" || (row.Status != store.IntlFetchOK && row.Status != store.IntlFetchNone) {
			c.Verified = false
		}
	}
	return c
}
