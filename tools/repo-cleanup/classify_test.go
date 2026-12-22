package main

import (
	"strings"
	"testing"
	"time"
)

const repo = "o/r"

var now = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func rules() Rules {
	return Rules{Repo: repo, DefaultBranch: "main", KeepBranches: []string{"screenshots/*"},
		KeepWorktrees: []string{"busy"}, Now: now, Idle: time.Hour}
}

var prs = []PR{
	{Number: 1, State: "merged", Head: "a", HeadRepo: repo, HeadSHA: "s1", Base: "main"},
	{Number: 2, State: "open", Head: "b", HeadRepo: repo, HeadSHA: "s2", Base: "stack"},
	{Number: 3, State: "closed", Head: "c", HeadRepo: repo, HeadSHA: "s3", Base: "main"},
	{Number: 4, State: "merged", Head: "stack", HeadRepo: repo, HeadSHA: "s4", Base: "main"},
	{Number: 5, State: "merged", Head: "forked", HeadRepo: "x/r", HeadSHA: "s5", Base: "main"},
	{Number: 6, State: "open", Head: "reused", HeadRepo: repo, HeadSHA: "s6", Base: "main"},
	{Number: 7, State: "merged", Head: "reused", HeadRepo: repo, HeadSHA: "s7", Base: "main"},
}

func TestClassifyRemote(t *testing.T) {
	for _, c := range []struct {
		name, tip string
		del       bool
		reason    string
	}{
		{"a", "s1", true, "已合并"},
		{"a", "zz", false, "顶端不等于"},
		{"b", "s2", false, "在途"},
		{"c", "s3", false, "关闭未合并"},
		{"stack", "s4", false, "目标分支"},
		{"forked", "s5", false, "找不到"},
		{"reused", "s7", false, "在途"},
		{"main", "s1", false, "默认分支"},
		{"screenshots/pr-1", "s1", false, "排除名单"},
		{"nobody", "s9", false, "找不到"},
	} {
		it := rules().ClassifyRemote(Branch{Name: c.name, Tip: c.tip}, prs)
		if it.Delete != c.del || !strings.Contains(it.Reason, c.reason) {
			t.Errorf("%s@%s: %+v", c.name, c.tip, it)
		}
	}
}

func TestLocalBranch(t *testing.T) {
	for _, c := range []struct {
		b   Branch
		del bool
	}{
		{Branch{Name: "other-name", Tip: "s1"}, true},
		{Branch{Name: "fresh", Tip: "m", InMain: true}, true},
		{Branch{Name: "behind", Tip: "x", InPRs: []int{1}}, true},
		{Branch{Name: "behind-open", Tip: "x", InPRs: []int{2}}, false},
		{Branch{Name: "behind-closed", Tip: "x", InPRs: []int{3}}, false},
		{Branch{Name: "unpushed", Tip: "x"}, false},
		{Branch{Name: "b", Tip: "m", InMain: true}, false},
		{Branch{Name: "copy-of-open", Tip: "s2"}, false},
		{Branch{Name: "main", Tip: "m", InMain: true}, false},
	} {
		if it := rules().localBranch(c.b, prs); it.Delete != c.del {
			t.Errorf("%s: %+v", c.b.Name, it)
		}
	}
}

func TestClassifyWorktree(t *testing.T) {
	ok := func() Worktree {
		return Worktree{Path: "/w/x", Branch: "a", Head: "s1", Known: true, Agents: []Agent{{"done"}},
			Ignored: []string{"web/node_modules/", "internal/webui/dist/assets/"}, Activity: now.Add(-2 * time.Hour)}
	}
	good := &Item{Delete: true, Reason: "r", PR: 1}
	if it := rules().ClassifyWorktree(ok(), good); !it.Delete || it.PR != 1 {
		t.Fatalf("应可收: %+v", it)
	}
	for name, f := range map[string]func(*Worktree){
		"main":     func(w *Worktree) { w.Main = true },
		"excluded": func(w *Worktree) { w.Path = `C:\w\Busy` },
		"dirty":    func(w *Worktree) { w.Dirty = 1 },
		"ignored":  func(w *Worktree) { w.Ignored = append(w.Ignored, "data/") },
		"locked":   func(w *Worktree) { w.Locked = true },
		"unknown":  func(w *Worktree) { w.Known = false },
		"terminal": func(w *Worktree) { w.Live = 1 },
		"working":  func(w *Worktree) { w.Agents = append(w.Agents, Agent{"working"}) },
		"recent":   func(w *Worktree) { w.Activity = now.Add(-time.Minute) },
		"detached": func(w *Worktree) { w.Branch = "" },
	} {
		w := ok()
		f(&w)
		if it := rules().ClassifyWorktree(w, good); it.Delete || it.Reason == "" {
			t.Errorf("%s: 不该收 %+v", name, it)
		}
	}
	if it := rules().ClassifyWorktree(ok(), &Item{Reason: "PR 在途"}); it.Delete {
		t.Errorf("分支要保留时不该收: %+v", it)
	}
}

func TestPlanKeepsBranchOfKeptWorktree(t *testing.T) {
	local := []Branch{{Name: "a", Tip: "s1"}, {Name: "d", Tip: "m", InMain: true}}
	wts := []Worktree{{Path: "/w/busy", Branch: "a", Head: "s1", Known: true, Activity: now.Add(-9 * time.Hour)}}
	got := map[string]bool{}
	for _, it := range rules().Plan(nil, local, wts, prs) {
		got[it.Kind+":"+it.Name] = it.Delete
	}
	if got["local-branch:a"] || got["worktree:/w/busy"] || !got["local-branch:d"] {
		t.Errorf("%v", got)
	}
}

func TestApproved(t *testing.T) {
	mk := func(n, sha string, del bool) Item {
		return Item{Kind: "remote-branch", Name: n, SHA: sha, Delete: del}
	}
	run, skip := Approved(
		[]Item{mk("same", "1", true), mk("moved", "1", true), mk("gone", "1", true), mk("now-kept", "1", true), mk("never", "1", false)},
		[]Item{mk("same", "1", true), mk("moved", "2", true), mk("now-kept", "1", false), mk("never", "1", true), mk("new", "1", true)})
	if len(run) != 1 || run[0].Name != "same" || len(skip) != 3 {
		t.Errorf("run=%v skip=%v", run, skip)
	}
}
