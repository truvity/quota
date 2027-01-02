package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write testdata/changelog.page.md from what the filter makes")

const root = "../.."

// closedProducts are the SHA-256 sums of the names of products that use quota, so that this list does not publish them again.
var closedProducts = []string{
	"1046cbf39f735889806e463f7ce95a010b21dc289ca63382fd924307dfb346bb",
	"18c082269e98051b8aa3f8317f3ceced15ed820d5eb9715ee1e4db9df582759b",
	"40acd868cba85f7825d8174ac3086a40be7ea668c23c50209bdcb2f3f560fb30",
	"e8d44050873dba865aa7c170ab4cce64d90839a34dcfd6cf71d14e0205443b1b",
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, name)) //nolint:gosec // a file of this repository, named by a test
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// notForReaders lists what of a text must not be on the site.
func notForReaders(text string) (found []string) {
	for _, p := range []*regexp.Regexp{
		regexp.MustCompile(`\b[Rr]ecords? \d{4}\b`),
		regexp.MustCompile(`docs/decisions/`),
		regexp.MustCompile(`\[\d{4}\]`),
		regexp.MustCompile(`(?i)\bthe owner\b`),
		regexp.MustCompile(`(?i)\bruns today\b`),
	} {
		found = append(found, p.FindAllString(text, -1)...)
	}
	// A ticket key looks like some names of standards, which are let pass.
	for _, key := range regexp.MustCompile(`\b[A-Z]{2,6}-\d+\b`).FindAllString(text, -1) {
		if name, _, _ := strings.Cut(key, "-"); !slices.Contains([]string{"SHA", "UTF", "TLS", "RFC", "ISO"}, name) {
			found = append(found, key)
		}
	}
	for _, word := range regexp.MustCompile(`[a-z0-9]+(?:-[a-z0-9]+)*`).FindAllString(strings.ToLower(text), -1) {
		for _, w := range append(strings.Split(word, "-"), word) {
			if sum := sha256.Sum256([]byte(w)); slices.Contains(closedProducts, hex.EncodeToString(sum[:])) {
				found = append(found, "the name of a product that uses quota")
			}
		}
	}
	return found
}

func TestTheChangelogPageHoldsNothingThatReadersDoNotGet(t *testing.T) {
	page, unused := changelogPage(read(t, "CHANGELOG.md"), "v0.9.0")
	if len(unused) > 0 {
		t.Errorf("rewrites that match nothing, so remove them: %q", unused)
	}
	// A failure means: add a rewrite, or word the new entry of CHANGELOG.md so that none is needed. The second is better.
	for _, f := range notForReaders(page) {
		t.Errorf("the page holds %q", f)
	}
	if strings.Contains(page, "## Unreleased") {
		t.Error("the page holds what is not released")
	}
	words := codeSpan.ReplaceAllString(page, "")
	if m := regexp.MustCompile(`(?i).{0,20}ceiling.{0,20}`).FindString(words); m != "" {
		t.Errorf("the page says ceiling: %q", m)
	}
}

// The filter on a small made-up changelog, whose page a reviewer can read.
func TestTheChangelogFilter(t *testing.T) {
	page, _ := changelogPage(read(t, "hack/sitedocs/testdata/changelog.md"), "v1.0.0")
	const want = "testdata/changelog.page.md"
	if *update {
		if err := os.WriteFile(want, []byte(page), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(want)
	if err != nil {
		t.Fatal(err)
	}
	if page != string(b) {
		t.Errorf("the page is:\n%s\nwant:\n%s", page, b)
	}
}

func TestNotForReaders(t *testing.T) {
	for _, text := range []string{
		"see record 0011", "(docs/decisions/0001-x.md)", "Decided by the Owner", "ABC-123 is done", "it runs today",
		"built in url-" + "shortener", "the Wal" + "let uses it",
	} {
		if len(notForReaders(text)) == 0 {
			t.Errorf("%q passes", text)
		}
	}
	if found := notForReaders("TLS 1.3, SHA-256, UTF-8, a limit, released and planned"); len(found) > 0 {
		t.Errorf("%q", found)
	}
}

// Without -tag the links go to the newest release of the changelog, and -out writes the file with its folder.
func TestTheNewestReleaseIsTheTag(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "made", "changelog.md")
	if err := run([]string{"-changelog", filepath.Join(root, "CHANGELOG.md"), "-out", out}, io.Discard); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out) //nolint:gosec // the file that the line above wrote
	if err != nil {
		t.Fatal(err)
	}
	newest := released.FindStringSubmatch(string(b))
	if newest == nil || !strings.Contains(string(b), repository+"/blob/"+newest[1]+"/") {
		t.Errorf("the links of the page do not go to its newest release %q", newest)
	}
}
