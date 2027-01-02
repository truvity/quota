package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	examplesTest = "postgrescontract/service/site_examples_test.go"
	outputs      = "postgrescontract/service/testdata/site/"
)

// region is the lines of a file between "site:begin name" and "site:end name", without their common indent.
func region(t *testing.T, file, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?ms)^[\t ]*// site:begin ` + name + `\n(.*?)^[\t ]*// site:end ` + name + `\n`).FindStringSubmatch(read(t, file))
	if m == nil {
		t.Fatalf("%s has no region %s", file, name)
	}
	lines := strings.Split(strings.Trim(m[1], "\n"), "\n")
	indent := -1
	for _, line := range lines {
		if line != "" {
			if n := len(line) - len(strings.TrimLeft(line, "\t")); indent < 0 || n < indent {
				indent = n
			}
		}
	}
	for i, line := range lines {
		if line != "" {
			lines[i] = line[indent:]
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// A page shows code that runs, or at least compiles, and output that quota gave: each block is the text of its source.
func TestThePagesShowTheirSources(t *testing.T) {
	code := func(file, name string) string { return "```go\n" + region(t, file, name) + "```\n" }
	output := func(name string) string { return "```text\n" + read(t, outputs+name+".txt") + "```\n" }
	blocks := map[string][]string{
		"docs/index.md": {code("client/site_front_test.go", "front")},
		"docs/examples/admitted.md": {
			code(examplesTest, "admitted"), output("admitted"), code(examplesTest, "common"), code(examplesTest, "set-limit"),
		},
		"docs/examples/limit-reached.md": {code(examplesTest, "limit-reached"), output("limit-reached")},
		"docs/examples/same-id-twice.md": {code(examplesTest, "same-id-twice"), output("same-id-twice")},
		"docs/guides/connect.md":         {code("client/example_test.go", "connect")},
		"docs/guides/set-a-limit.md":     {code(examplesTest, "set-limit")},
	}
	for page, want := range blocks {
		text := read(t, page)
		for _, block := range want {
			if !strings.Contains(text, block) {
				t.Errorf("%s does not hold this block of its source:\n%s", page, block)
			}
		}
		for _, f := range notForReaders(text) {
			t.Errorf("%s holds %q", page, f)
		}
	}
}

// The links of not-online-yet.txt are let pass by the site's link check. One that no page uses any more has to leave the list.
func TestNotOnlineYetIsUsed(t *testing.T) {
	var pages strings.Builder
	err := filepath.WalkDir(filepath.Join(root, "docs"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // a page of this repository
		pages.Write(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, link := range strings.Split(read(t, "hack/sitedocs/not-online-yet.txt"), "\n") {
		if link != "" && !strings.HasPrefix(link, "#") && !strings.Contains(pages.String(), "("+link+")") {
			t.Errorf("no page links to %s: take it off the list", link)
		}
	}
}
