package lakeview

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var goSnippet = regexp.MustCompile("(?s)```go\n(.*?)```")

// Every Go snippet in the README is built against this package, in a module
// of its own as a user's code would be, so the README cannot show code that
// does not compile.
func TestReadmeSnippetsCompile(t *testing.T) {
	checkSnippets(t, "README.md")
}

// The agent skill shows the same calls to coding agents, so its snippets are
// held to the same check.
func TestSkillSnippetsCompile(t *testing.T) {
	checkSnippets(t, "skills/lakeview-go-sdk/SKILL.md")
}

func TestSkillDoesNotRecommendRequireTimestamp(t *testing.T) {
	guide := readFile(t, "skills/lakeview-go-sdk/SKILL.md")
	if regexp.MustCompile(`\bRequireTimestamp\s*:\s*true\b`).Match(guide) {
		t.Fatal("SKILL.md recommends RequireTimestamp even though VerifyWebhook requires a timestamp by default")
	}
}

func checkSnippets(t *testing.T, file string) {
	t.Helper()
	snippets := goSnippet.FindAllStringSubmatch(string(readFile(t, file)), -1)
	if len(snippets) < 8 {
		t.Fatalf("found %d Go snippets in %s, want at least 8", len(snippets), file)
	}
	repo, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	module := t.TempDir()
	goMod := "module example.test/readme\n\ngo 1.24\n\nrequire github.com/withlakeview/lakeview-go-sdk v0.0.0\n\nreplace github.com/withlakeview/lakeview-go-sdk => " + repo + "\n"
	if err := os.WriteFile(filepath.Join(module, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, snippet := range snippets {
		source := snippet[1]
		if !strings.HasPrefix(source, "package ") {
			// A fragment becomes the body of a function that has what the
			// README's prose assumes: a context, a client and some ids.
			client, unused := "client", ""
			if strings.Contains(source, "client := ") {
				// The fragment makes the client itself, to replace the quick
				// start's. Nothing after it reads the client, which Go refuses.
				client, unused = "_", "\t_ = client\n"
			}
			source = `package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	lakeview "github.com/withlakeview/lakeview-go-sdk"
)

var (
	_ = errors.New
	_ = fmt.Sprint
	_ = io.ReadAll
	_ = log.Println
	_ = http.Handle
	_ = httptest.NewServer
	_ = os.Getenv
	_ = time.Sleep
)

func main() {}

func snippet(ctx context.Context, ` + client + ` *lakeview.Client, videoID, screeningID, liveEventID string) error {
` + source + unused + `
	return nil
}
`
		}
		dir := filepath.Join(module, fmt.Sprintf("snippet%d", i+1))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	build := exec.Command("go", "vet", "./...")
	build.Dir = module
	build.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("the snippets in %s do not build:\n%s", file, output)
	}
}

// The API token's variable has one name in every Lakeview SDK, so a user
// who moves between them sets it once.
func TestTheTokenVariableHasOneName(t *testing.T) {
	named := regexp.MustCompile(`LAKEVIEW_[A-Z_]*TOKEN[A-Z_]*`)
	found := 0
	for _, file := range []string{"README.md", "AGENTS.md", "CHANGELOG.md", "client.go"} {
		for _, name := range named.FindAllString(string(readFile(t, file)), -1) {
			found++
			if name != "LAKEVIEW_API_TOKEN" {
				t.Errorf("%s names the token's variable %s, want LAKEVIEW_API_TOKEN", file, name)
			}
		}
	}
	if found == 0 {
		t.Error("no file names the token's variable, so nothing was checked")
	}
}
