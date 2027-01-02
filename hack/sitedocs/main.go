// Command sitedocs makes the pages of the documentation site that are not written by hand. Today that is one: the changelog.
//
//	go run ./hack/sitedocs -out dist/changelog.md
//
// The site's build runs it; nobody edits the page. CHANGELOG.md stays as it is.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const repository = "https://github.com/truvity/quota"

// A rewrite mends what no general rule can. Every one of them has to match: a test fails on one that matches nothing, so the
// table does not rot. The patterns name no product.
type rewrite struct {
	pattern *regexp.Regexp
	with    string
}

var rewrites = []rewrite{
	{regexp.MustCompile(`, decided in \[\d{4}\]\([^)]*\)`), ""},
	{regexp.MustCompile(`; see \[decisions/\d{4}\]\([^)]*\)`), ""},
	{regexp.MustCompile(`\(design only: \[\d{4}\]\([^)]*\)\)`), "(design only)"},
	{regexp.MustCompile(`\(\[\d{4}\]\(docs/decisions/[^)]*\), which also records the owner's decisions of (\S+): `), "(decided on $1: "},
	{regexp.MustCompile(`Decided by the owner on (\d{4}-\d\d-\d\d): `), "Decided on $1: "},
	{regexp.MustCompile(`The decision records \d{4} to \d{4} and `), "The decision records and "},
	{regexp.MustCompile(` Step 2 was built afterwards, in [^\n]*`), ""},
}

var (
	// recordLinks is a pair of brackets that holds links to decision records and nothing else.
	recordLinks = regexp.MustCompile(`[ \t]*\((?:\[(?:record )?\d{4}\]\(docs/decisions/[^)]*\)(?:, amended)?(?:; )?)+\)`)
	// relativeLink is the target of a link that stays inside the repository.
	relativeLink = regexp.MustCompile(`\]\(([^)#:\s]+)(#[^)\s]*)?\)`)
	unreleased   = regexp.MustCompile(`(?ms)^## Unreleased\n.*?(^## |\z)`)
	codeSpan     = regexp.MustCompile("`[^`\n]*`")
	released     = regexp.MustCompile(`(?m)^## (v\d+\.\d+\.\d+)\b`)
	ceiling      = regexp.MustCompile(`\b([Cc])eiling(s?)\b`)
)

// changelogPage makes the site's page from CHANGELOG.md. Links to files go to them at tag. It returns, with the page, the
// patterns of the rewrites that matched nothing.
func changelogPage(source, tag string) (page string, unused []string) {
	// What is not released is not on the site.
	page = unreleased.ReplaceAllString(source, "${1}")
	for _, r := range rewrites {
		if !r.pattern.MatchString(page) {
			unused = append(unused, r.pattern.String())
			continue
		}
		page = r.pattern.ReplaceAllString(page, r.with)
	}
	page = recordLinks.ReplaceAllString(page, "")
	page = relativeLink.ReplaceAllStringFunc(page, func(link string) string {
		m := relativeLink.FindStringSubmatch(link)
		return "](" + repository + "/blob/" + tag + "/" + path.Clean(m[1]) + m[2] + ")"
	})
	return limitNotCeiling(page), unused
}

// limitNotCeiling writes "limit" for "ceiling" in the text, and leaves the names in code as they are.
func limitNotCeiling(page string) string {
	word := func(s string) string {
		return ceiling.ReplaceAllStringFunc(s, func(w string) string {
			m := ceiling.FindStringSubmatch(w)
			if m[1] == "C" {
				return "Limit" + m[2]
			}
			return "limit" + m[2]
		})
	}
	var out strings.Builder
	last := 0
	for _, span := range codeSpan.FindAllStringIndex(page, -1) {
		out.WriteString(word(page[last:span[0]]))
		out.WriteString(page[span[0]:span[1]])
		last = span[1]
	}
	out.WriteString(word(page[last:]))
	return out.String()
}

func run(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("sitedocs", flag.ContinueOnError)
	source := flags.String("changelog", "CHANGELOG.md", "the changelog")
	tag := flags.String("tag", "", "the release that links to files go to; the newest of the changelog when empty")
	file := flags.String("out", "", "the file to write; standard output when empty")
	if err := flags.Parse(args); err != nil {
		return err
	}
	b, err := os.ReadFile(*source)
	if err != nil {
		return err
	}
	if *tag == "" {
		newest := released.FindStringSubmatch(string(b))
		if newest == nil {
			return errors.New("the changelog has no heading of a release: give -tag")
		}
		*tag = newest[1]
	}
	page, unused := changelogPage(string(b), *tag)
	if len(unused) > 0 {
		return fmt.Errorf("rewrites that match nothing: %q", unused)
	}
	if *file == "" {
		_, err = io.WriteString(out, page)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*file), 0o750); err != nil {
		return err
	}
	return os.WriteFile(*file, []byte(page), 0o600) //nolint:gosec // the file that the caller of the build names
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "sitedocs:", err)
		os.Exit(1)
	}
}
