package store

import (
	"context"
	"slices"
	"strings"
	"unicode"
)

// securityNewsMergeWindow：不在同一个簇、但标题一样的两条，发布时间相差不超过这么久才合并（毫秒）。
// 更久以前的同题多半是例行公告（“关于回购进展的公告”），是两件事。
const securityNewsMergeWindow = int64(24 * 60 * 60 * 1000)

// SecurityNews 返回一只证券的关联资讯，按时间降序。同一件事被几个来源各发一遍时合并成一条（v7 终审 P2-7）：
// 同一个事件簇，或标题相同且相差不到一天。留最新的一条，来源取并集，重要度取最高；被合并的 id 记在 MergedIDs，
// 通知深链指向其中任意一条都能定位。
func (s *Store) SecurityNews(ctx context.Context, code string, limit int) ([]NewsRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	// 合并前多取一些，合并后仍尽量凑够 limit 条。
	items, err := s.News(ctx, NewsQuery{Codes: []string{code}, Limit: min(limit*3, 500)})
	if err != nil {
		return nil, err
	}
	items = mergeSameNews(items)
	return items[:min(limit, len(items))], nil
}

func mergeSameNews(items []NewsRecord) []NewsRecord {
	out := make([]NewsRecord, 0, len(items))
	byCluster, byTitle := map[string]int{}, map[string]int{}
	for _, item := range items {
		title := newsTitleKey(item.Title)
		at, ok := byCluster[item.ClusterID] // 没有簇的条目不会记进 byCluster
		if !ok && title != "" {
			at, ok = byTitle[title]
			ok = ok && out[at].TS-item.TS <= securityNewsMergeWindow
		}
		if !ok {
			at = len(out)
			if len(item.Sources) == 0 {
				item.Sources = []string{item.Source}
			}
			out = append(out, item)
		} else {
			kept := &out[at]
			kept.Sources = uniqueStrings(append(append(slices.Clone(kept.Sources), item.Source), item.Sources...))
			kept.MergedIDs = append(kept.MergedIDs, item.ID)
			kept.Importance = max(kept.Importance, item.Importance)
			kept.Read, kept.Mine = kept.Read || item.Read, kept.Mine || item.Mine
			if kept.URL == "" {
				kept.URL = item.URL
			}
			if kept.AI == nil {
				kept.AI = item.AI
			}
		}
		if item.ClusterID != "" {
			byCluster[item.ClusterID] = at
		}
		if title != "" {
			byTitle[title] = at
		}
	}
	return out
}

// newsTitleKey 是比较标题用的写法：去掉空白与标点、统一大小写；太短的（不到 6 个字）不参与同题合并。
func newsTitleKey(title string) string {
	var b strings.Builder
	n := 0
	for _, r := range title {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
		n++
	}
	if n < 6 {
		return ""
	}
	return b.String()
}
