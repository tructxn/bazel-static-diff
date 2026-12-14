package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestImpacted(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"MODULE.bazel":     `ext = use_extension("//tools:ext.bzl", "ext")`,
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
	ws, err := scan(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		changed []string
		want    []string
	}{
		{[]string{"lib/A.java"}, []string{"//app/sub:all", "//app:all", "//lib:all"}},
		{[]string{"tools/common.bzl"}, []string{"//app/sub:all", "//app:all", "//lib:all", "//tools:all"}},
		{[]string{"tools/ext.bzl"}, []string{"//..."}},
		{[]string{"MODULE.bazel"}, []string{"//..."}},
		{[]string{"other/d/x.txt"}, []string{"//other:all"}},
		{[]string{"README.md"}, []string{"//:all"}},
		{[]string{"app/sub/BUILD"}, []string{"//app/sub:all"}},
		{nil, []string{}},
	} {
		if got := ws.impacted(tc.changed); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("impacted(%v) = %v, want %v", tc.changed, got, tc.want)
		}
	}
}
