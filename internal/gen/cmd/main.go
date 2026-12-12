// Command gen writes zz_generated_types.go and zz_generated_operations.go
// from openapi/v1.json and names.json. Run it from the repo root with
// `go generate ./...` after the hub files change.
package main

import (
	"log"
	"os"

	"github.com/withlakeview/lakeview-go-sdk/internal/gen"
)

func main() {
	spec, err := os.ReadFile("openapi/v1.json")
	if err != nil {
		log.Fatal(err)
	}
	names, err := os.ReadFile("names.json")
	if err != nil {
		log.Fatal(err)
	}
	files, err := gen.Generate(spec, names)
	if err != nil {
		log.Fatal(err)
	}
	for name, source := range files {
		if err := os.WriteFile(name, source, 0o644); err != nil {
			log.Fatal(err)
		}
	}
}
