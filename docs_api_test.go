package quota_test

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// docs/reference/api.md is made from the comments of the contract by this test, which also fails when the page is stale. To make it
// again: UPDATE_DOCS=1 go test -run TestAPIPage .

const apiIntro = `<!-- Made from proto/quota/v1alpha1/quota.proto. Do not edit: run UPDATE_DOCS=1 go test -run TestAPIPage . -->

# The calls and their fields

The five calls of quota's API, ` + "`quota.v1alpha1.QuotaService`" + `, and the fields of each request and answer.

**State: released**, as version ` + "`v1alpha1`" + `: it may change in any release, and the [changelog](../../CHANGELOG.md) says when it does.

A program calls it over HTTPS with [Connect](https://connectrpc.com/). A Go program uses the [Go client](go-client.md) and does not
call it directly. What the answers mean is on [Answers and refusals](answers.md). The source is
[quota.proto](../../proto/quota/v1alpha1/quota.proto).
`

var (
	protoOpen  = regexp.MustCompile(`^(service|enum|message) (\w+) \{(\})?$`)
	protoRPC   = regexp.MustCompile(`^rpc (\w+)\((\w+)\) returns \((\w+)\);\s*//\s*(.+)$`)
	protoValue = regexp.MustCompile(`^(\w+)\s*=\s*\d+;\s*//\s*(.+)$`)
	protoField = regexp.MustCompile(`^(repeated )?([\w.]+) (\w+)\s*=\s*\d+;\s*(?://\s*(.+))?$`)
)

func cell(s string) string {
	return strings.NewReplacer("|", `\|`, "<", "&lt;").Replace(s)
}

// apiPage reads the contract line by line. A line that it does not know fails, so that nothing is left out in silence.
func apiPage(proto string) (string, error) {
	var calls, types strings.Builder
	var comment []string
	kind, started := "", false
	for i, raw := range strings.Split(proto, "\n") {
		line := strings.TrimSpace(raw)
		// The head of the file, up to its imports, is not for the page.
		if !started {
			started = strings.HasPrefix(line, "import ")
			continue
		}
		switch {
		case line == "":
			comment = nil
		case strings.HasPrefix(line, "//"):
			comment = append(comment, strings.TrimSpace(strings.TrimPrefix(line, "//")))
		case strings.HasPrefix(line, "import "):
		case line == "}":
			kind = ""
		case protoOpen.MatchString(line):
			m := protoOpen.FindStringSubmatch(line)
			kind = m[1]
			about := strings.Join(comment, " ")
			comment = nil
			if kind == "service" {
				fmt.Fprintf(&calls, "\n## The five calls\n\n%s\n\n| Call | Request | Answer | What it does |\n|---|---|---|---|\n", about)
				continue
			}
			fmt.Fprintf(&types, "\n### %s\n\n%s\n", m[2], about)
			switch {
			case m[3] != "":
				types.WriteString("\nNo fields.\n")
				kind = ""
			case kind == "enum":
				types.WriteString("\n| Value | Meaning |\n|---|---|\n")
			default:
				types.WriteString("\n| Field | Type | Meaning |\n|---|---|---|\n")
			}
		case kind == "service" && protoRPC.MatchString(line):
			m := protoRPC.FindStringSubmatch(line)
			fmt.Fprintf(&calls, "| `%s` | [%s](#%s) | [%s](#%s) | %s |\n",
				m[1], m[2], strings.ToLower(m[2]), m[3], strings.ToLower(m[3]), cell(m[4]))
		case kind == "enum" && protoValue.MatchString(line):
			m := protoValue.FindStringSubmatch(line)
			fmt.Fprintf(&types, "| `%s` | %s |\n", m[1], cell(m[2]))
		case kind == "message" && protoField.MatchString(line):
			m := protoField.FindStringSubmatch(line)
			name := strings.TrimPrefix(m[2], "google.protobuf.")
			if m[1] != "" {
				name = "list of " + name
			}
			fmt.Fprintf(&types, "| `%s` | %s | %s |\n", m[3], name, cell(m[4]))
		default:
			return "", fmt.Errorf("quota.proto line %d is not one that the page knows: %q", i+1, line)
		}
	}
	return apiIntro + calls.String() + "\n## Requests, answers and their values\n" + types.String(), nil
}

func TestAPIPage(t *testing.T) {
	proto, err := os.ReadFile("proto/quota/v1alpha1/quota.proto")
	if err != nil {
		t.Fatal(err)
	}
	want, err := apiPage(string(proto))
	if err != nil {
		t.Fatal(err)
	}
	const page = "docs/reference/api.md"
	if os.Getenv("UPDATE_DOCS") != "" {
		if err := os.WriteFile(page, []byte(want), 0o644); err != nil { //nolint:gosec // a page of the site
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Error("docs/reference/api.md is not what the contract makes: run UPDATE_DOCS=1 go test -run TestAPIPage .")
	}
}
