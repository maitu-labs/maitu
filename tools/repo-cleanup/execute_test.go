package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeCmd 用固定输出替换外部命令，并记下调用过的命令。
type fakeCmd struct {
	ps     []string // 依次返回，用完后重复最后一个
	open   string
	openE  error
	status string
	head   string
	calls  []string
}

func (f *fakeCmd) run(name string, args ...string) (string, error) {
	c := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, c)
	switch {
	case strings.HasPrefix(c, "orca worktree ps"):
		s := f.ps[0]
		if len(f.ps) > 1 {
			f.ps = f.ps[1:]
		}
		if s == "" {
			return "", errors.New("orca 不可用")
		}
		return s, nil
	case strings.HasPrefix(c, "orca worktree rm"):
		return "{}", nil
	case strings.HasPrefix(c, "gh api") && strings.Contains(c, "state=open"):
		return f.open, f.openE
	case strings.Contains(c, "worktree list"):
		return "worktree /m\nHEAD m\nbranch refs/heads/main\n\nworktree /w/x\nHEAD " + f.head + "\nbranch refs/heads/a\n\nworktree /w/y\nHEAD s1\nbranch refs/heads/y", nil
	case strings.Contains(c, " status "):
		return f.status, nil
	case strings.Contains(c, "rev-parse"):
		return "s1", nil
	case strings.Contains(c, "branch -D"), strings.Contains(c, " push "):
		return "", nil
	}
	return "", fmt.Errorf("没预料到的命令: %s", c)
}

func (f *fakeCmd) called(sub string) int {
	n := 0
	for _, c := range f.calls {
		if strings.Contains(c, sub) {
			n++
		}
	}
	return n
}

func install(t *testing.T, f *fakeCmd) {
	old := cmd
	cmd = f.run
	t.Cleanup(func() { cmd = old })
}

// psJSON 生成 Orca 输出。edit 可以改 /w/x 这一条的字段。
func psJSON(edit func(w map[string]any)) string {
	old := time.Now().Add(-9 * time.Hour).UnixMilli()
	row := func(p string) map[string]any {
		return map[string]any{"path": p, "liveTerminalCount": 0, "unverifiableTerminalCount": 0, "lastActivityAt": old,
			"agents": []any{map[string]any{"state": "done", "updatedAt": old}}}
	}
	x := row("/w/x")
	if edit != nil {
		edit(x)
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "result": map[string]any{"truncated": false, "worktrees": []any{x, row("/w/y")}}})
	return string(b)
}

var wtItems = []Item{
	{Kind: "worktree", Name: "/w/x", Branch: "a", SHA: "s1", Delete: true},
	{Kind: "local-branch", Name: "a", SHA: "s1", Delete: true},
}

func TestExecuteRemovesIdleWorktree(t *testing.T) {
	f := &fakeCmd{ps: []string{psJSON(nil)}, head: "s1", status: "!! web/node_modules/"}
	install(t, f)
	res, skip := execute("/m", rules(), wtItems)
	if len(res) != 2 || len(skip) != 0 || res[0].Error != "" || res[1].Error != "" || f.called("orca worktree rm") != 1 {
		t.Fatalf("res=%+v skip=%+v calls=%v", res, skip, f.calls)
	}
	if f.called("--force") != 0 || f.called("state=open") != 0 {
		t.Errorf("不该有的调用: %v", f.calls)
	}
}

// 收之前重查不满足规则时，不能调用 orca worktree rm，签出的分支也要留着。
func TestExecuteRechecksWorktree(t *testing.T) {
	recent := time.Now().UnixMilli()
	for name, c := range map[string]struct {
		edit   func(map[string]any)
		head   string
		status string
		reason string
	}{
		"新开了会话":  {edit: func(w map[string]any) { w["agents"] = []any{map[string]any{"state": "working", "updatedAt": 1}} }, reason: "没结束的会话"},
		"有终端":    {edit: func(w map[string]any) { w["liveTerminalCount"] = 1 }, reason: "终端"},
		"终端确认不了": {edit: func(w map[string]any) { w["unverifiableTerminalCount"] = 1 }, reason: "终端"},
		"刚有活动":   {edit: func(w map[string]any) { w["lastActivityAt"] = recent }, reason: "最近有活动"},
		"会话刚结束":  {edit: func(w map[string]any) { w["agents"] = []any{map[string]any{"state": "done", "updatedAt": recent}} }, reason: "最近有活动"},
		"缺终端数":   {edit: func(w map[string]any) { delete(w, "liveTerminalCount") }, reason: "无法确认"},
		"登记没了":   {edit: func(w map[string]any) { w["path"] = "/w/z" }, reason: "没有登记"},
		"提交号变了":  {head: "s2", reason: "变了"},
		"有新改动":   {status: "?? note.md", reason: "未提交"},
	} {
		t.Run(name, func(t *testing.T) {
			if c.head == "" {
				c.head = "s1"
			}
			f := &fakeCmd{ps: []string{psJSON(c.edit)}, head: c.head, status: c.status}
			install(t, f)
			res, skip := execute("/m", rules(), wtItems)
			if len(res) != 0 || len(skip) != 2 || !strings.Contains(skip[0].Reason, c.reason) || skip[0].Delete {
				t.Errorf("res=%+v skip=%+v", res, skip)
			}
			if f.called("worktree rm")+f.called("branch -D") != 0 {
				t.Errorf("不该删: %v", f.calls)
			}
		})
	}
}

// 每个工作区都要单独重查：第一个没有会话，轮到第二个时有了。
func TestExecuteRechecksEachWorktree(t *testing.T) {
	busyY := psJSON(func(w map[string]any) { w["path"] = "/w/y"; w["liveTerminalCount"] = 1 })
	f := &fakeCmd{ps: []string{psJSON(nil), busyY}, head: "s1"}
	install(t, f)
	res, skip := execute("/m", rules(), []Item{wtItems[0], {Kind: "worktree", Name: "/w/y", Branch: "y", SHA: "s1", Delete: true}})
	if len(res) != 1 || res[0].Name != "/w/x" || len(skip) != 1 || skip[0].Name != "/w/y" || f.called("worktree rm") != 1 || f.called("worktree ps") != 2 {
		t.Errorf("res=%+v skip=%+v calls=%v", res, skip, f.calls)
	}
}

func TestExecuteKeepsWorktreeWhenOrcaFails(t *testing.T) {
	for _, ps := range []string{"", "{}", `{"ok":false,"result":{"worktrees":[]}}`, "不是 JSON"} {
		f := &fakeCmd{ps: []string{ps}, head: "s1"}
		install(t, f)
		res, _ := execute("/m", rules(), wtItems)
		if len(res) != 1 || res[0].Error == "" || f.called("worktree rm")+f.called("branch -D") != 0 {
			t.Errorf("%q: res=%+v calls=%v", ps, res, f.calls)
		}
	}
}

func TestExecuteRefetchesOpenPRs(t *testing.T) {
	var items []Item
	for _, n := range []string{"free", "head", "base"} {
		items = append(items, Item{Kind: "remote-branch", Name: n, SHA: "sha-" + n, Delete: true})
	}
	open := `{"Number":9,"State":"open","Head":"head","HeadRepo":"o/r","HeadSHA":"zz","Base":"main"}
{"Number":10,"State":"open","Head":"new","HeadRepo":"o/r","HeadSHA":"yy","Base":"base"}`
	f := &fakeCmd{open: open}
	install(t, f)
	res, skip := execute("/m", rules(), items)
	if len(res) != 1 || res[0].Name != "free" || res[0].Error != "" || len(skip) != 2 {
		t.Fatalf("res=%+v skip=%+v", res, skip)
	}
	if f.called("state=open") != 1 || f.called(" push ") != 1 || f.called("--force-with-lease=refs/heads/free:sha-free") != 1 {
		t.Errorf("calls=%v", f.calls)
	}
	first := func(sub string) int {
		return slices.IndexFunc(f.calls, func(c string) bool { return strings.Contains(c, sub) })
	}
	if first("state=open") > first(" push ") {
		t.Errorf("要先取在途 PR 再删: %v", f.calls)
	}

	f = &fakeCmd{openE: errors.New("网络不通")}
	install(t, f)
	res, _ = execute("/m", rules(), items)
	if len(res) != 3 || res[0].Error == "" || f.called(" push ") != 0 {
		t.Errorf("取不到在途 PR 时不该删: res=%+v calls=%v", res, f.calls)
	}
}

// 缺字段、为 null 都要记成无法确认，工作区保留。
func TestParseSessionsMissingFields(t *testing.T) {
	good := &Item{Delete: true}
	judge := func(raw string) Item {
		ss, err := parseSessions(raw)
		if err != nil {
			t.Fatal(err)
		}
		w := Worktree{Path: "/w/x", Branch: "a", Head: "s1"}
		ss.fill(&w)
		r := rules()
		r.Now = time.Now()
		return r.ClassifyWorktree(w, good)
	}
	if it := judge(psJSON(nil)); !it.Delete {
		t.Fatalf("字段齐全时应可收: %+v", it)
	}
	set := func(k string, v any) func(map[string]any) { return func(w map[string]any) { w[k] = v } }
	del := func(k string) func(map[string]any) { return func(w map[string]any) { delete(w, k) } }
	for name, raw := range map[string]string{
		"缺终端数":      psJSON(del("liveTerminalCount")),
		"终端数为 null": psJSON(set("liveTerminalCount", nil)),
		"缺无法确认的终端数": psJSON(del("unverifiableTerminalCount")),
		"缺会话":       psJSON(del("agents")),
		"会话为 null":  psJSON(set("agents", nil)),
		"缺活动时间":     psJSON(del("lastActivityAt")),
		"会话缺状态":     psJSON(set("agents", []any{map[string]any{"updatedAt": 1}})),
		"会话缺更新时间":   psJSON(set("agents", []any{map[string]any{"state": "done"}})),
		"清单被截断":     strings.Replace(psJSON(nil), `"truncated":false`, `"truncated":true`, 1),
		"不知道有没有截断":  strings.Replace(psJSON(nil), `"truncated":false`, `"other":1`, 1),
		"别的登记读不到目录": strings.Replace(psJSON(nil), `"path":"/w/y"`, `"dir":"/w/y"`, 1),
	} {
		if it := judge(raw); it.Delete || !strings.Contains(it.Reason, "无法确认") {
			t.Errorf("%s: %+v", name, it)
		}
	}
}

// 同一个目录有多条登记时，任何一条有终端都算有。
func TestParseSessionsMergesSamePath(t *testing.T) {
	raw := strings.Replace(psJSON(func(w map[string]any) { w["liveTerminalCount"] = 1 }), `"/w/y"`, `"/w/x"`, 1)
	ss, err := parseSessions(raw)
	if err != nil || len(ss) != 1 || ss["/w/x"].live != 1 || len(ss["/w/x"].agents) != 2 {
		t.Errorf("%+v %v", ss, err)
	}
}
