package pixshar

import (
	"encoding/json"
	"fmt"
	"go.laravel.com/web"
	"io"
	"strings"
)

type jsonFields struct {
	data   Object
	issues []Object
}

func readJSONFields(r *web.Request) (jsonFields, *web.Response) {
	f := jsonFields{data: Object{}}
	if !r.IsJSON() {
		return f, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil {
		return f, web.Text("Malformed JSON in request body").WithStatus(400)
	}
	if len(raw) > 65536 {
		return f, web.Text("Request body too large").WithStatus(413)
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return f, web.Text("Malformed JSON in request body").WithStatus(400)
	}
	object, ok := value.(map[string]any)
	if !ok {
		f.addType("", value, true, "object")
		return f, f.response()
	}
	f.data = object
	return f, nil
}

func (f *jsonFields) addType(name string, value any, present bool, kind string) {
	received := "undefined"
	if present {
		switch value.(type) {
		case nil:
			received = "null"
		case string:
			received = "string"
		case float64:
			received = "number"
		case bool:
			received = "boolean"
		case []any:
			received = "array"
		case map[string]any:
			received = "object"
		}
	}
	path := []string{}
	if name != "" {
		path = append(path, name)
	}
	message := "Required"
	if present {
		message = fmt.Sprintf("Expected %s, received %s", kind, received)
	}
	f.issues = append(f.issues, Object{"code": "invalid_type", "expected": kind, "received": received, "path": path, "message": message})
}

func (f *jsonFields) text(name string, min, max int, optional bool) string {
	value, present := f.data[name]
	if optional && !present {
		return ""
	}
	s, ok := value.(string)
	if !ok {
		f.addType(name, value, present, "string")
		return ""
	}
	size := textLength(s)
	if size < min {
		f.issues = append(f.issues, Object{"code": "too_small", "minimum": min, "type": "string", "inclusive": true, "exact": false,
			"message": fmt.Sprintf("String must contain at least %d character(s)", min), "path": []string{name}})
	}
	if size > max {
		f.issues = append(f.issues, Object{"code": "too_big", "maximum": max, "type": "string", "inclusive": true, "exact": false,
			"message": fmt.Sprintf("String must contain at most %d character(s)", max), "path": []string{name}})
	}
	return s
}

func (f *jsonFields) trimmedText(name string, min, max int) string {
	if value, ok := f.data[name].(string); ok {
		f.data[name] = strings.TrimSpace(value)
	}
	return f.text(name, min, max, false)
}

func (f *jsonFields) response() *web.Response {
	if len(f.issues) == 0 {
		return nil
	}
	return jsonResponse(Object{"success": false, "error": Object{"issues": f.issues, "name": "ZodError"}}).WithStatus(400)
}

func ValidateRawRequest(r *web.Request) *web.Response {
	if r.Method != "POST" || !r.IsJSON() || !r.Is("api/events", "api/gallery/*/unlock") {
		return nil
	}
	raw, err := r.PeekBody(65537)
	if err != nil {
		return web.Text("Malformed JSON in request body").WithStatus(400)
	}
	if len(raw) > 65536 {
		return web.Text("Request body too large").WithStatus(413)
	}
	if !json.Valid(raw) {
		return web.Text("Malformed JSON in request body").WithStatus(400)
	}
	return nil
}
