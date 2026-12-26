package resources

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"

	"go.laravel.com/web"
)

func TestApprovedStandaloneFrontendServesEmbeddedEntries(t *testing.T) {
	data, err := fs.ReadFile(Public, "build/manifest.json")
	if err != nil {
		t.Fatal("build the frontend before testing:", err)
	}
	hash := fnv.New64a()
	_, _ = hash.Write(data)
	if got, want := ViteVersion(nil), fmt.Sprintf("%016x", hash.Sum64()); got != want {
		t.Fatalf("embedded asset version = %q, want %q", got, want)
	}
	var entries map[string]struct {
		File string `json:"file"`
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"resources/js/app.tsx", "resources/js/pages/Login.tsx", "resources/js/pages/Gallery.tsx"} {
		t.Run(entry, func(t *testing.T) {
			file := entries[entry].File
			if file == "" {
				t.Fatalf("frontend entry %q is missing", entry)
			}
			tags, err := ViteTags(entry)
			if err != nil || !strings.Contains(string(tags), `src="/build/`+file+`"`) {
				t.Fatalf("frontend entry tag = %q, error %v", tags, err)
			}
			request := httptest.NewRequest("GET", "/build/"+file, nil)
			request.SetPathValue("path", file)
			response := Asset(web.NewRequest(request))
			if response.Status != 200 || len(response.Body) == 0 || !strings.Contains(response.Header.Get("Content-Type"), "javascript") {
				t.Fatalf("embedded entry response = %d, type %q, bytes %d", response.Status, response.Header.Get("Content-Type"), len(response.Body))
			}
		})
	}
}
