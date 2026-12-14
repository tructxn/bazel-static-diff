// Command bazel-static-diff maps changed files to the Bazel packages they can
// affect, by reading BUILD and .bzl files as text. It never runs Bazel, so it
// answers in milliseconds where `bazel query rdeps` needs a loaded graph.
//
// It over-approximates on purpose: a missed package means a skipped test, an
// extra package only costs CI time.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// Root files that change what every package means: any change retests all.
var unbounded = map[string]bool{
	"MODULE.bazel": true, "MODULE.bazel.lock": true,
	"WORKSPACE": true, "WORKSPACE.bazel": true, "WORKSPACE.bzlmod": true,
	".bazelrc": true, ".bazelversion": true,
}

type workspace struct {
	pkgs    map[string]bool            // package dirs, "" is the root package
	rdeps   map[string]map[string]bool // package -> packages that reference it
	loaders map[string]map[string]bool // .bzl path -> files that load it
}

func isBuild(name string) bool { return name == "BUILD" || name == "BUILD.bazel" }

func scan(root string) (*workspace, error) {
	ws := &workspace{pkgs: map[string]bool{}, rdeps: map[string]map[string]bool{}, loaders: map[string]map[string]bool{}}
	all, err := listFiles(root)
	if err != nil {
		return nil, err
	}
	var files []string // BUILD, .bzl and root files to parse
	for _, rel := range all {
		switch name := path.Base(rel); {
		case isBuild(name):
			ws.pkgs[dir(rel)] = true
			files = append(files, rel)
		case strings.HasSuffix(name, ".bzl"), rel == name && (name == "MODULE.bazel" || strings.HasPrefix(name, "WORKSPACE")):
			files = append(files, rel)
		}
	}
	// Reading dominates the run (open() per file), so read and parse in parallel.
	asts, errs := make([]*build.File, len(files)), make([]error, len(files))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4*runtime.NumCPU())
	for i, f := range files {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			src, err := os.ReadFile(filepath.Join(root, f))
			if err == nil {
				asts[i], err = build.Parse(f, src)
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	for i, f := range files {
		ast := asts[i]
		pkg, isBuildFile := ws.owner(f), isBuild(path.Base(f))
		loads := func(label string) {
			if bzl, ok := resolve(label, pkg); ok {
				add(ws.loaders, bzl, f)
			}
		}
		build.Walk(ast, func(x build.Expr, _ []build.Expr) {
			switch x := x.(type) {
			case *build.LoadStmt:
				loads(x.Module.Value)
			case *build.CallExpr: // use_extension("//pkg:ext.bzl", ...) in MODULE.bazel
				if id, ok := x.X.(*build.Ident); ok && id.Name == "use_extension" && len(x.List) > 0 {
					if s, ok := x.List[0].(*build.StringExpr); ok {
						loads(s.Value)
					}
				}
			case *build.StringExpr: // any string literal holding a main-repo label
				if dep, ok := labelPkg(x.Value); isBuildFile && ok && dep != pkg && ws.pkgs[dep] {
					add(ws.rdeps, dep, pkg)
				}
			}
		})
	}
	return ws, nil
}

// listFiles returns every workspace-relative file path. It asks git first:
// reading the index beats walking the tree (~40 ms vs ~130 ms on bazelbuild/bazel)
// and already skips ignored output trees. Untracked files are not listed.
func listFiles(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--recurse-submodules").Output()
	if err == nil {
		if len(out) == 0 {
			return nil, nil
		}
		return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
	}
	var files []string // not a git checkout: walk the tree
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := relPath(root, p)
		if d.IsDir() && rel != "" && (d.Name() == ".git" || strings.HasPrefix(rel, "bazel-")) {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			files = append(files, rel)
		}
		return nil
	})
	return files, err
}

// owner returns the package that owns a workspace-relative file, walking up to
// the nearest directory with a BUILD file ("" when only the root is left).
func (ws *workspace) owner(file string) string {
	for d := dir(file); ; d = dir(d) {
		if ws.pkgs[d] || d == "" {
			return d
		}
	}
}

// dir is path.Dir with "" for the workspace root.
func dir(p string) string {
	if d := path.Dir(p); d != "." {
		return d
	}
	return ""
}

// resolve turns a main-repo label into a workspace-relative file path.
// External labels (@repo//...) are not ours to track.
func resolve(label, pkg string) (string, bool) {
	label = strings.TrimLeft(label, "@")
	switch {
	case strings.HasPrefix(label, "//"):
		p, name, ok := strings.Cut(label[2:], ":")
		if !ok {
			return "", false
		}
		return path.Join(p, name), true
	case strings.HasPrefix(label, ":"):
		return path.Join(pkg, label[1:]), true
	}
	return "", false
}

// labelPkg returns the package of a main-repo label: "//a/b:t", "@//a/b", "@@//a/b".
func labelPkg(label string) (string, bool) {
	label = strings.TrimLeft(label, "@")
	if !strings.HasPrefix(label, "//") {
		return "", false
	}
	p, _, _ := strings.Cut(label[2:], ":")
	return p, true
}

func add(m map[string]map[string]bool, k, v string) {
	if m[k] == nil {
		m[k] = map[string]bool{}
	}
	m[k][v] = true
}

func relPath(root, p string) string {
	rel, _ := filepath.Rel(root, p)
	if rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// impacted returns the target patterns to rebuild for the changed files.
func (ws *workspace) impacted(changed []string) []string {
	pkgs := map[string]bool{}
	var bzls []string
	for _, f := range changed {
		f = path.Clean(filepath.ToSlash(f))
		if unbounded[f] {
			return []string{"//..."}
		}
		if strings.HasSuffix(f, ".bzl") {
			bzls = append(bzls, f)
		}
		pkgs[ws.owner(f)] = true
	}
	// A changed .bzl reaches every BUILD file that loads it, directly or not.
	seen := map[string]bool{}
	for len(bzls) > 0 {
		b := bzls[len(bzls)-1]
		bzls = bzls[:len(bzls)-1]
		if seen[b] {
			continue
		}
		seen[b] = true
		for f := range ws.loaders[b] {
			switch {
			case unbounded[f]:
				return []string{"//..."}
			case isBuild(path.Base(f)):
				pkgs[dir(f)] = true
			default:
				bzls = append(bzls, f)
			}
		}
	}
	// Then every package that references an impacted one, transitively.
	queue := make([]string, 0, len(pkgs))
	for p := range pkgs {
		queue = append(queue, p)
	}
	for len(queue) > 0 {
		p := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for r := range ws.rdeps[p] {
			if !pkgs[r] {
				pkgs[r] = true
				queue = append(queue, r)
			}
		}
	}
	out := make([]string, 0, len(pkgs))
	for p := range pkgs {
		if ws.pkgs[p] {
			out = append(out, "//"+p+":all")
		}
	}
	sort.Strings(out)
	return out
}

func readLines(r io.Reader) ([]string, error) {
	var lines []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			lines = append(lines, l)
		}
	}
	return lines, sc.Err()
}

func main() {
	root := flag.String("root", ".", "workspace root (the directory holding MODULE.bazel)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: git diff --name-only origin/main... | bazel-static-diff [-root DIR]")
		flag.PrintDefaults()
	}
	flag.Parse()
	// Under `bazel run`, the caller's directory is in BUILD_WORKING_DIRECTORY.
	if wd := os.Getenv("BUILD_WORKING_DIRECTORY"); wd != "" && !filepath.IsAbs(*root) {
		*root = filepath.Join(wd, *root)
	}
	changed, err := readLines(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read stdin:", err)
		os.Exit(1)
	}
	ws, err := scan(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "scan:", err)
		os.Exit(1)
	}
	for _, p := range ws.impacted(changed) {
		fmt.Println(p)
	}
}
