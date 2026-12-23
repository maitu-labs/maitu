package store

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"
)

// 选股“排除行业 / 概念”的名称识别：选股页、AI 工具、多因子回测与一句话选股共用。
// 排除比“只要”更怕认错，所以认不出来一律报错并给出相近名称，不悄悄忽略。

// boardIndustryL1 / boardIndustryL3 是一级、三级行业的板块类别（二级为 BoardIndustry）。
const (
	boardIndustryL1 = "industry_l1"
	boardIndustryL3 = "industry_l3"
)

// BoardAlias 是行业的常见口语说法 → 板块名（按顺序找，第一个存在的为准）。
type BoardAlias struct{ Words, Targets []string }

// BoardAliases 是口语说法表。
var BoardAliases = []BoardAlias{
	{[]string{"银行"}, []string{"银行"}},
	{[]string{"券商", "证券"}, []string{"证券"}},
	{[]string{"保险"}, []string{"保险"}},
	{[]string{"白酒"}, []string{"白酒", "白酒概念", "酿酒"}},
	{[]string{"啤酒", "酒类"}, []string{"酿酒"}},
	{[]string{"芯片"}, []string{"半导体", "芯片"}},
	{[]string{"房地产", "地产"}, []string{"房地产", "房地产开发"}},
	{[]string{"煤炭", "煤矿"}, []string{"煤炭", "煤炭开采"}},
	{[]string{"电力", "电力股"}, []string{"电力"}},
	{[]string{"军工"}, []string{"国防军工", "军工", "军工电子"}},
	{[]string{"中药"}, []string{"中药"}},
	{[]string{"医药", "制药"}, []string{"医药医疗", "医药生物", "医药", "化学制药"}},
	{[]string{"家电"}, []string{"家用电器", "家电", "白色家电"}},
	{[]string{"钢铁"}, []string{"钢铁", "普钢"}},
	{[]string{"汽车"}, []string{"汽车", "乘用车"}},
	{[]string{"光伏"}, []string{"光伏设备", "光伏"}},
	{[]string{"游戏"}, []string{"游戏"}},
	{[]string{"高速公路", "公路"}, []string{"公路铁路"}},
	{[]string{"教培"}, []string{"教育培训"}},
	{[]string{"火电"}, []string{"火力发电"}},
	{[]string{"水电"}, []string{"水力发电"}},
	{[]string{"有色金属"}, []string{"有色"}},
	{[]string{"非银行金融", "非银"}, []string{"非银金融"}},
}

// BoardGroups 是一个说法对应几个行业的情况，只用于排除（“不要金融股”）；“只要”一次只能按一个行业筛。
var BoardGroups = map[string][]string{"金融": {"银行", "非银金融"}, "大金融": {"银行", "非银金融"}}

// boardTooBroad 是太宽的说法：名称里碰巧含它的行业不能代表它（“消费”≠“消费电子”）。
var boardTooBroad = []string{"消费", "科技", "制造", "设备", "材料", "服务", "其他", "综合"}

// maxPartialBoards：名称里含这个说法的行业多于这个数时不猜，列出来让用户选。
const maxPartialBoards = 3

func excludeRank(kind string) int {
	switch kind {
	case boardIndustryL1: // 排除按最宽的一层理解
		return 0
	case BoardIndustry:
		return 1
	case boardIndustryL3:
		return 2
	}
	return 3
}

// ResolveExcludeBoards 把一个要排除的代码或说法认成板块（可能多个，如“金融”）；认不出时返回相近的名称。
func ResolveExcludeBoards(boards []Board, key string) (hit []Board, near []string) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, nil
	}
	exact := func(name string) (Board, bool) {
		best, ok := Board{}, false
		for _, b := range boards {
			if b.Code == name {
				return b, true
			}
			if strings.EqualFold(b.Name, name) && (!ok || excludeRank(b.Kind) < excludeRank(best.Kind)) {
				best, ok = b, true
			}
		}
		return best, ok
	}
	names := []string{key}
	short := key
	for _, suffix := range []string{"股票", "个股", "龙头", "概念股", "行业", "板块", "概念", "类", "股"} {
		if s := strings.TrimSuffix(short, suffix); s != short && s != "" {
			short = s
			names = append(names, short)
		}
	}
	for _, name := range names {
		if b, ok := exact(name); ok {
			return []Board{b}, nil
		}
		for _, target := range BoardGroups[name] {
			if b, ok := exact(target); ok {
				hit = append(hit, b)
			}
		}
		if len(hit) > 0 {
			return hit, nil
		}
		for _, a := range BoardAliases {
			if !slices.Contains(a.Words, name) {
				continue
			}
			for _, target := range a.Targets {
				if b, ok := exact(target); ok {
					return []Board{b}, nil
				}
			}
		}
	}
	if utf8.RuneCountInString(short) < 2 {
		return nil, nil
	}
	for _, suffix := range []string{"概念", "板块"} { // “华为汽车概念”“ST”
		if b, ok := exact(short + suffix); ok {
			return []Board{b}, nil
		}
	}
	// 名称里含这个说法的行业：取最宽的一层，数量少时全部排除（“电商”→ 综合电商、跨境电商、电商服务）。
	for rank := range 4 {
		var part []Board
		for _, b := range boards {
			if excludeRank(b.Kind) == rank && strings.Contains(strings.ToLower(b.Name), strings.ToLower(short)) {
				part = append(part, b)
			}
		}
		if len(part) == 0 {
			continue
		}
		if rank < 3 && len(part) <= maxPartialBoards && !slices.Contains(boardTooBroad, short) {
			return part, nil
		}
		for _, b := range part {
			if len(near) < 5 {
				near = append(near, b.Name)
			}
		}
	}
	return nil, near
}

// ExcludeNotFoundError 表示要排除的行业 / 概念没有认出来。
type ExcludeNotFoundError struct {
	Key    string
	Near   []string
	Synced bool // 本地有没有板块表
}

func (e *ExcludeNotFoundError) Error() string {
	if !e.Synced {
		return "没识别出要排除的“" + e.Key + "”：本地还没有板块数据，先在数据页同步通达信板块"
	}
	if len(e.Near) > 0 {
		return "没识别出要排除的“" + e.Key + "”，相近的有：" + strings.Join(e.Near, "、")
	}
	return "没识别出要排除的“" + e.Key + "”，请改用行业或概念的名称"
}

// ExcludeBoards 把要排除的代码或说法逐个认成板块（去重，保持顺序）；有一个认不出就返回 *ExcludeNotFoundError。
func (s *Store) ExcludeBoards(ctx context.Context, keys []string) ([]Board, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	all, err := s.BoardsWithCounts(ctx, "")
	if err != nil {
		return nil, err
	}
	boards := make([]Board, len(all))
	for i, b := range all {
		boards[i] = b.Board
	}
	var out []Board
	for _, key := range keys {
		hit, near := ResolveExcludeBoards(boards, key)
		if len(hit) == 0 {
			return nil, &ExcludeNotFoundError{Key: key, Near: near, Synced: len(boards) > 0}
		}
		for _, b := range hit {
			if !slices.ContainsFunc(out, func(x Board) bool { return x.Code == b.Code }) {
				out = append(out, b)
			}
		}
	}
	return out, nil
}
