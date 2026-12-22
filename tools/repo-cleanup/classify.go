package main

import (
	"path"
	"sort"
	"strings"
	"time"
)

// PR 是判定需要的 PR 信息。HeadRepo 为空表示来源仓库已删除。
type PR struct {
	Number   int
	State    string // open / merged / closed
	Head     string
	HeadRepo string
	HeadSHA  string
	Base     string
}

// Branch 是一个本地或远端分支。
type Branch struct {
	Name string
	Tip  string
	// InMain 表示顶端提交已包含在远端默认分支里（没有新提交）。
	InMain bool
	// InPRs 是头提交包含这个顶端提交的 PR 编号，只对本地分支计算。
	InPRs []int
}

// Agent 是工作区里的一个会话。
type Agent struct{ State string }

// Worktree 是一个工作区的现状。
type Worktree struct {
	Path     string
	Branch   string // 游离 HEAD 时为空
	Head     string
	Main     bool
	Dirty    int
	Ignored  []string // 被 .gitignore 忽略的条目
	Locked   bool
	Known    bool // 工作区管理器里有登记
	Live     int  // 活着的或无法确认的终端数
	Agents   []Agent
	Activity time.Time
	Unsure   string // 非空表示终端、会话或活动时间读不到
}

// Item 是清单里的一行。Delete 为 false 时 Reason 写明为什么保留。
type Item struct {
	Kind   string `json:"kind"` // remote-branch / local-branch / worktree
	Name   string `json:"name"`
	Branch string `json:"branch,omitempty"`
	SHA    string `json:"sha"`
	PR     int    `json:"pr,omitempty"`
	Delete bool   `json:"delete"`
	Reason string `json:"reason"`
}

// Rules 是判定的输入参数。
type Rules struct {
	Repo          string // owner/name
	DefaultBranch string
	KeepBranches  []string // path.Match 通配
	KeepWorktrees []string // 目录名
	Now           time.Time
	Idle          time.Duration // 最近这段时间内有活动的工作区保留
}

func (r Rules) keepBranch(name string) bool {
	for _, p := range r.KeepBranches {
		if ok, _ := path.Match(p, name); ok || p == name {
			return true
		}
	}
	return false
}

// openPRReason 返回分支和在途 PR 的关系；没有关系时返回空串。
func (r Rules) openPRReason(name, tip string, prs []PR) string {
	for _, p := range prs {
		if p.State != "open" {
			continue
		}
		switch {
		case p.HeadRepo == r.Repo && p.Head == name:
			return "PR 在途"
		case p.Base == name:
			return "是在途 PR 的目标分支"
		case p.HeadSHA == tip:
			return "顶端是在途 PR 的头提交"
		}
	}
	return ""
}

// into 在 PR 合进的不是默认分支时写明目标分支，提醒看清单的人。
func (r Rules) into(p PR) string {
	if p.Base == r.DefaultBranch {
		return ""
	}
	return "（合进 " + p.Base + "，不是默认分支）"
}

// ClassifyRemote 判定远端分支：只有“同名 PR 已合并且顶端等于 PR 头提交”才可删。
func (r Rules) ClassifyRemote(b Branch, prs []PR) Item {
	it := Item{Kind: "remote-branch", Name: b.Name, SHA: b.Tip}
	if b.Name == r.DefaultBranch {
		it.Reason = "默认分支"
		return it
	}
	if r.keepBranch(b.Name) {
		it.Reason = "在排除名单里"
		return it
	}
	if s := r.openPRReason(b.Name, b.Tip, prs); s != "" {
		it.Reason = s
		return it
	}
	found, merged := false, false
	for _, p := range prs {
		if p.Head != b.Name || p.HeadRepo != r.Repo {
			continue
		}
		found = true
		if p.State == "merged" {
			merged = true
			if p.HeadSHA == b.Tip {
				it.PR, it.Delete, it.Reason = p.Number, true, "PR 已合并，顶端等于 PR 头提交"+r.into(p)
				return it
			}
		}
	}
	switch {
	case merged:
		it.Reason = "PR 已合并，但顶端不等于 PR 头提交"
	case found:
		it.Reason = "PR 关闭未合并"
	default:
		it.Reason = "找不到同名 PR"
	}
	return it
}

// localBranch 只看分支本身，不看它是否被工作区签出。
func (r Rules) localBranch(b Branch, prs []PR) Item {
	it := Item{Kind: "local-branch", Name: b.Name, SHA: b.Tip}
	if b.Name == r.DefaultBranch {
		it.Reason = "默认分支"
		return it
	}
	if r.keepBranch(b.Name) {
		it.Reason = "在排除名单里"
		return it
	}
	if s := r.openPRReason(b.Name, b.Tip, prs); s != "" {
		it.Reason = s
		return it
	}
	byNum := map[int]PR{}
	for _, p := range prs {
		byNum[p.Number] = p
		if p.State == "merged" && p.HeadSHA == b.Tip {
			it.PR, it.Delete, it.Reason = p.Number, true, "顶端是已合并 PR 的头提交"+r.into(p)
			return it
		}
	}
	if b.InMain {
		it.Delete, it.Reason = true, "相对默认分支没有新提交"
		return it
	}
	other := false
	for _, n := range b.InPRs {
		if byNum[n].State == "merged" {
			it.PR, it.Delete, it.Reason = n, true, "顶端已包含在已合并 PR 的头提交里"+r.into(byNum[n])
			return it
		}
		other = true
	}
	if other {
		it.Reason = "顶端只包含在未合并的 PR 里"
	} else {
		it.Reason = "有没推送到任何 PR 的提交"
	}
	return it
}

// regenerable 是可以重新生成的忽略文件，不算“有内容”。
func regenerable(p string) bool {
	for _, x := range []string{"web/node_modules/", "web/tsconfig.tsbuildinfo", "internal/webui/dist/"} {
		if p == x || (strings.HasSuffix(x, "/") && strings.HasPrefix(p, x)) {
			return true
		}
	}
	return false
}

// ClassifyWorktree 判定工作区。branch 是它签出的分支的判定结果。
func (r Rules) ClassifyWorktree(w Worktree, branch *Item) Item {
	it := Item{Kind: "worktree", Name: w.Path, Branch: w.Branch, SHA: w.Head}
	base := path.Base(strings.ReplaceAll(w.Path, `\`, "/"))
	var why []string
	add := func(bad bool, s string) {
		if bad {
			why = append(why, s)
		}
	}
	add(w.Main, "主克隆")
	for _, k := range r.KeepWorktrees {
		add(strings.EqualFold(k, base), "在排除名单里")
	}
	add(w.Dirty > 0, "有未提交的内容")
	for _, p := range w.Ignored {
		if !regenerable(p) {
			add(true, "有被忽略的文件 "+p)
			break
		}
	}
	add(w.Locked, "已锁定")
	add(!w.Known, "Orca 里没有登记")
	add(w.Unsure != "", "无法确认有没有会话（"+w.Unsure+"）")
	add(w.Live > 0, "有活着或无法确认的终端")
	for _, a := range w.Agents {
		if a.State != "done" {
			add(true, "有没结束的会话（"+a.State+"）")
			break
		}
	}
	add(r.Idle > 0 && r.Now.Sub(w.Activity) < r.Idle, "最近有活动")
	switch {
	case w.Branch == "" || branch == nil:
		add(true, "没有签出分支")
	case !branch.Delete:
		add(true, "分支保留："+branch.Reason)
	}
	if len(why) > 0 {
		it.Reason = strings.Join(why, "；")
		return it
	}
	it.PR, it.Delete, it.Reason = branch.PR, true, "干净、没有活动会话；分支"+branch.Reason
	return it
}

// Plan 汇总全部判定。签出在保留工作区里的本地分支一并保留。
func (r Rules) Plan(remote, local []Branch, wts []Worktree, prs []PR) []Item {
	var out []Item
	for _, b := range remote {
		out = append(out, r.ClassifyRemote(b, prs))
	}
	branches := map[string]*Item{}
	var order []string
	for _, b := range local {
		it := r.localBranch(b, prs)
		branches[b.Name] = &it
		order = append(order, b.Name)
	}
	held := map[string]string{}
	for _, w := range wts {
		it := r.ClassifyWorktree(w, branches[w.Branch])
		if !it.Delete && w.Branch != "" {
			held[w.Branch] = path.Base(strings.ReplaceAll(w.Path, `\`, "/"))
		}
		out = append(out, it)
	}
	for _, n := range order {
		it := *branches[n]
		if h, ok := held[n]; ok && it.Delete {
			it.Delete, it.Reason = false, "签出在保留的工作区 "+h
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Approved 取“批准过的清单”和“现在重新算出的清单”的交集：
// 名字、提交号都没变，并且现在仍然判定为可删的才执行。
func Approved(approved, fresh []Item) (run, skipped []Item) {
	now := map[string]Item{}
	for _, it := range fresh {
		now[it.Kind+"\x00"+it.Name] = it
	}
	for _, a := range approved {
		if !a.Delete {
			continue
		}
		f, ok := now[a.Kind+"\x00"+a.Name]
		switch {
		case !ok:
			a.Reason = "已经不存在"
		case f.SHA != a.SHA || f.Branch != a.Branch:
			a.Reason = "批准之后变了"
		case !f.Delete:
			a.Reason = "现在不满足规则：" + f.Reason
		default:
			run = append(run, f)
			continue
		}
		a.Delete = false
		skipped = append(skipped, a)
	}
	return run, skipped
}
