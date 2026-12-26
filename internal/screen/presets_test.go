package screen

import (
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"testing"
)

// 内置方案的 id 与名字必须与选股页一致：信号战绩按 id 记账，前端卡片按 id 取战绩。
func TestPresetIDsMatchScreenerPage(t *testing.T) {
	src, err := os.ReadFile("../../web/src/screenerPresets.ts")
	if err != nil {
		t.Skipf("前端源码不可读：%v", err)
	}
	block := regexp.MustCompile(`(?s)const PRESETS[^=]*=\s*\[(.*?)\n\]`).FindSubmatch(src)
	if block == nil {
		t.Fatal("screenerPresets.ts 里找不到 PRESETS")
	}
	var web, webNames []string
	for _, m := range regexp.MustCompile(`id: '([^']+)', name: '([^']+)'`).FindAllSubmatch(block[1], -1) {
		web = append(web, string(m[1]))
		webNames = append(webNames, string(m[2]))
	}
	// 前端覆盖默认值（空串清空条件），后端的筛选、排序列与方向都必须逐项相同。
	patches := regexp.MustCompile(`patch: \{([^}]+)\}`).FindAllSubmatch(block[1], -1)
	if len(patches) != len(Presets) {
		t.Fatal("未找到全部内置方案条件")
	}
	for i, patch := range patches {
		q := url.Values{"kind": {"stock"}, "mvMin": {"50"}, "sort": {"mv"}, "desc": {"1"}}
		for _, pair := range regexp.MustCompile(`(\w+): '([^']*)'`).FindAllSubmatch(patch[1], -1) {
			if len(pair[2]) == 0 {
				q.Del(string(pair[1]))
			} else {
				q.Set(string(pair[1]), string(pair[2]))
			}
		}
		if !reflect.DeepEqual(q, Presets[i].Query) {
			t.Errorf("%s 页面 %v / 回测 %v", Presets[i].ID, q, Presets[i].Query)
		}
	}
	var ours, names []string
	for _, p := range Presets {
		ours = append(ours, p.ID)
		names = append(names, p.Label)
	}
	if !slices.Equal(web, ours) {
		t.Fatalf("preset ids = %v, screenerPresets.ts = %v", ours, web)
	}
	// 白话名同样一致：战绩悬停提示里的方案名与卡片标题是同一个。
	if !slices.Equal(webNames, names) {
		t.Fatalf("preset labels = %v, screenerPresets.ts names = %v", names, webNames)
	}
}

func TestPresetFilters(t *testing.T) {
	p, ok := FindPreset("dividend-low-vol")
	if !ok {
		t.Fatal("missing preset")
	}
	f := p.Filter()
	if f.Kind != "stock" || f.MVMin == nil || *f.MVMin != 50 || f.DivYieldMin == nil || *f.DivYieldMin != 3 || f.Vol20Max == nil || *f.Vol20Max != 25 {
		t.Fatalf("filter = %+v", f)
	}
	if key, desc := p.Sort(); key != "divYieldTtm" || !desc {
		t.Fatalf("sort = %s %v", key, desc)
	}
	etf, _ := FindPreset("etf-mom")
	if f := etf.Filter(); f.Kind != "fund" || f.MVMin != nil || etf.Factor != "" {
		t.Fatalf("etf filter = %+v factor=%q", f, etf.Factor)
	}
	if key, desc := (Preset{Query: q("sort", "pe", "desc", "0")}).Sort(); key != "pe" || desc {
		t.Fatalf("asc sort = %s %v", key, desc)
	}
	if _, ok := FindPreset("nope"); ok {
		t.Fatal("unknown preset found")
	}
}
