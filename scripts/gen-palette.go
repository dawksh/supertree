//go:build ignore

// Rewrites the generated colour blocks from internal/uitheme.Palette.
// Run from the repository root: go run scripts/gen-palette.go
// With -check it writes nothing and fails when a file is out of date.
package main

import (
	"flag"
	"fmt"
	"os"
	"sort"

	"github.com/dawksh/supertree/internal/uitheme"
)

func main() {
	check := flag.Bool("check", false, "report stale files without writing")
	flag.Parse()
	blocks := uitheme.GeneratedBlocks()
	paths := make([]string, 0, len(blocks))
	for path := range blocks {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	failed := false
	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gen-palette: %v\n", err)
			failed = true
			continue
		}
		out, ok := uitheme.ApplyBlock(string(src), blocks[path])
		if !ok {
			fmt.Fprintf(os.Stderr, "gen-palette: %s needs one palette:begin and one palette:end line\n", path)
			failed = true
			continue
		}
		if out == string(src) {
			continue
		}
		if *check {
			fmt.Fprintf(os.Stderr, "gen-palette: %s is out of date; run go run scripts/gen-palette.go\n", path)
			failed = true
			continue
		}
		info, err := os.Stat(path)
		if err == nil {
			err = os.WriteFile(path, []byte(out), info.Mode().Perm())
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "gen-palette: %v\n", err)
			failed = true
			continue
		}
		fmt.Printf("updated %s\n", path)
	}
	if failed {
		os.Exit(1)
	}
}
