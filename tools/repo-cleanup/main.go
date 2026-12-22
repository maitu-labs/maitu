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
	if !*confirm {
		summary(fresh)
		return writeJSON(*out, fresh)
	}
	todo, skipped := Approved(approved, fresh)
	for _, it := range skipped {
		fmt.Printf("跳过 %s %s: %s\n", it.Kind, it.Name, it.Reason)
	}
	results := execute(*dir, todo)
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

func cmd(name string, args ...string) (string, error) {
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

	raw, err := cmd("gh", "api", "--paginate", "repos/"+r.Repo+"/pulls?state=all&per_page=100", "--jq",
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

func normPath(p string) string {
	return strings.ToLower(filepath.ToSlash(filepath.Clean(p)))
}

func worktrees(dir string) ([]Worktree, error) {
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

	raw, err := cmd("orca", "worktree", "ps", "--limit", "1000", "--json")
	if err != nil {
		return nil, err
	}
	var ps struct {
		Result struct {
			Worktrees []struct {
				Path              string
				LiveTerminalCount int
				Unverifiable      int   `json:"unverifiableTerminalCount"`
				LastActivityAt    int64 `json:"lastActivityAt"`
				Agents            []struct {
					State     string
					UpdatedAt int64
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(raw), &ps); err != nil {
		return nil, fmt.Errorf("orca worktree ps: %w", err)
	}
	return out, parallel(len(out), func(i int) error {
		w := &out[i]
		for _, o := range ps.Result.Worktrees {
			if normPath(o.Path) != normPath(w.Path) {
				continue
			}
			w.Known = true
			w.Live += o.LiveTerminalCount + o.Unverifiable
			last := o.LastActivityAt
			for _, a := range o.Agents {
				w.Agents = append(w.Agents, Agent{a.State})
				last = max(last, a.UpdatedAt)
			}
			if t := time.UnixMilli(last); t.After(w.Activity) {
				w.Activity = t
			}
		}
		var err error
		w.Dirty, w.Ignored, err = contents(w.Path)
		return err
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

// recheck 在收工作区之前再看一眼：前面的条目可能已经跑了几分钟。
func recheck(it Item) error {
	head, err := git(it.Name, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	dirty, ignored, err := contents(it.Name)
	if err != nil {
		return err
	}
	if head != it.SHA || dirty > 0 {
		return errors.New("提交号变了或有未提交的内容，不收")
	}
	for _, p := range ignored {
		if !regenerable(p) {
			return errors.New("有被忽略的文件，不收: " + p)
		}
	}
	return nil
}

// Result 是一项删除的执行结果。
type Result struct {
	Item
	Error string `json:"error,omitempty"`
}

// execute 按“工作区、本地分支、远端分支”的顺序执行。工作区没收掉时，
// git 会拒绝删它签出的分支，所以不需要额外判断。
func execute(dir string, items []Item) []Result {
	var out []Result
	step := func(kind string, f func(Item) error) {
		for _, it := range items {
			if it.Kind != kind {
				continue
			}
			res := Result{Item: it}
			if err := f(it); err != nil {
				res.Error = err.Error()
			}
			out = append(out, res)
		}
	}
	step("worktree", func(it Item) error {
		if err := recheck(it); err != nil {
			return err
		}
		// 不加 --force：有未提交内容或确认不了会话已退出时让 Orca 拒绝。
		_, err := cmd("orca", "worktree", "rm", "--worktree", "path:"+it.Name, "--json")
		return err
	})
	step("local-branch", func(it Item) error {
		tip, err := git(dir, "rev-parse", "--verify", "refs/heads/"+it.Name)
		if err != nil {
			return err
		}
		if tip != it.SHA {
			return errors.New("顶端变了，不删")
		}
		_, err = git(dir, "branch", "-D", "--", it.Name)
		return err
	})
	step("remote-branch", func(it Item) error {
		// 带提交号的 lease：远端顶端和清单不一致时由服务器端拒绝。
		_, err := git(dir, "-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential",
			"push", "--no-verify", "--force-with-lease=refs/heads/"+it.Name+":"+it.SHA, "origin", ":refs/heads/"+it.Name)
		return err
	})
	return out
}
