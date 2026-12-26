package job

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/store"
)

// 按现约日期查近期日程。上次仍待披露、本次没出现的，按报告期分批复查，
// 区分改出窗口与已披露。查空或任一页失败都不能撤销已有预约。
func (e *EventSyncer) syncAppointments(ctx context.Context, q events.Query, filter map[string]string, kr *EventKindReport) ([]events.Event, error) {
	seen := map[string]bool{}
	var items []events.Event
	var rows []store.ReportAppointment
	fetch := func(query events.Query) error {
		data, err := e.fetch.Fetch(ctx, events.KindAppointment, query)
		if err != nil {
			return err
		}
		kr.Fetched += len(data)
		if kr.Fetched >= q.Limit {
			return errors.New("财报预约触及上限，未更新")
		}
		for _, ev := range data {
			if filter != nil && filter[ev.Code] != store.SecStock {
				continue
			}
			a := ev.Appointment
			if a == nil {
				return errors.New("缺少财报预约明细")
			}
			seen[ev.Code+":"+a.Period] = true
			items = append(items, ev)
			rows = append(rows, store.ReportAppointment{Code: ev.Code, Period: a.Period, Type: a.Type, First: a.First, Changes: strings.Join(a.Changes, ","), Current: a.Current, Actual: a.Actual, Published: a.Published, Title: strings.TrimSpace(ev.Name + " " + ev.Title)})
		}
		return nil
	}
	if err := fetch(q); err != nil {
		return nil, err
	}
	from := e.now().In(ds.Shanghai).AddDate(0, 0, -30).Format(time.DateOnly)
	pending, err := e.st.PendingAppointments(ctx, from)
	if err != nil {
		return nil, err
	}
	for period, codes := range pending {
		codes = slices.DeleteFunc(codes, func(code string) bool {
			return seen[code+":"+period] || filter != nil && filter[code] != store.SecStock
		})
		for batch := range slices.Chunk(codes, 80) {
			if err := fetch(events.Query{From: period, Period: period, Codes: batch, Limit: q.Limit}); err != nil {
				return nil, err
			}
		}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	accepted, changed, err := e.st.SaveAppointments(ctx, rows, e.now())
	if err != nil {
		return nil, err
	}
	kr.Kept = len(accepted)
	kr.Inserted = changed
	var upcoming []events.Event
	for _, i := range accepted {
		if !rows[i].Published {
			upcoming = append(upcoming, items[i])
		}
	}
	return upcoming, nil
}
