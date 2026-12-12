package gen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// obj is a JSON object that remembers the order of its keys, so the generated
// code lists fields in the order the spec does.
type obj struct {
	keys []string
	m    map[string]any
}

func parse(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return parseValue(dec)
}

func parseValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch tok {
	case json.Delim('{'):
		o := &obj{m: map[string]any{}}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			value, err := parseValue(dec)
			if err != nil {
				return nil, err
			}
			o.keys = append(o.keys, key.(string))
			o.m[key.(string)] = value
		}
		_, err := dec.Token()
		return o, err
	case json.Delim('['):
		list := []any{}
		for dec.More() {
			value, err := parseValue(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		_, err := dec.Token()
		return list, err
	}
	return tok, nil
}

func (o *obj) has(key string) bool {
	if o == nil {
		return false
	}
	_, ok := o.m[key]
	return ok
}

func (o *obj) obj(key string) *obj {
	if o == nil {
		return nil
	}
	child, _ := o.m[key].(*obj)
	return child
}

func (o *obj) list(key string) []any {
	if o == nil {
		return nil
	}
	list, _ := o.m[key].([]any)
	return list
}

func (o *obj) str(key string) string {
	if o == nil {
		return ""
	}
	s, _ := o.m[key].(string)
	return s
}

func (o *obj) strings(key string) []string {
	var out []string
	for _, v := range o.list(key) {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// signature is a schema's shape as text, without its prose, so two schemas
// with the same shape can share one Go type.
func signature(v any) string {
	switch v := v.(type) {
	case *obj:
		keys := append([]string(nil), v.keys...)
		sort.Strings(keys)
		var b strings.Builder
		b.WriteByte('{')
		for _, key := range keys {
			switch key {
			case "description", "examples", "example", "title", "default",
				"minimum", "maximum", "minLength", "maxLength", "minItems", "maxItems", "pattern", "enum", "const", "format":
				continue
			}
			fmt.Fprintf(&b, "%s:%s,", key, signature(v.m[key]))
		}
		b.WriteByte('}')
		return b.String()
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = signature(item)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	return fmt.Sprint(v)
}
