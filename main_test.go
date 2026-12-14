package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestImpacted(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"MODULE.bazel":     `ext = use_extension("//tools:ext.bzl", "ext")`,
		".gitignore":       "bazel-*\n",
		".bazelrc":         `build --@rules_go//go/config:race`,
		"BUILD.bazel":      ``,
		"lib/BUILD":        `load("//tools:defs.bzl", "x")` + "\n" + `java_library(name = "lib")`,
		"lib/A.java":       ``,
		"app/BUILD.bazel":  `java_binary(name = "app", deps = ["//lib"])`,
		"app/sub/BUILD":    `sh_test(name = "t", data = ["@//app:app"])`,
		"tools/BUILD":      ``,
		"tools/defs.bzl":   `load(":common.bzl", "y")`,
		"tools/common.bzl": ``,
		"tools/ext.bzl":    ``,
		"other/BUILD":      `x(deps = ["@rules_go//go:def"])`,
		"quoted/BUILD":     `load('//quoted:q.bzl', 'q')` + "\n" + `x(deps = ['//other'])`,
		"quoted/q.bzl":     ``,
		"commented/BUILD":  `# was: deps = ["//lib"]`,
		"other/d/x.txt":    ``,
		"bazel-out/BUILD":  `ignored(deps = ["//lib"])`,
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Same answers whether files come from a tree walk or from git's index.
	for _, mode := range []string{"walk", "git"} {
		if mode == "git" {
			for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
				if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
			}
		}
		ws, err := scan(root)
		if err != nil {
			t.Fatal(err)
		}
		checkImpacted(t, mode, ws)
	}
}

func checkImpacted(t *testing.T, mode string, ws *workspace) {
	for _, tc := range []struct {
		changed []string
		want    []string
	}{
		{[]string{"lib/A.java"}, []string{"//app/sub:all", "//app:all", "//lib:all"}},
		{[]string{"tools/common.bzl"}, []string{"//app/sub:all", "//app:all", "//lib:all", "//tools:all"}},
		{[]string{"tools/ext.bzl"}, []string{"//..."}},
		{[]string{"MODULE.bazel"}, []string{"//..."}},
		{[]string{"other/d/x.txt"}, []string{"//other:all", "//quoted:all"}},
		{[]string{"quoted/q.bzl"}, []string{"//quoted:all"}},
		{[]string{"README.md"}, []string{"//:all"}},
		{[]string{"app/sub/BUILD"}, []string{"//app/sub:all"}},
		{nil, []string{}},
	} {
		if got := ws.impacted(tc.changed); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: impacted(%v) = %v, want %v", mode, tc.changed, got, tc.want)
		}
	}
}
