package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	repoRoot   = "../.."
	modulePath = "market-thermometer/"
)

// source 是一个解析好的非测试 Go 文件；file 是相对仓库根目录、用 / 分隔的路径。
type source struct {
	file string
	ast  *ast.File
}

func (s source) pkg() string { return path.Dir(s.file) }

// imports 返回这个文件的 import 路径；仓库内的包去掉模块前缀，与目录一致。
func (s source) imports() []string {
	out := make([]string, 0, len(s.ast.Imports))
	for _, spec := range s.ast.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		out = append(out, strings.TrimPrefix(p, modulePath))
	}
	return out
}

// loadSources 直接解析目录树，不看构建标签：CGO=0 和 CGO=1、Linux 和 Windows 查到的是同一批文件。
// 只看非测试文件：测试为了造数据可以依赖更多包，不影响成品的依赖方向。
func loadSources(t *testing.T) []source {
	t.Helper()
	var out []source
	fset := token.NewFileSet()
	for _, dir := range []string{"cmd", "internal", "tools"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(repoRoot, p)
			if err != nil {
				return err
			}
			out = append(out, source{filepath.ToSlash(rel), f})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(out) == 0 {
		t.Fatal("没有找到任何 Go 文件，检查 repoRoot")
	}
	return out
}

// layerOf 返回包所在的层和命中的写法；第三方库按模块路径前缀匹配（含子包和 /v2 这样的主版本后缀）。
func layerOf(ls []layer, pkg string) (l *layer, pattern string) {
	for i := range ls {
		for _, p := range ls[i].pkgs {
			external := strings.Contains(strings.SplitN(p, "/", 2)[0], ".")
			if p == pkg || external && strings.HasPrefix(pkg, p+"/") {
				return &ls[i], p
			}
			if parent, ok := strings.CutSuffix(p, "/*"); ok && path.Dir(pkg) == parent {
				l, pattern = &ls[i], p // 继续找，精确写出的优先
			}
		}
	}
	return l, pattern
}

// checkImports 返回所有问题：没归层的包、越界的依赖、已经失效的归层条目和例外。
func checkImports(ls []layer, exc []exception, srcs []source) []string {
	problems := map[string]bool{}
	usedPattern := map[string]bool{}
	usedException := map[[2]string]bool{}
	for _, s := range srcs {
		from, pattern := layerOf(ls, s.pkg())
		if from == nil {
			problems[fmt.Sprintf("%s 没有归层：在 internal/archtest/rules_test.go 的 layers 里给它选一层（怎么选见 docs/architecture.md）", s.pkg())] = true
			continue
		}
		usedPattern[pattern] = true
		for _, imp := range s.imports() {
			to, target := layerOf(ls, imp)
			if to == nil {
				continue // 标准库、不受限制的第三方库；没归层的内部包在它自己的文件上报
			}
			internal := !strings.Contains(strings.SplitN(target, "/", 2)[0], ".")
			if internal {
				target = imp
			} else {
				usedPattern[target] = true
			}
			if slices.Contains(from.may, to.name) || internal && slices.Contains(from.may, "*") {
				continue
			}
			key := [2]string{s.file, target}
			if slices.ContainsFunc(exc, func(e exception) bool { return e.file == s.file && e.target == target }) {
				usedException[key] = true
				continue
			}
			problems[fmt.Sprintf("%s 不能依赖 %s（%s → %s）：%s", s.file, target, from.name, to.name, from.why)] = true
		}
	}
	for _, l := range ls {
		for _, p := range l.pkgs {
			if !usedPattern[p] {
				problems[fmt.Sprintf("layers 里的 %s 已经没有对应的包，请删掉这一项", p)] = true
			}
		}
	}
	seen := map[[2]string]bool{}
	for _, e := range exc {
		key := [2]string{e.file, e.target}
		switch {
		case seen[key]:
			problems[fmt.Sprintf("例外 %s → %s 重复登记", e.file, e.target)] = true
		case !usedException[key]:
			problems[fmt.Sprintf("例外 %s → %s 已经失效（依赖不存在或已不越界），请从 exceptions 删掉", e.file, e.target)] = true
		case strings.TrimSpace(e.why) == "":
			problems[fmt.Sprintf("例外 %s → %s 没有写原因", e.file, e.target)] = true
		}
		seen[key] = true
	}
	return sortedKeys(problems)
}

// sqlMethods 是 database/sql 独有的方法名，用来拦住“从存储层拿到连接后自己写 SQL”。
// 不含 Query、Exec：它们和 url.URL.Query 等重名。所以 internal/store 不要导出返回连接或事务的方法，否则这里查不全。
var sqlMethods = []string{"QueryContext", "QueryRow", "QueryRowContext", "ExecContext", "Prepare", "PrepareContext", "Begin", "BeginTx"}

// checkSQL 检查只有存储层写 SQL：其他包可以 import database/sql，但只能用 sql.ErrNoRows 判断“没有这一行”。
func checkSQL(srcs []source) []string {
	problems := map[string]bool{}
	for _, s := range srcs {
		if s.pkg() == "internal/store" {
			continue
		}
		name := ""
		for _, spec := range s.ast.Imports {
			if spec.Path.Value != `"database/sql"` {
				continue
			}
			name = "sql"
			if spec.Name != nil {
				name = spec.Name.Name
			}
			if name == "." || name == "_" {
				problems[fmt.Sprintf("%s 不能用 %q 方式 import database/sql", s.file, name)] = true
			}
		}
		ast.Inspect(s.ast, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && name != "" && id.Name == name {
				if sel.Sel.Name != "ErrNoRows" {
					problems[fmt.Sprintf("%s 用了 sql.%s：SQL 只写在 internal/store，这里只允许 sql.ErrNoRows", s.file, sel.Sel.Name)] = true
				}
				return true
			}
			if slices.Contains(sqlMethods, sel.Sel.Name) {
				problems[fmt.Sprintf("%s 调用了 .%s：SQL 只写在 internal/store，请在那里加一个方法", s.file, sel.Sel.Name)] = true
			}
			return true
		})
	}
	return sortedKeys(problems)
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestImportBoundaries(t *testing.T) {
	names := map[string]bool{"*": true}
	for _, l := range layers {
		names[l.name] = true
	}
	for _, l := range layers {
		for _, m := range l.may {
			if !names[m] {
				t.Errorf("%s 的 may 里有不存在的层 %q", l.name, m)
			}
		}
	}
	for _, p := range checkImports(layers, exceptions, loadSources(t)) {
		t.Error(p)
	}
}

func TestSQLOnlyInStore(t *testing.T) {
	for _, p := range checkSQL(loadSources(t)) {
		t.Error(p)
	}
}

// parse 把一段代码当成仓库里的某个文件，给下面的检查器自测用。
func parse(t *testing.T, file, code string) source {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, code, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	return source{file, f}
}

// 检查器自己也要测：违规、失效的例外、没归层的包都必须报出来，合法写法不能误伤。
func TestCheckImportsReportsProblems(t *testing.T) {
	ls := []layer{
		{"接口", []string{"internal/web"}, []string{"存储"}, "接口不认识厂商"},
		{"存储", []string{"internal/store"}, []string{"驱动"}, "存储在下层"},
		{"入口", []string{"cmd/mt"}, []string{"*"}, "入口"},
		{"厂商", []string{"internal/ds/*"}, nil, "厂商互不依赖"},
		{"驱动", []string{"example.com/driver"}, nil, ""},
	}
	base := []source{
		parse(t, "cmd/mt/main.go", `package main; import ("fmt"; _ "market-thermometer/internal/web"; _ "market-thermometer/internal/ds/a")`),
		parse(t, "internal/web/a.go", `package web; import _ "market-thermometer/internal/store"`),
		parse(t, "internal/store/s.go", `package store; import (_ "example.com/driver/v2"; _ "example.com/free")`),
		parse(t, "internal/ds/a/a.go", `package a`),
	}
	allowed := exception{"internal/web/b.go", "internal/ds/a", "现状"}
	violating := parse(t, "internal/web/b.go", `package web; import _ "market-thermometer/internal/ds/a"`)

	cases := []struct {
		name  string
		exc   []exception
		extra []source
		want  []string // 每条问题要包含的文字，按顺序一一对应
	}{
		{"合法", nil, nil, nil},
		{"越界", nil, []source{violating}, []string{"internal/web/b.go 不能依赖 internal/ds/a（接口 → 厂商）：接口不认识厂商"}},
		{"登记过的例外", []exception{allowed}, []source{violating}, nil},
		{"例外失效", []exception{allowed}, nil, []string{"internal/web/b.go → internal/ds/a 已经失效"}},
		{"例外只对登记的文件有效", []exception{allowed}, []source{violating, parse(t, "internal/web/c.go", `package web; import _ "market-thermometer/internal/ds/a"`)},
			[]string{"internal/web/c.go 不能依赖 internal/ds/a"}},
		{"例外没写原因", []exception{{allowed.file, allowed.target, " "}}, []source{violating}, []string{"没有写原因"}},
		{"例外重复", []exception{allowed, allowed}, []source{violating}, []string{"重复登记"}},
		{"同层互相依赖", nil, []source{parse(t, "internal/ds/b/b.go", `package b; import _ "market-thermometer/internal/ds/a"`)},
			[]string{"internal/ds/b/b.go 不能依赖 internal/ds/a（厂商 → 厂商）"}},
		{"没归层的新包", nil, []source{parse(t, "internal/newpkg/x.go", `package newpkg`)}, []string{"internal/newpkg 没有归层"}},
		{"受限的第三方库，入口也不行", nil, []source{parse(t, "cmd/mt/db.go", `package main; import _ "example.com/driver/v2"`)},
			[]string{"cmd/mt/db.go 不能依赖 example.com/driver（入口 → 驱动）"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertProblems(t, checkImports(ls, c.exc, append(slices.Clone(base), c.extra...)), c.want)
		})
	}

	t.Run("归层条目失效", func(t *testing.T) {
		gone := append(slices.Clone(ls), layer{"旧层", []string{"internal/gone"}, nil, ""})
		assertProblems(t, checkImports(gone, nil, base), []string{"internal/gone 已经没有对应的包"})
	})
}

func TestCheckSQLReportsProblems(t *testing.T) {
	cases := []struct {
		name, file, code string
		want             []string
	}{
		{"判断没有这一行", "internal/web/a.go", `package web; import "database/sql"; var _ = sql.ErrNoRows`, nil},
		{"URL 参数不算 SQL", "internal/web/a.go", `package web; import "net/url"; func f(u *url.URL) { u.Query() }`, nil},
		{"存储层不限制", "internal/store/a.go", `package store; import "database/sql"; func f(db *sql.DB) { db.QueryRow("x") }`, nil},
		{"打开数据库", "internal/job/a.go", `package job; import "database/sql"; func f() { sql.Open("x", "y") }`, []string{"用了 sql.Open"}},
		{"import 改名", "internal/job/a.go", `package job; import q "database/sql"; var _ *q.DB`, []string{"用了 sql.DB"}},
		{"点 import", "internal/job/a.go", `package job; import . "database/sql"; var _ = ErrNoRows`, []string{`不能用 "." 方式`}},
		{"没 import 也不能执行 SQL", "internal/web/a.go", `package web; func f(s store) { s.db.ExecContext(nil, "x") }`, []string{"调用了 .ExecContext"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertProblems(t, checkSQL([]source{parse(t, c.file, c.code)}), c.want)
		})
	}
}

func assertProblems(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("得到 %d 个问题，应为 %d 个：\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("第 %d 个问题是 %q，应包含 %q", i+1, got[i], want[i])
		}
	}
}
