package events

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// Appointment 分开保留预约变更链与实际披露，不用公告落款推算发布时间。
type Appointment struct {
	Period, Type, First, Current, Actual string
	Changes                              []string
	Published                            bool
}

func (a Appointment) Label() string {
	year, _, _ := strings.Cut(a.Period, "-")
	return year + " " + map[string]string{"1": "一季报", "2": "半年报", "3": "三季报", "4": "年报"}[a.Type]
}

func (a Appointment) title() string {
	label := "财报：" + a.Label()
	switch {
	case a.Actual != "":
		label += " 已于 " + a.Actual + " 披露"
	case a.Published:
		label += " 已披露"
	case a.Current < a.First:
		label += " 提前至 " + a.Current
	case a.Current > a.First:
		label += " 延后至 " + a.Current
	default:
		label += " 预约 " + a.Current
	}
	if a.First != a.Current {
		label += "（原 " + a.First + "）"
	}
	return label
}

func appointments(rows []map[string]any, q Query) ([]Event, error) {
	var out []Event
	seen := map[string]bool{}
	for _, r := range rows {
		code := str(r["SECURITY_CODE"])
		a := Appointment{Period: day(r["REPORT_DATE"]), Type: str(r["REPORT_TYPE"]), First: day(r["FIRST_APPOINT_DATE"]), Current: day(r["APPOINT_PUBLISH_DATE"]), Actual: day(r["ACTUAL_PUBLISH_DATE"])}
		if !codeRe.MatchString(code) || (q.Period != "" && a.Period != q.Period) || len(q.Codes) > 0 && !slices.Contains(q.Codes, code) {
			return nil, errors.New("财报预约返回了范围外的记录")
		}
		if r["SECURITY_TYPE"] != nil && str(r["SECURITY_TYPE"]) != "A股" {
			continue
		}
		for _, key := range []string{"FIRST_CHANGE_DATE", "SECOND_CHANGE_DATE", "THIRD_CHANGE_DATE", "ACTUAL_PUBLISH_DATE"} {
			if str(r[key]) == "" {
				continue
			}
			d := day(r[key])
			if _, err := time.Parse(time.DateOnly, d); err != nil {
				return nil, errors.New("财报改期或实际日期无效")
			}
			if key != "ACTUAL_PUBLISH_DATE" {
				a.Changes = append(a.Changes, d)
			}
		}
		for _, d := range []string{a.First, a.Current, a.Period} {
			if _, err := time.Parse(time.DateOnly, d); err != nil {
				return nil, errors.New("财报预约缺少有效日期")
			}
		}
		if len(a.Type) != 1 || !strings.Contains("1234", a.Type) {
			return nil, errors.New("未知报告类型")
		}
		a.Published = a.Actual != "" || str(r["IS_PUBLISH"]) == "1"
		group := a.Period + ":" + a.Type
		if seen[code+group] {
			return nil, errors.New("财报预约重复，未更新")
		}
		seen[code+group] = true
		out = append(out, Event{Kind: KindAppointment, Group: group, Code: code, Name: plain(str(r["SECURITY_NAME_ABBR"])), Title: a.title(), Date: a.Current, Appointment: &a})
	}
	return out, nil
}
