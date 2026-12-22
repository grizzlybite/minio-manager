package config_test

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/grizzlybite/minio-manager/internal/config"
)

type schemaNode struct {
	Ref        string                 `json:"$ref"`
	Type       string                 `json:"type"`
	Properties map[string]*schemaNode `json:"properties"`
	Defs       map[string]*schemaNode `json:"$defs"`
	Items      *schemaNode            `json:"items"`
	Values     json.RawMessage        `json:"additionalProperties"`
}

// TestSchemaFields walks YAML tags in both directions, including nested
// lists, anonymous structs, pointers and maps.
func TestSchemaFields(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../schemas/minio-manager.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var root schemaNode
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	var visit func(reflect.Type, *schemaNode, string)
	visit = func(typ reflect.Type, n *schemaNode, path string) {
		if n != nil && n.Ref != "" {
			n = root.Defs[strings.TrimPrefix(n.Ref, "#/$defs/")]
		}
		if n == nil {
			t.Errorf("%s missing from schema", path)
			return
		}
		kind := typ.Kind()
		if kind == reflect.Pointer {
			visit(typ.Elem(), n, path)
			return
		}
		expected := map[reflect.Kind]string{reflect.Struct: "object", reflect.Map: "object", reflect.Int: "integer", reflect.Int64: "integer", reflect.Slice: "array", reflect.String: "string", reflect.Bool: "boolean"}[kind]
		if expected == "" || n.Type != expected {
			t.Errorf("%s: schema type %q, want %q", path, n.Type, expected)
			return
		}
		switch kind {
		case reflect.Struct:
			if string(n.Values) != "false" {
				t.Errorf("%s must reject unknown keys", path)
			}
			seen := map[string]bool{}
			for field := range typ.Fields() {
				key, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
				if !field.IsExported() || key == "-" {
					continue
				}
				seen[key] = true
				visit(field.Type, n.Properties[key], path+"."+key)
			}
			for key := range n.Properties {
				if !seen[key] {
					t.Errorf("%s.%s absent from Go model", path, key)
				}
			}
		case reflect.Slice:
			visit(typ.Elem(), n.Items, path+"[]")
		case reflect.Map:
			var value schemaNode
			if err := json.Unmarshal(n.Values, &value); err != nil {
				t.Fatal(err)
			}
			visit(typ.Elem(), &value, path+".*")
		}
	}
	visit(reflect.TypeFor[config.Config](), &root, "config")
}
