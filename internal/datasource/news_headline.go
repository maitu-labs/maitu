package datasource

import "strings"

// newsHeadlineMinRunes：【】里至少这么长才当作标题拆出来；更短的多半是“【早报】”“【公告】”这类栏目标签。
const newsHeadlineMinRunes = 8

// NewsHeadline 从“【标题】正文……”形式的快讯里取出标题（新浪 7×24 等源没有单独的标题字段，整段正文当标题）。
// 不是这种形式、或【】里太短（栏目标签）时返回空串。
func NewsHeadline(text string) string {
	text = strings.TrimSpace(text)
	rest, ok := strings.CutPrefix(text, "【")
	if !ok {
		return ""
	}
	head, _, ok := strings.Cut(rest, "】")
	head = strings.TrimSpace(head)
	if !ok || len([]rune(head)) < newsHeadlineMinRunes || strings.Contains(head, "【") {
		return ""
	}
	return head
}
