package appconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// substituteParams replaces ${name} references in raw JSON source with the
// supplied parameter values. Values are inserted verbatim, so callers must
// provide text that is valid JSON for the position where the reference
// appears. Substitution is not recursive. Use $${name} for a literal
// ${name}; one leading dollar sign is removed.
func substituteParams(source, filename string, params map[string]string) (string, error) {
	if !strings.Contains(source, "${") {
		return source, nil
	}

	var b strings.Builder
	b.Grow(len(source))

	rest := source
	for {
		start := strings.Index(rest, "${")
		if start < 0 {
			b.WriteString(rest)
			return b.String(), nil
		}
		if start > 0 && rest[start-1] == '$' {
			b.WriteString(rest[:start-1])
			b.WriteString("${")
			rest = rest[start+len("${"):]
			end := strings.IndexByte(rest, '}')
			if end < 0 {
				return "", fmt.Errorf("%s: malformed substitution: unterminated escaped ${ reference", filename)
			}
			b.WriteString(rest[:end+1])
			rest = rest[end+1:]
			continue
		}
		b.WriteString(rest[:start])

		rest = rest[start+len("${"):]
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			return "", fmt.Errorf("%s: malformed substitution: unterminated ${ reference", filename)
		}

		name := rest[:end]
		if !validParamName(name) {
			return "", fmt.Errorf("%s: malformed substitution parameter %q", filename, name)
		}
		value, ok := params[name]
		if !ok {
			return "", fmt.Errorf("%s: substitution parameter %q is not defined", filename, name)
		}
		b.WriteString(value)
		rest = rest[end+1:]
	}
}

// validParamName reports whether name is a usable ${name} parameter name.
func validParamName(name string) bool {
	if name == "" {
		return false
	}
	return !strings.ContainsAny(name, "${} \t\r\n")
}

// decodeObject decodes JSON text into an object at the document root.
// It preserves number literals via json.Number, rejects non-object roots,
// and rejects trailing data after the first value.
func decodeObject(source []byte, filename string) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(source))
	dec.UseNumber()

	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("%s: decode JSON: %w", filename, err)
	}

	obj, ok := root.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: root value must be a JSON object, got %s", filename, jsonKind(root))
	}

	var extra any
	switch err := dec.Decode(&extra); {
	case err == io.EOF:
		return obj, nil
	case err == nil:
		return nil, fmt.Errorf("%s: trailing JSON value after root object", filename)
	default:
		return nil, fmt.Errorf("%s: trailing data after root object: %w", filename, err)
	}
}

// mergeInto recursively merges overlay into base. Nested objects are merged
// key by key; arrays, scalars, and null values replace the base value.
// Keys that exist only in overlay are added.
func mergeInto(base, overlay map[string]any) {
	for key, value := range overlay {
		overlayObject, isObject := value.(map[string]any)
		if !isObject {
			base[key] = value
			continue
		}
		baseObject, baseIsObject := base[key].(map[string]any)
		if !baseIsObject {
			base[key] = value
			continue
		}
		mergeInto(baseObject, overlayObject)
	}
}

// jsonKind names the JSON type of a decoded value for error messages.
func jsonKind(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case json.Number:
		return "number"
	case bool:
		return "boolean"
	default:
		return fmt.Sprintf("%T", value)
	}
}
