# bazel-static-diff

Maps changed files to the Bazel packages they can affect **without running Bazel**.
It parses `BUILD` and `.bzl` files with the official Starlark parser
([buildtools](https://github.com/bazel-contrib/buildtools)), so it answers in
milliseconds where `bazel query rdeps(...)` or hash-based tools need a loaded graph.

```mermaid
flowchart LR
  A[changed files] --> B{root file?<br/>MODULE.bazel, WORKSPACE, .bazelrc}
  B -- yes --> ALL["//..."]
  B -- no --> C[owning package<br/>nearest BUILD]
  A --> D[changed .bzl] --> E[reverse load graph] --> C
  E -- loaded by MODULE/WORKSPACE --> ALL
  C --> F[reverse label refs<br/>between BUILD files] --> G["//pkg:all ..."]
```

## Use it

As a Bazel module (not in the Bazel Central Registry yet):

```starlark
# MODULE.bazel
bazel_dep(name = "bazel_static_diff", version = "0.1.0")
git_override(
    module_name = "bazel_static_diff",
    remote = "https://github.com/tructxn/bazel-static-diff.git",
    commit = "<commit sha>",
)
```

```sh
targets=$(git diff --name-only origin/main... | bazel run @bazel_static_diff//:bazel-static-diff)
[ -n "$targets" ] && bazel test $targets
```

Or as a plain Go binary:

```sh
go install github.com/tructxn/bazel-static-diff@latest
git diff --name-only origin/main... | bazel-static-diff -root .
```

Output is one target pattern per line. Empty output means nothing to build.

If your Bazel C toolchain is broken (e.g. `'stdlib.h' file not found` while building
the Go stdlib on macOS), add `--@@rules_go+//go/config:pure`: the tool needs no cgo.

## Speed

bazelbuild/bazel checkout (~15k files, ~660 `BUILD`/`.bzl`), Apple M-series, end to end:

| Version | Time |
|---|---|
| regex scan + tree walk | ~330 ms |
| Starlark parser + tree walk | ~250 ms |
| + file list from `git ls-files` | ~170 ms |
| + parallel read/parse | **~90 ms** |

Parsing is ~5% of the run; the rest is file-system calls. Run the benchmark on any
checkout with `CORPUS=/path/to/repo go test -run x -bench Scan .`.

## Rules

| Change | Result |
|---|---|
| `MODULE.bazel`, `MODULE.bazel.lock`, `WORKSPACE*`, `.bazelrc`, `.bazelversion` | `//...` |
| Any file | its owning package (nearest `BUILD`/`BUILD.bazel`) |
| A `.bzl` file | every package whose `BUILD` loads it, directly or through other `.bzl` files |
| A `.bzl` loaded or used by `MODULE.bazel`/`WORKSPACE` | `//...` |
| Then | every package whose `BUILD` mentions an impacted package in a label, transitively |

## Limits

It over-approximates on purpose: an extra package costs CI time, a missed one skips a test.
Still, a static scan cannot see:

- labels built at load time (string concatenation in macros, `Label()` of computed names)
- changes inside external repositories (`@repo//...` labels are ignored)
- `glob()` reaching across a package boundary that was just added or removed
- untracked files, when the root is a git checkout (the file list comes from `git ls-files`)

Keep a full `//...` run on the main branch as the safety net.

## Develop

```sh
go test ./...        # or: bazel test //:test
```
