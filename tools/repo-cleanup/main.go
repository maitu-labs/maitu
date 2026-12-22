// repo-cleanup 清理已合并的分支和用完的工作区。
//
// 默认只列不删：把每个分支、工作区“删还是留、为什么”写进清单。
// 真删要同时给 -apply <批准过的清单> 和 -confirm-delete，并且只执行
// “批准过”和“现在重新算仍可删”的交集。规则见 README.md。
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func split(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

func run() error {
	dir := flag.String("repo", ".", "主克隆目录")
	out := flag.String("out", "", "清单输出文件（JSON，不要放进仓库）")
	keepB := flag.String("keep-branches", "screenshots/*", "保留的分支，逗号分隔，支持 * 通配（不跨 /）")
	keepW := flag.String("keep-worktrees", "", "保留的工作区目录名，逗号分隔")
	idle := flag.Duration("idle", 4*time.Hour, "最近这段时间内有活动的工作区保留")
	apply := flag.String("apply", "", "批准过的清单文件")
	confirm := flag.Bool("confirm-delete", false, "真的删除，必须和 -apply 一起用")
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("多余的参数: %v", flag.Args())
	}
	if (*apply != "") != *confirm {
		return errors.New("-apply 和 -confirm-delete 必须同时给")
	}
	if *out == "" {
		return errors.New("要用 -out 指定输出文件")
	}
	if *apply != "" && normPath(*apply) == normPath(*out) {
		return errors.New("-out 和 -apply 不能是同一个文件，清单会被覆盖")
	}
	var approved []Item
	if *apply != "" {
		b, err := os.ReadFile(*apply)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(b, &approved); err != nil {
			return err
		}
	}

	r := Rules{KeepBranches: split(*keepB), KeepWorktrees: split(*keepW), Now: time.Now(), Idle: *idle}
	fresh, err := collect(*dir, &r)
	if err != nil {
		return err
	}
	fmt.Println("仓库:", r.Repo)
	if !*confirm {
		summary(fresh)
		return writeJSON(*out, fresh)
	}
	todo, skipped := Approved(approved, fresh)
	results, late := execute(*dir, r, todo)
	skipped = append(skipped, late...)
	for _, it := range skipped {
		fmt.Printf("跳过 %s %s: %s\n", it.Kind, it.Name, it.Reason)
	}
	if err := writeJSON(*out, map[string]any{"results": results, "skipped": skipped}); err != nil {
		return err
	}
	failed := 0
	for _, x := range results {
		if x.Error != "" {
			failed++
			fmt.Printf("失败 %s %s: %s\n", x.Kind, x.Name, x.Error)
		}
	}
	fmt.Printf("执行 %d，失败 %d，跳过 %d\n", len(results), failed, len(skipped))
	if failed > 0 {
		return fmt.Errorf("%d 项失败", failed)
	}
	return nil
}

func writeJSON(name string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(name, append(b, '\n'), 0o644)
}

func summary(items []Item) {
	n := map[string]int{}
	var keys []string
	for _, it := range items {
		act := "保留"
		if it.Delete {
			act = "可删"
		}
		k := it.Kind + "\t" + act + "\t" + it.Reason
		if n[k] == 0 {
			keys = append(keys, k)
		}
		n[k]++
	}
	for _, k := range keys {
		fmt.Printf("%d\t%s\n", n[k], k)
	}
}

// cmd 运行外部命令。测试里会换成假的。
var cmd = func(name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	var stderr strings.Builder
	c.Stderr = &stderr
	b, err := c.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

func git(dir string, args ...string) (string, error) {
	return cmd("git", append([]string{"-C", dir}, args...)...)
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// parallel 用 8 个协程处理 n 项，返回遇到的错误。
func parallel(n int, f func(int) error) error {
	errs := make([]error, n)
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			errs[i] = f(i)
			<-sem
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

var slugRE = regexp.MustCompile(`github\.com[:/]([^/]+/[^/]+?)(?:\.git)?/?$`)

func collect(dir string, r *Rules) ([]Item, error) {
	url, err := git(dir, "remote", "get-url", "origin")
	if err != nil {
		return nil, err
	}
	m := slugRE.FindStringSubmatch(url)
	if m == nil {
		return nil, errors.New("origin 不是 GitHub 地址")
	}
	// 仓库转移或改名后旧地址会跳转，以接口返回的全名为准。
	info, err := cmd("gh", "api", "repos/"+m[1], "--jq", `.full_name+" "+.default_branch`)
	if err != nil {
		return nil, err
	}
	f := strings.Fields(info)
	if len(f) != 2 {
		return nil, fmt.Errorf("仓库信息不对: %q", info)
	}
	r.Repo, r.DefaultBranch = f[0], f[1]

	prs, err := pulls(r.Repo, "all")
	if err != nil {
		return nil, err
	}

	// 在临时裸仓库里取最新的远端引用和全部 PR 头提交，不动主克隆的引用。
	tmp, err := os.MkdirTemp("", "repo-cleanup-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	common, err := git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	if _, err := cmd("git", "init", "-q", "--bare", tmp); err != nil {
		return nil, err
	}
	alt := filepath.ToSlash(filepath.Join(common, "objects")) + "\n"
	if err := os.WriteFile(filepath.Join(tmp, "objects", "info", "alternates"), []byte(alt), 0o644); err != nil {
		return nil, err
	}
	if _, err := git(tmp, "fetch", "-q", "--no-tags", url, "+refs/heads/*:refs/heads/*", "+refs/pull/*/head:refs/pull/*"); err != nil {
		return nil, err
	}

	remote, err := refs(tmp)
	if err != nil {
		return nil, err
	}
	local, err := refs(dir)
	if err != nil {
		return nil, err
	}
	err = parallel(len(local), func(i int) error {
		s, err := git(tmp, "for-each-ref", "--contains", local[i].Tip, "--format=%(refname)", "refs/pull", "refs/heads/"+r.DefaultBranch)
		for _, l := range lines(s) {
			var n int
			if _, e := fmt.Sscanf(l, "refs/pull/%d", &n); e == nil {
				local[i].InPRs = append(local[i].InPRs, n)
			} else {
				local[i].InMain = true
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	wts, err := worktrees(dir)
	if err != nil {
		return nil, err
	}
	return r.Plan(remote, local, wts, prs), nil
}

// pulls 取 PR 列表，state 是 all 或 open。
func pulls(repo, state string) ([]PR, error) {
	raw, err := cmd("gh", "api", "--paginate", "repos/"+repo+"/pulls?state="+state+"&per_page=100", "--jq",
		`.[]|{Number:.number,State:(if .merged_at then "merged" else .state end),Head:.head.ref,HeadRepo:(.head.repo.full_name // ""),HeadSHA:.head.sha,Base:.base.ref}`)
	if err != nil {
		return nil, err
	}
	var prs []PR
	for _, l := range lines(raw) {
		var p PR
		if err := json.Unmarshal([]byte(l), &p); err != nil {
			return nil, err
		}
		prs = append(prs, p)
	}
	return prs, nil
}

func refs(dir string) ([]Branch, error) {
	s, err := git(dir, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads")
	if err != nil {
		return nil, err
	}
	var out []Branch
	for _, l := range lines(s) {
		sha, ref, _ := strings.Cut(l, " ")
		out = append(out, Branch{Name: strings.TrimPrefix(ref, "refs/heads/"), Tip: sha})
	}
	return out, nil
}

// listWorktrees 只读 git 的登记，不看内容和会话。
func listWorktrees(dir string) ([]Worktree, error) {
	s, err := git(dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var out []Worktree
	for _, l := range lines(s) {
		k, v, _ := strings.Cut(l, " ")
		if k == "worktree" {
			out = append(out, Worktree{Path: v, Main: len(out) == 0})
			continue
		}
		if len(out) == 0 {
			continue
		}
		w := &out[len(out)-1]
		switch k {
		case "HEAD":
			w.Head = v
		case "branch":
			w.Branch = strings.TrimPrefix(v, "refs/heads/")
		case "locked":
			w.Locked = true
		}
	}
	return out, nil
}

func worktrees(dir string) ([]Worktree, error) {
	out, err := listWorktrees(dir)
	if err != nil {
		return nil, err
	}
	ss, err := loadSessions()
	if err != nil {
		return nil, err
	}
	return out, parallel(len(out), func(i int) error {
		w := &out[i]
		ss.fill(w)
		var err error
		if w.Dirty, w.Ignored, err = contents(w.Path); err != nil {
			return fmt.Errorf("工作区 %s: %w", w.Path, err)
		}
		return nil
	})
}

// contents 返回工作区里未提交的条目数和被忽略的条目。
func contents(dir string) (dirty int, ignored []string, err error) {
	s, err := git(dir, "status", "--porcelain", "--ignored")
	for _, l := range lines(s) {
		if p, ok := strings.CutPrefix(l, "!! "); ok {
			ignored = append(ignored, p)
		} else {
			dirty++
		}
	}
	return dirty, ignored, err
}

// skipError 表示“现在不满足规则，所以没删”，和执行失败分开统计。
type skipError string

func (e skipError) Error() string { return string(e) }

// recheck 在收一个工作区之前按同样的规则重判：前面的条目可能已经跑了几分钟，
// 这期间可能有人在里面新开了会话。会话最后查，离真正收掉最近。
func recheck(dir string, r Rules, it Item) error {
	list, err := listWorktrees(dir)
	if err != nil {
		return err
	}
	for _, w := range list {
		if normPath(w.Path) != normPath(it.Name) {
			continue
		}
		if w.Head != it.SHA || w.Branch != it.Branch {
			return skipError("提交号或签出的分支变了")
		}
		if w.Dirty, w.Ignored, err = contents(w.Path); err != nil {
			return err
		}
		ss, err := loadSessions()
		if err != nil {
			return fmt.Errorf("确认不了有没有会话，不收: %w", err)
		}
		ss.fill(&w)
		r.Now = time.Now()
		// 分支和提交号都没变，所以沿用分支原来的判定，只重判工作区本身。
		if now := r.ClassifyWorktree(w, &Item{Delete: true}); !now.Delete {
			return skipError("收之前重查不满足规则：" + now.Reason)
		}
		return nil
	}
	return skipError("已经不存在")
}

// Result 是一项删除的执行结果。
type Result struct {
	Item
	Error string `json:"error,omitempty"`
}

// execute 按“工作区、本地分支、远端分支”的顺序执行，返回执行结果和临时跳过的条目。
func execute(dir string, r Rules, items []Item) (results []Result, skipped []Item) {
	held := map[string]bool{} // 没收掉的工作区签出的分支
	step := func(kind string, f func(Item) error) {
		for _, it := range items {
			if it.Kind != kind {
				continue
			}
			err := f(it)
			if err != nil && kind == "worktree" {
				held[it.Branch] = true
			}
			var skip skipError
			if errors.As(err, &skip) {
				it.Delete, it.Reason = false, string(skip)
				skipped = append(skipped, it)
				continue
			}
			res := Result{Item: it}
			if err != nil {
				res.Error = err.Error()
			}
			results = append(results, res)
		}
	}
	step("worktree", func(it Item) error {
		// orca worktree rm 不加 --force 也会主动停掉工作区里的终端和会话，
		// 不能靠它拒绝，所以必须先自己确认没有会话。
		if err := recheck(dir, r, it); err != nil {
			return err
		}
		_, err := cmd("orca", "worktree", "rm", "--worktree", "path:"+it.Name, "--json")
		return err
	})
	step("local-branch", func(it Item) error {
		if held[it.Name] {
			return skipError("签出它的工作区没有收掉")
		}
		tip, err := git(dir, "rev-parse", "--verify", "refs/heads/"+it.Name)
		if err != nil {
			return err
		}
		if tip != it.SHA {
			return skipError("顶端变了")
		}
		_, err = git(dir, "branch", "-D", "--", it.Name)
		return err
	})

	// 开始之后可能有人用这些分支开了 PR。提交号没变时 lease 兜不住，所以整体再取一次。
	var open []PR
	var openErr error
	if slices.ContainsFunc(items, func(it Item) bool { return it.Kind == "remote-branch" }) {
		open, openErr = pulls(r.Repo, "open")
	}
	step("remote-branch", func(it Item) error {
		if openErr != nil {
			return fmt.Errorf("取不到在途 PR，不删: %w", openErr)
		}
		if s := r.openPRReason(it.Name, it.SHA, open); s != "" {
			return skipError("删之前重查：" + s)
		}
		// 带提交号的 lease：远端顶端和清单不一致时由服务器端拒绝。
		_, err := git(dir, "-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential",
			"push", "--no-verify", "--force-with-lease=refs/heads/"+it.Name+":"+it.SHA, "origin", ":refs/heads/"+it.Name)
		return err
	})
	return results, skipped
}
