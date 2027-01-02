// Package docspages_test writes the parts of the site's pages that come from the chart and from the program, and fails when a page is not
// current. To write them again:
//
//	go test ./hack/docspages -update
package docspages_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/truvity/quota/internal/service"
)

var update = flag.Bool("update", false, "write the generated parts of the pages")

const root = "../.."

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, path)) //nolint:gosec // a file of this repository
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func current(t *testing.T, path, want string) {
	t.Helper()
	if *update {
		if err := os.WriteFile(filepath.Join(root, path), []byte(want), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if read(t, path) != want {
		t.Errorf("%s is not current: run go test ./hack/docspages -update, and commit the result", path)
	}
}

// help is what `quota-service <command> -h` prints, without the program's own closing line.
func help(command string) string {
	var out, errOut bytes.Buffer
	service.Run(context.Background(), "", []string{command, "-h"}, &out, &errOut, nil)
	text, _, _ := strings.Cut(errOut.String(), "quota-service "+command+": usage:")
	return strings.TrimRight(strings.ReplaceAll(text, "\t", "        "), "\n")
}

func TestCommandsPage(t *testing.T) {
	const page = "docs/reference/commands.md"
	text := read(t, page)
	// The help of a command is the first text block of its section.
	block := regexp.MustCompile("(?s)\n## ([a-z-]+)\n(?:[^`#]|`[^`\n]+`|#[^# ])*?```text\n.*?\n```\n")
	var commands []string
	want := block.ReplaceAllStringFunc(text, func(found string) string {
		command := block.FindStringSubmatch(found)[1]
		commands = append(commands, command)
		head, _, _ := strings.Cut(found, "```text\n")
		return head + "```text\n" + help(command) + "\n```\n"
	})
	if !slices.Equal(commands, []string{"serve", "init-limits", "copy-limits"}) {
		t.Fatalf("the page has the help of %v", commands)
	}
	current(t, page, want)

	// check has no block of its own: the page says that it takes the flags of serve.
	if strings.ReplaceAll(help("check"), "quota-service check", "quota-service serve") != help("serve") {
		t.Error("check does not take the flags of serve any more: give it its own help block")
	}
	var errOut bytes.Buffer
	service.Run(context.Background(), "", nil, &errOut, &errOut, nil)
	_, list, _ := strings.Cut(strings.TrimSpace(errOut.String()), "quota-service ")
	for _, command := range strings.Split(list, "|") {
		if !strings.Contains(text, "\n## "+command+"\n") {
			t.Errorf("the page has no section for the command %q", command)
		}
	}
}

type schema struct {
	Type        any                `json:"type"`
	Enum        []string           `json:"enum"`
	Ref         string             `json:"$ref"`
	Properties  map[string]*schema `json:"properties"`
	Definitions map[string]*schema `json:"definitions"`
}

// entry is one key of values.yaml: its comment, what follows it on its line, and the lines under it.
type entry struct {
	key, inline string
	comment     []string
	raw         []string
	children    []*entry
}

var keyLine = regexp.MustCompile(`^( *)([A-Za-z0-9_]+):(.*)$`)

// parseValues reads the subset of YAML that values.yaml is written in.
func parseValues(text string) []*entry {
	top := &entry{}
	stack := []*entry{top}
	indents := []int{-2}
	var comment []string
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			comment = nil
			continue
		case strings.HasPrefix(trimmed, "#"):
			comment = append(comment, strings.TrimPrefix(strings.TrimPrefix(trimmed, "#"), " "))
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		for indent <= indents[len(indents)-1] {
			stack, indents = stack[:len(stack)-1], indents[:len(indents)-1]
		}
		parent := stack[len(stack)-1]
		parent.raw = append(parent.raw, line)
		for i := 1; i < len(stack)-1; i++ {
			stack[i].raw = append(stack[i].raw, line)
		}
		m := keyLine.FindStringSubmatch(line)
		if m == nil {
			comment = nil
			continue
		}
		e := &entry{key: m[2], inline: strings.TrimSpace(m[3]), comment: comment}
		comment = nil
		parent.children = append(parent.children, e)
		stack, indents = append(stack, e), append(indents, indent)
	}
	return top.children
}

// recordPointer is a pointer from a comment of values.yaml to a decision record; readers of the page do not get it.
var recordPointer = regexp.MustCompile(`\s*\(docs/decisions/[^)]*\)`)

// dedent takes the indent of the first line off every line.
func dedent(lines []string) string {
	indent := lines[0][:len(lines[0])-len(strings.TrimLeft(lines[0], " "))]
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = strings.TrimPrefix(line, indent)
	}
	return strings.Join(out, "\n")
}

// placeholder is a name with a part in angle brackets, which Markdown would take for a tag unless it is code.
var placeholder = regexp.MustCompile("`[^`]*`|(?:[A-Za-z0-9_-]+\\.)*<[a-z]+>(?:-[a-z]+)?")

func describe(comment []string) string {
	var b strings.Builder
	code := false
	for _, line := range comment {
		indented := strings.HasPrefix(line, "  ")
		switch {
		case indented && !code:
			b.WriteString("\n\n```yaml\n")
		case !indented && code:
			b.WriteString("\n```\n\n")
		case b.Len() > 0:
			if indented {
				b.WriteString("\n")
			} else {
				b.WriteString(" ")
			}
		}
		code = indented
		b.WriteString(line)
	}
	if code {
		b.WriteString("\n```")
	}
	text := recordPointer.ReplaceAllString(b.String(), "")
	parts := strings.Split(text, "```")
	for i := 0; i < len(parts); i += 2 { // outside the code blocks
		parts[i] = placeholder.ReplaceAllStringFunc(parts[i], func(found string) string {
			if strings.HasPrefix(found, "`") {
				return found
			}
			return "`" + found + "`"
		})
	}
	return strings.Join(parts, "```")
}

func typeName(s *schema) string {
	if len(s.Enum) > 0 {
		return "one of `" + strings.Join(s.Enum, "`, `") + "`"
	}
	switch t := s.Type.(type) {
	case []any:
		return fmt.Sprintf("%s or %s", t[0], t[1])
	case string:
		switch t {
		case "object":
			return "map"
		case "array":
			return "list"
		}
		return t
	}
	return "value"
}

func writeValues(t *testing.T, b *strings.Builder, defs map[string]*schema, path string, s *schema, entries []*entry) {
	t.Helper()
	seen := map[string]bool{}
	for _, e := range entries {
		name := path + e.key
		p := s.Properties[e.key]
		if p == nil {
			t.Errorf("values.yaml has %s, which the schema has not", name)
			continue
		}
		seen[e.key] = true
		if p.Ref != "" {
			p = defs[strings.TrimPrefix(p.Ref, "#/definitions/")]
		}
		if len(p.Properties) > 0 && len(e.children) > 0 {
			if d := describe(e.comment); d != "" {
				fmt.Fprintf(b, "## `%s`\n\n%s\n\n", name, d)
			}
			writeValues(t, b, defs, name+".", p, e.children)
			continue
		}
		fmt.Fprintf(b, "### `%s`\n\n", name)
		if e.inline == "" {
			fmt.Fprintf(b, "Type: %s. Default:\n\n```yaml\n%s\n```\n\n", typeName(p), dedent(e.raw))
		} else {
			fmt.Fprintf(b, "Type: %s. Default: `%s`.\n\n", typeName(p), e.inline)
		}
		if d := describe(e.comment); d != "" {
			fmt.Fprintf(b, "%s\n\n", d)
		}
	}
	for key := range s.Properties {
		if !seen[key] && key != "global" {
			t.Errorf("the schema has %s%s, which values.yaml has not", path, key)
		}
	}
}

func TestChartValuesPage(t *testing.T) {
	var s schema
	if err := json.Unmarshal([]byte(read(t, "charts/quota-service/values.schema.json")), &s); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("# The chart values\n\n")
	b.WriteString("Every value of the Helm chart of `quota-service`, with its type and default. The chart refuses a key that it does not know. No value holds a secret: secrets are Secrets that you make, named here. A complete example is on [the install page](../guides/install.md#3-write-valuesyaml).\n\n")
	b.WriteString("This page is generated from the chart's `values.yaml` and `values.schema.json` by `go test ./hack/docspages -update`: do not edit it by hand.\n\n")
	writeValues(t, &b, s.Definitions, "", &s, parseValues(read(t, "charts/quota-service/values.yaml")))
	page := strings.TrimRight(b.String(), "\n") + "\n"
	if strings.Contains(page, "docs/decisions") {
		t.Error("the page points to a decision record")
	}
	current(t, "docs/reference/chart-values.md", page)
}

var (
	code = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`")
	tag  = regexp.MustCompile(`<[A-Za-z!/]`)
)

// TestLinks holds the pages to the site's form (a title first, no front matter, no HTML), their links to one another, and the list of addresses that are not online yet to what the pages link.
func TestLinks(t *testing.T) {
	link := regexp.MustCompile(`\]\(([^)\s]+)\)`)
	var pages []string
	for _, dir := range []string{"docs/guides", "docs/reference"} {
		found, err := filepath.Glob(filepath.Join(root, dir, "*.md"))
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, found...)
	}
	linked := map[string]bool{}
	for _, page := range pages {
		b, err := os.ReadFile(page) //nolint:gosec // a page of this repository
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(b, []byte("# ")) {
			t.Errorf("%s does not start with its title", page)
		}
		if found := tag.Find(code.ReplaceAll(b, nil)); found != nil {
			t.Errorf("%s holds HTML: %q", page, found)
		}
		for _, m := range link.FindAllStringSubmatch(string(b), -1) {
			target, _, _ := strings.Cut(m[1], "#")
			if strings.Contains(m[1], "://") {
				linked[m[1]] = true
			} else if target != "" {
				if _, err := os.Stat(filepath.Join(filepath.Dir(page), target)); err != nil { //nolint:gosec // a link of a page of this repository
					t.Errorf("%s links %s, which is not there", page, m[1])
				}
			}
		}
	}
	for _, line := range strings.Split(read(t, "hack/links-not-yet-online.txt"), "\n") {
		if line != "" && !strings.HasPrefix(line, "#") && !linked[line] {
			t.Errorf("hack/links-not-yet-online.txt lists %s, which no page links: take the line out", line)
		}
	}
}
