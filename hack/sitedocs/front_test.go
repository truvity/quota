package main

import (
	"regexp"
	"strings"
	"testing"
)

const (
	front       = "site/src/pages/index.astro"
	frontSource = "client/site_front_test.go"
)

// The code on the site's front page is the text of a file that compiles: the marked lines of client/site_front_test.go.
func TestTheFrontPageShowsItsSource(t *testing.T) {
	m := regexp.MustCompile("(?s)\nconst example = `([^`]*)`;\n").FindStringSubmatch(read(t, front))
	if m == nil {
		t.Fatalf("%s holds no constant example", front)
	}
	// A backslash or ${ would mean something else in the page's string than in Go.
	if strings.Contains(m[1], `\`) || strings.Contains(m[1], "${") {
		t.Errorf("%s: the example holds a backslash or ${, which the page's string changes", front)
	}
	if want := strings.TrimRight(region(t, frontSource, "front"), "\n"); m[1] != want {
		t.Errorf("%s does not show the marked lines of %s; the constant example has to be:\n%s", front, frontSource, want)
	}
}

// The front page and its drawing hold nothing that readers do not get.
func TestTheFrontPageIsForReaders(t *testing.T) {
	for _, file := range []string{front, "site/src/components/TwoSides.astro"} {
		for _, f := range notForReaders(read(t, file)) {
			t.Errorf("%s holds %q", file, f)
		}
	}
}
