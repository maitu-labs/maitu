package store

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"
	"testing"
)

// 算完正要落结果时被打断（给用户的计算让路、停机）：照样写完，不白算。
func TestFactorResearchSavedAfterCancel(t *testing.T) {
	s := openTemp(t)
	seedDays(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	q, err := s.factorResearchQuery(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(FactorResearch{AsOf: q.asOf, Samples: 7})
	cancel()
	s.saveFactorResearch(ctx, q, string(payload))
	if out, ok, err := s.FactorResearchCached(context.Background(), "", ""); err != nil || !ok || out.Samples != 7 {
		t.Fatalf("缓存应写完：%+v %v %v", out, ok, err)
	}
	if last, ok, err := s.FactorResearchLastResult(context.Background(), "", ""); err != nil || !ok || last.Result.Samples != 7 {
		t.Fatalf("上次结果应写完：%+v %v %v", last, ok, err)
	}
}

// 缓存写不进去：记日志，另一份照写。
func TestFactorResearchSaveFailureIsLogged(t *testing.T) {
	s := openTemp(t)
	seedDays(t, s)
	ctx := context.Background()
	if _, err := s.duck.Exec(`CREATE TABLE factor_research_cache(cache_key VARCHAR PRIMARY KEY)`); err != nil { // 缺列，写入必然失败
		t.Fatal(err)
	}
	q, err := s.factorResearchQuery(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	s.saveFactorResearch(ctx, q, `{"samples":7}`)
	if !strings.Contains(buf.String(), "因子研究结果没有写进缓存") {
		t.Fatalf("应记日志，得到 %q", buf.String())
	}
	if _, ok, err := s.FactorResearchLastResult(ctx, "", ""); err != nil || !ok {
		t.Fatalf("上次结果应照写：%v %v", ok, err)
	}
}
