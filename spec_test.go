package lakeview

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/withlakeview/lakeview-go-sdk/internal/gen"
)

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The generated files hold a type for every field and a method for every
// operation of the spec. Generating them again from the committed api.json,
// the hub's reading of the spec, must change nothing; when it does, a spec
// operation or field is missing here.
func TestGeneratedCodeMatchesTheSpec(t *testing.T) {
	files, err := gen.Generate(readFile(t, "api.json"))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		if !bytes.Equal(readFile(t, name), want) {
			t.Errorf("%s is out of date: run go generate ./...", name)
		}
	}
}

// namesWithoutMethod are PHP method names that have no Go method, and why.
var namesWithoutMethod = map[string]string{
	"operations.track": "PHP returns a handle object to poll later; in Go, Operations.Get reads once and Operations.Wait polls",
}

func TestEveryNameInNamesJSONIsAMethod(t *testing.T) {
	var rows []struct {
		OperationID string `json:"operation_id"`
		Resource    string
		Method      string
		Also        []string
	}
	if err := json.Unmarshal(readFile(t, "names.json"), &rows); err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
		}
	}
	if err := json.Unmarshal(readFile(t, "openapi/v1.json"), &spec); err != nil {
		t.Fatal(err)
	}
	operations := map[string]bool{}
	for _, methods := range spec.Paths {
		for _, operation := range methods {
			operations[operation.OperationID] = true
		}
	}
	if len(rows) != len(operations) {
		t.Errorf("names.json has %d rows, the spec has %d operations", len(rows), len(operations))
	}

	client := reflect.ValueOf(New("test-token"))
	for _, row := range rows {
		if !operations[row.OperationID] {
			t.Errorf("names.json names %s, which the spec does not have", row.OperationID)
		}
		for _, name := range append([]string{row.Resource + "." + row.Method}, row.Also...) {
			if namesWithoutMethod[name] != "" {
				continue
			}
			resource, method, _ := strings.Cut(name, ".")
			service := client.Elem().FieldByName(goName(resource))
			if !service.IsValid() || !service.MethodByName(goName(method)).IsValid() {
				t.Errorf("no method %s.%s for %s", goName(resource), goName(method), name)
			}
		}
	}
}

// enumWith returns the longest enum in the spec that lists value.
func enumWith(t *testing.T, value string) []string {
	t.Helper()
	var spec any
	if err := json.Unmarshal(readFile(t, "openapi/v1.json"), &spec); err != nil {
		t.Fatal(err)
	}
	var found []string
	var walk func(node any)
	walk = func(node any) {
		switch node := node.(type) {
		case map[string]any:
			if enum, ok := node["enum"].([]any); ok && len(enum) > len(found) && slices.Contains(enum, any(value)) {
				found = nil
				for _, entry := range enum {
					found = append(found, entry.(string))
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	walk(spec)
	sort.Strings(found)
	return found
}

func TestErrorKindsAreTheSpecsErrorCodes(t *testing.T) {
	var kinds []string
	for kind := range kindCategories {
		kinds = append(kinds, string(kind))
	}
	sort.Strings(kinds)
	if want := enumWith(t, "validation_failed"); !slices.Equal(kinds, want) {
		t.Errorf("error kinds = %v\nspec codes = %v", kinds, want)
	}
}

func TestWebhookEventsAreTheSpecsEvents(t *testing.T) {
	var want []string
	for _, event := range enumWith(t, EventVideoCreated) {
		if !strings.Contains(event, "*") {
			want = append(want, event)
		}
	}
	got := slices.Clone(WebhookEvents)
	sort.Strings(got)
	if !slices.Equal(got, want) {
		t.Errorf("WebhookEvents = %v\nspec events = %v", got, want)
	}
}

// goName spells a names.json name the Go way: names.json fixes the words,
// each language its capitals.
func goName(name string) string {
	var b strings.Builder
	for _, word := range gen.Words(name) {
		if upper, ok := gen.Initialisms[strings.ToLower(word)]; ok {
			b.WriteString(upper)
		} else {
			b.WriteString(strings.ToUpper(word[:1]) + word[1:])
		}
	}
	return b.String()
}

// Go writes an initialism in one case: APITokens, HLSLinks, CreateFromURL.
// Every exported name of the package, generated or written by hand, is read
// from the source and checked word by word.
func TestExportedNamesSpellInitialismsTheGoWay(t *testing.T) {
	packages, err := parser.ParseDir(token.NewFileSet(), ".", func(info fs.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, file := range packages["lakeview"].Files {
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.FuncDecl:
				names[node.Name.Name] = true
			case *ast.TypeSpec:
				names[node.Name.Name] = true
			case *ast.ValueSpec:
				for _, name := range node.Names {
					names[name.Name] = true
				}
			case *ast.Field:
				for _, name := range node.Names {
					names[name.Name] = true
				}
			}
			return true
		})
	}
	if !names["APITokensService"] || !names["CreateFromURL"] || !names["HLSLinks"] || len(names) < 500 {
		t.Fatalf("the source was not read as expected: %d names", len(names))
	}
	for name := range names {
		if !ast.IsExported(name) {
			continue
		}
		for _, word := range gen.Words(name) {
			if upper, ok := gen.Initialisms[strings.ToLower(word)]; ok && word != upper {
				t.Errorf("%s spells %q as %q", name, upper, word)
			}
		}
	}
}

// stringConstants returns the value of every string constant of the package.
func stringConstants(t *testing.T) map[string]bool {
	t.Helper()
	packages, err := parser.ParseDir(token.NewFileSet(), ".", func(info fs.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]bool{}
	for _, file := range packages["lakeview"].Files {
		for _, declaration := range file.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				for _, value := range spec.(*ast.ValueSpec).Values {
					if literal, ok := value.(*ast.BasicLit); ok && literal.Kind == token.STRING {
						values[strings.Trim(literal.Value, `"`)] = true
					}
				}
			}
		}
	}
	return values
}

// walkSpec calls visit for every object of the spec with the key that holds it.
func walkSpec(t *testing.T, visit func(key string, node map[string]any)) {
	t.Helper()
	var spec any
	if err := json.Unmarshal(readFile(t, "openapi/v1.json"), &spec); err != nil {
		t.Fatal(err)
	}
	var walk func(key string, node any)
	walk = func(key string, node any) {
		switch node := node.(type) {
		case map[string]any:
			visit(key, node)
			for name, child := range node {
				walk(name, child)
			}
		case []any:
			for _, child := range node {
				walk(key, child)
			}
		}
	}
	walk("", spec)
}

// A caller compares a status with a constant, not with a word typed by hand.
// So every closed set of words in the spec has a constant for each word.
func TestEveryClosedSetOfWordsInTheSpecHasConstants(t *testing.T) {
	constants := stringConstants(t)
	sets := 0
	walkSpec(t, func(key string, node map[string]any) {
		listed, _ := node["enum"].([]any)
		var words []string
		for _, entry := range listed {
			// A set can also allow null, which is no word.
			if word, ok := entry.(string); ok {
				words = append(words, word)
			}
		}
		// One word is no choice, and a language is a code the caller already
		// has, not a word to compare with.
		if len(words) < 2 || key == "language" {
			return
		}
		sets++
		for _, word := range words {
			// A subscription can also name a whole group of events, such as video.*.
			if !strings.Contains(word, "*") && !constants[word] {
				t.Errorf("the spec's set %v under %q has no constant for %q", words, key, word)
			}
		}
	})
	if sets < 40 || !constants["ready"] {
		t.Fatalf("the spec was not read as expected: %d sets of words", sets)
	}
}

// numbersThatStay are the ids the spec writes as numbers that stay numbers
// in Go, and why no call needs them as the string every other id is.
var numbersThatStay = map[string]string{
	"team_id": "no call takes a Team's id",
	"id":      "the id of who made a record, which no call takes, and of a transcript segment, which is read and sent back as the same number",
}

// An id read from one answer goes into the next call as it is, so every id a
// call can take is a string in Go. A new numeric id in the spec fails here
// until it is decided.
func TestEveryNumericIDInTheSpecIsDecided(t *testing.T) {
	found := map[string]bool{}
	numeric := func(schema map[string]any) bool {
		switch kind := schema["type"].(type) {
		case string:
			return kind == "integer"
		case []any:
			return slices.Contains(kind, any("integer"))
		}
		return false
	}
	walkSpec(t, func(key string, node map[string]any) {
		if key == "properties" {
			for name, schema := range node {
				if schema, ok := schema.(map[string]any); ok && (name == "id" || strings.HasSuffix(name, "_id")) && numeric(schema) {
					found[name] = true
				}
			}
		}
		if name, _ := node["name"].(string); strings.HasSuffix(name, "_id") {
			if schema, ok := node["schema"].(map[string]any); ok && numeric(schema) {
				found[name] = true
			}
		}
	})
	for name := range found {
		if !gen.NumericIDs[name] && numbersThatStay[name] == "" {
			t.Errorf("the spec writes the id %q as a number: add it to gen.NumericIDs, or to numbersThatStay with the reason", name)
		}
	}
	for name := range gen.NumericIDs {
		if !found[name] {
			t.Errorf("gen.NumericIDs names %q, which the spec no longer writes as a number", name)
		}
	}
}
