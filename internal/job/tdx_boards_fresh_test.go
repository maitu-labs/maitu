package job

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/store"
)

// hookMAC 在取某个板块的成分之前回调，用来在同步中途观察状态。
type hookMAC struct {
	*fakeMAC
	before func(board string)
}

func (h *hookMAC) BoardMembersPage(board string, start uint32, size uint8) ([]tdx.MACMember, error) {
	h.before(board)
	return h.fakeMAC.BoardMembersPage(board, start, size)
}

func freshMAC() *fakeMAC {
	return &fakeMAC{
		lists: map[uint16][]tdx.MACBoard{
			tdx.BoardTypeIndustry:   {{Code: "881001", Name: "白酒"}, {Code: "881002", Name: "银行"}},
			tdx.BoardTypeIndustryL1: {{Code: "880801", Name: "食品饮料"}, {Code: "880802", Name: "金融"}},
			tdx.BoardTypeIndustryL3: {{Code: "882001", Name: "高端白酒"}},
			tdx.BoardTypeConcept:    {{Code: "885001", Name: "概念"}},
		},
		members: map[string][]tdx.MACMember{
			"881001": macMembers("600519", "000858"), "881002": macMembers("601398"),
			"880801": macMembers("600519", "000858"), "880802": macMembers("601398"),
			"882001": macMembers("600519"), "885001": macMembers("600519", "601398"),
		},
	}
}

// v9 L13-C：全新空库上，二级、一级行业取完就先落库（云图、行业热力可用），不等概念板块；清单里的一行同步显示进度。
func TestTDXBoardFreshInstallPersistsIndustriesFirst(t *testing.T) {
	f := freshMAC()
	s, st := newBoardSyncer(t, f, 3000)
	ctx := context.Background()
	clock := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	in := &Initializer{runner: nil, store: st, now: s.now, loaded: true, boards: s, status: InitStatus{State: InitRunning, Phases: freshPhases()}}
	row := func() InitPhase {
		t.Helper()
		phases := in.Status(ctx).Phases
		if len(phases) != len(initPhaseDefs)+1 || phases[4].Key != InitPhaseBoards || phases[5].Key != "prep" || phases[6].Key != "stocks" {
			t.Fatalf("行业分类排在全市场日线之前：%+v", phases)
		}
		return phases[4]
	}
	if p := row(); p.State != PhasePending {
		t.Fatalf("还没开始：%+v", p)
	}

	seen := map[string]bool{}
	s.newClient = func() (tdx.MACBoardClient, error) {
		return &hookMAC{fakeMAC: f, before: func(board string) {
			seen[board] = true
			primary, err := st.AllPrimaryIndustries(ctx)
			if err != nil {
				t.Error(err)
			}
			p := row()
			switch board {
			case "881002": // 还在取二级行业
				if len(primary) != 0 || p.State != PhaseRunning || p.Done != 2 || p.Total != 4 || !strings.Contains(p.Detail, "已取 2 / 4 个行业，大约还要 3 分钟") {
					t.Errorf("取行业期间：%d 只已归类，%+v", len(primary), p)
				}
			case "882001", "885001": // 行业取完，三级与概念还在取
				if len(primary) != 3 || p.State != PhaseDone || !strings.Contains(p.Detail, "概念板块还在后台同步") {
					t.Errorf("行业取完应已落库：%d 只已归类，%+v", len(primary), p)
				}
				boards, _ := st.IndustryBoards(ctx)
				i := slices.IndexFunc(boards, func(b store.Board) bool { return b.Code == "881001" })
				if i < 0 || boards[i].ParentCode != "880801" {
					t.Errorf("提前落库也要推出一级行业：%+v", boards)
				}
				if v, _ := st.Setting(ctx, SettingTDXBoardsSync); v != "" {
					t.Error("整轮没跑完，不写最近同步时间")
				}
			}
		}}, nil
	}
	stats, err := s.SyncOnce(ctx)
	if err != nil || !stats.Persisted || !seen["882001"] || !seen["885001"] {
		t.Fatalf("整轮照常落库：%+v %v", stats, err)
	}
	if got := membersOf(t, st, "885001"); len(got) != 2 {
		t.Fatalf("概念板块：%v", got)
	}
	if v, _ := st.Setting(ctx, SettingTDXBoardsSync); v == "" {
		t.Fatal("整轮跑完要写最近同步时间")
	}
}

// 已有行业分类的实例：中途失败时旧数据原样保留，不会只更新一半。
func TestTDXBoardExistingInstallKeepsOneShotPersist(t *testing.T) {
	f := freshMAC()
	s, st := newBoardSyncer(t, f, 3000)
	ctx := context.Background()
	if _, err := s.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	f.members["881001"] = macMembers("600519")
	s.maxCalls = 9 // 4 次列表 + 行业成分，取到三级、概念时截断
	if stats, _ := s.SyncOnce(ctx); stats.Persisted || !stats.Truncated {
		t.Fatalf("应截断：%+v", stats)
	}
	if got := membersOf(t, st, "881001"); len(got) != 2 {
		t.Fatalf("旧成员应保留：%v", got)
	}
}

// 新装第一次没取到：5、10 分钟后就再试，不等一小时；进度写清几点重试。
func TestTDXBoardFreshInstallRetriesSoon(t *testing.T) {
	f := freshMAC()
	s, _ := newBoardSyncer(t, f, 3000)
	ctx := context.Background()
	clock := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	fail := true
	s.newClient = func() (tdx.MACBoardClient, error) {
		if fail {
			return nil, errors.New("连接被拒")
		}
		return f, nil
	}
	s.runOnce(ctx)
	if got := s.nextRetry.Sub(clock); got != 5*time.Minute || s.nextCheck() != 5*time.Minute {
		t.Fatalf("第一次失败后 %v 重试、%v 后检查，应为 5 分钟", got, s.nextCheck())
	}
	p := s.InitPhase(ctx)
	if p.State != PhasePartial || p.RetryAt == "" || !strings.Contains(p.Detail, "10:05 自动重试") {
		t.Fatalf("清单要写几点重试（北京时间）：%+v", p)
	}
	clock = clock.Add(5 * time.Minute)
	s.runOnce(ctx)
	if got := s.nextRetry.Sub(clock); got != 10*time.Minute {
		t.Fatalf("第二次失败后 %v 重试，应为 10 分钟", got)
	}
	fail = false
	clock = clock.Add(10 * time.Minute)
	s.runOnce(ctx)
	if p := s.Progress(ctx); !p.Ready || p.LastError != "" || p.RetryAt != "" || s.nextCheck() != s.checkEvery {
		t.Fatalf("取到后恢复每天一次：%+v", p)
	}
}
