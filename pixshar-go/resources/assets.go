package resources

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"html"
	"html/template"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"

	"go.laravel.com/web"
)

type viteChunk struct {
	File    string   `json:"file"`
	CSS     []string `json:"css"`
	Imports []string `json:"imports"`
}

var manifestOnce sync.Once
var manifest map[string]viteChunk
var manifestErr error
var manifestHash string

func viteManifest() (map[string]viteChunk, error) {
	manifestOnce.Do(func() {
		var data []byte
		data, manifestErr = fs.ReadFile(Public, "build/manifest.json")
		if manifestErr == nil {
			manifestErr = json.Unmarshal(data, &manifest)
			if manifestErr == nil {
				hash := fnv.New64a()
				_, _ = hash.Write(data)
				manifestHash = fmt.Sprintf("%016x", hash.Sum64())
			}
		}
	})
	return manifest, manifestErr
}

func ViteVersion(*web.Request) string {
	_, _ = viteManifest()
	return manifestHash
}

func ViteTags(entries ...string) (template.HTML, error) {
	chunks, err := viteManifest()
	if err != nil {
		return "", fmt.Errorf("load embedded frontend manifest: %w", err)
	}
	visited := map[string]bool{}
	var styles, preloads, scripts []string
	appendUnique := func(list *[]string, name string) {
		if name == "" {
			return
		}
		for _, existing := range *list {
			if existing == name {
				return
			}
		}
		*list = append(*list, name)
	}
	var collect func(string)
	collect = func(key string) {
		if visited[key] {
			return
		}
		visited[key] = true
		chunk := chunks[key]
		for _, dependency := range chunk.Imports {
			collect(dependency)
			appendUnique(&preloads, chunks[dependency].File)
		}
		for _, stylesheet := range chunk.CSS {
			appendUnique(&styles, stylesheet)
		}
	}
	for _, entry := range entries {
		chunk, ok := chunks[entry]
		if !ok {
			return "", fmt.Errorf("frontend entry %q is missing", entry)
		}
		collect(entry)
		appendUnique(&scripts, chunk.File)
	}
	var tags []string
	for _, file := range styles {
		tags = append(tags, `<link rel="stylesheet" href="/build/`+html.EscapeString(file)+`">`)
	}
	for _, file := range preloads {
		if !contains(scripts, file) {
			tags = append(tags, `<link rel="modulepreload" href="/build/`+html.EscapeString(file)+`">`)
		}
	}
	for _, file := range scripts {
		tags = append(tags, `<script type="module" src="/build/`+html.EscapeString(file)+`"></script>`)
	}
	return template.HTML(strings.Join(tags, "\n")), nil
}

func contains(files []string, name string) bool {
	for _, file := range files {
		if file == name {
			return true
		}
	}
	return false
}

func Asset(r *web.Request) *web.Response {
	name := r.PathValue("path")
	if !fs.ValidPath(name) || !strings.HasPrefix(name, "assets/") {
		return web.Abort(http.StatusNotFound)
	}
	return serveAsset("build/" + name)
}

func Favicon(*web.Request) *web.Response { return serveAsset("favicon.ico") }

func serveAsset(name string) *web.Response {
	data, err := fs.ReadFile(Public, name)
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}
	header := http.Header{}
	header.Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
	if strings.HasPrefix(name, "build/assets/") {
		header.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	return &web.Response{Status: http.StatusOK, Header: header, Body: data}
}
