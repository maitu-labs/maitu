package job

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/datasource/csindex"
	"market-thermometer/internal/datasource/eastmoney"
	"market-thermometer/internal/store"
)

// v4 P4：云图左栏“沪深300”“中证A500”范围的成分名单。通达信 MAC 板块里没有这两个指数（实测），
// 先取中证官网成分文件，失败再取东财数据中心报表；只数不合理（防止拿到半截文件）时不入库。
// 每周刷新一次；失败时上一次成功的名单继续用，1 小时后再试，失败原因写进 index_member_meta 供接口说明。
// 刷新由云图接口按需在后台触发（不在请求路径上等待），不另起常驻任务。

// CloudIndex 是一个需要成分名单的指数范围。
type CloudIndex struct {
	Code     string // 指数代码
	Name     string
	Min, Max int // 名单只数的合理范围
}

// CloudIndices 是云图左栏需要成分名单的指数。
var CloudIndices = []CloudIndex{
	{Code: "000300", Name: "沪深300", Min: 280, Max: 320},
	{Code: "000510", Name: "中证A500", Min: 470, Max: 530},
}

const (
	indexMembersEvery = 7 * 24 * time.Hour // 每周刷新
	indexMembersRetry = time.Hour          // 失败后的重试间隔
)

// IndexMemberSyncer 刷新指数成分名单。
type IndexMemberSyncer struct {
	st      *store.Store
	fetchCS func(ctx context.Context, code string) ([]string, error)
	fetchEM func(ctx context.Context, code string) ([]string, error)
	now     func() time.Time
	logf    func(string, ...any)

	mu      sync.Mutex
	running map[string]bool
}

func NewIndexMemberSyncer(st *store.Store) *IndexMemberSyncer {
	// 中证官网与东财都是境内站点，直连不走代理。
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: nil}}
	return &IndexMemberSyncer{
		st: st,
		fetchCS: func(ctx context.Context, code string) ([]string, error) {
			return csindex.FetchConstituents(ctx, client, code)
		},
		fetchEM: func(ctx context.Context, code string) ([]string, error) {
			return eastmoney.FetchIndexComponents(ctx, client, code)
		},
		now: time.Now, logf: log.Printf, running: map[string]bool{},
	}
}

// SetFetchers 替换两个来源的抓取函数（测试注入，不联网）。
func (s *IndexMemberSyncer) SetFetchers(cs, em func(ctx context.Context, code string) ([]string, error)) {
	s.fetchCS, s.fetchEM = cs, em
}

// SetNow 替换时钟（测试用）。
func (s *IndexMemberSyncer) SetNow(fn func() time.Time) { s.now = fn }

// IndexMembersDue 判断名单要不要刷新：从未成功过、或成功已满一周；且距上次尝试超过 1 小时。
func IndexMembersDue(meta store.IndexMemberMeta, now time.Time) bool {
	if meta.LastTry > 0 && now.Sub(time.UnixMilli(meta.LastTry)) < indexMembersRetry {
		return false
	}
	return meta.UpdatedAt == 0 || now.Sub(time.UnixMilli(meta.UpdatedAt)) >= indexMembersEvery
}

// CloudMembers 是本次请求检查刷新条件时读到的成分与元数据。
type CloudMembers struct {
	Codes map[string]bool
	Meta  store.IndexMemberMeta
}

// EnsureFresh 返回本次名单，到期的在后台刷新（同一指数同时只跑一份）。
func (s *IndexMemberSyncer) EnsureFresh(ctx context.Context, goFn func(func(context.Context)) bool) map[string]CloudMembers {
	members := make(map[string]CloudMembers, len(CloudIndices))
	for _, idx := range CloudIndices {
		codes, meta, err := s.st.IndexMembers(ctx, idx.Code)
		if err != nil {
			codes = nil
		}
		members[idx.Code] = CloudMembers{Codes: codes, Meta: meta}
		if err != nil || !IndexMembersDue(meta, s.now()) {
			continue
		}
		s.mu.Lock()
		if s.running[idx.Code] {
			s.mu.Unlock()
			continue
		}
		s.running[idx.Code] = true
		s.mu.Unlock()
		idx := idx
		started := goFn(func(ctx context.Context) {
			defer func() {
				s.mu.Lock()
				delete(s.running, idx.Code)
				s.mu.Unlock()
			}()
			rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			if err := s.Refresh(rctx, idx); err != nil && ctx.Err() == nil {
				s.logf("指数成分 %s 刷新失败（沿用上次名单）：%v", idx.Name, err)
			}
		})
		if !started {
			s.mu.Lock()
			delete(s.running, idx.Code)
			s.mu.Unlock()
		}
	}
	return members
}

// Refresh 刷新一个指数的名单：中证官网 → 东财；都失败时记录原因、旧名单保留。
func (s *IndexMemberSyncer) Refresh(ctx context.Context, idx CloudIndex) error {
	var reasons []string
	for _, src := range []struct {
		name, label string
		fetch       func(context.Context, string) ([]string, error)
	}{{"csindex", "中证官网", s.fetchCS}, {"eastmoney", "东财数据中心", s.fetchEM}} {
		if src.fetch == nil {
			continue
		}
		codes, err := src.fetch(ctx, idx.Code)
		if err == nil && (len(codes) < idx.Min || len(codes) > idx.Max) {
			err = fmt.Errorf("名单 %d 只，不在合理范围 %d–%d", len(codes), idx.Min, idx.Max)
		}
		if err != nil {
			reasons = append(reasons, src.label+"："+friendlyFetchError(err))
			continue
		}
		if err := s.st.ReplaceIndexMembers(ctx, idx.Code, src.name, codes, s.now().UnixMilli()); err != nil {
			return err
		}
		s.logf("指数成分 %s 已更新：%d 只（%s）", idx.Name, len(codes), src.label)
		return nil
	}
	reason := strings.Join(reasons, "；")
	if err := s.st.RecordIndexMemberFailure(ctx, idx.Code, reason, s.now().UnixMilli()); err != nil {
		return err
	}
	return fmt.Errorf("%s", reason)
}

// friendlyFetchError 把抓取错误压成给人看的短语（界面上展示，不带 URL 等细节）。
func friendlyFetchError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "http 403"), strings.Contains(msg, "http 429"):
		return "被限流（403/429）"
	case strings.Contains(msg, "deadline exceeded"), strings.Contains(msg, "timeout"), strings.Contains(msg, "Timeout"):
		return "超时"
	case strings.Contains(msg, "冷却"), strings.Contains(msg, "熔断"):
		return "限流冷却中"
	case strings.Contains(msg, "不在合理范围"):
		return msg
	case strings.Contains(msg, "xls"), strings.Contains(msg, "成分文件"):
		return "文件格式变了"
	}
	return "暂时取不到"
}
