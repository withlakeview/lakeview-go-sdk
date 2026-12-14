// Command gen writes zz_generated_types.go and zz_generated_operations.go
// from api.json. Run it from the repo root with `go generate ./...` after the
// hub files change.
package main

import (
	"log"
	"os"

	"github.com/withlakeview/lakeview-go-sdk/internal/gen"
)

func main() {
	api, err := os.ReadFile("api.json")
	if err != nil {
		log.Fatal(err)
	}
	files, err := gen.Generate(api)
	if err != nil {
		log.Fatal(err)
	}
	for name, source := range files {
		if err := os.WriteFile(name, source, 0o644); err != nil {
			log.Fatal(err)
		}
	}
}
