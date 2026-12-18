package claude

import (
	"encoding/json"
	"slices"
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFunctionParametersToInputSchemaFlattensTopLevelUnion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		in        string
		want      string
		flattened []string
	}{
		{
			name: "no union keeps the client's bytes",
			in:   `{"type":"object","properties":{"z":{"type":"string"},"a":{"type":"integer","anyOf":[{"minimum":1}]}},"required":["z"]}`,
			want: `{"type":"object","properties":{"z":{"type":"string"},"a":{"type":"integer","anyOf":[{"minimum":1}]}},"required":["z"]}`,
		},
		{
			name:      "oneOf with disjoint properties",
			in:        `{"description":"Update an automation","oneOf":[{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"}},"required":["id","name"]},{"type":"object","properties":{"id":{"type":"string"},"enabled":{"type":"boolean"}},"required":["id","enabled"]}],"additionalProperties":false}`,
			want:      `{"description":"Update an automation","additionalProperties":false,"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"enabled":{"type":"boolean"}},"required":["id"]}`,
			flattened: []string{"oneOf"},
		},
		{
			name:      "same-name properties in oneOf/anyOf alternatives stay anyOf",
			in:        `{"anyOf":[{"properties":{"when":{"type":"string"}}},{"properties":{"when":{"type":"integer"}}},{"properties":{"when":{ "type" : "string" }}}]}`,
			want:      `{"type":"object","properties":{"when":{"anyOf":[{"type":"string"},{"type":"integer"}]}}}`,
			flattened: []string{"anyOf"},
		},
		{
			name:      "allOf required is the union plus the top level's",
			in:        `{"type":"object","required":["mode"],"properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"a":{"type":"string"}},"required":["a"]},{"properties":{"b":{"type":"string"}},"required":["b","a"]}]}`,
			want:      `{"type":"object","required":["mode","a","b"],"properties":{"mode":{"type":"string"},"a":{"type":"string"},"b":{"type":"string"}}}`,
			flattened: []string{"allOf"},
		},
		{
			name:      "allOf constraints on the same property keep every constraint",
			in:        `{"type":"object","allOf":[{"properties":{"n":{"type":"integer"}}},{"properties":{"n":{"minimum":3}}},{"properties":{"n":{"minimum":3}}}]}`,
			want:      `{"type":"object","properties":{"n":{"allOf":[{"type":"integer"},{"minimum":3}]}}}`,
			flattened: []string{"allOf"},
		},
		{
			name:      "allOf constraints merge with a top-level property into allOf",
			in:        `{"type":"object","properties":{"n":{"type":"integer"}},"allOf":[{"properties":{"n":{"minimum":3}}}]}`,
			want:      `{"type":"object","properties":{"n":{"allOf":[{"type":"integer"},{"minimum":3}]}}}`,
			flattened: []string{"allOf"},
		},
		{
			name:      "allOf with anyOf and oneOf alternatives keeps each group",
			in:        `{"type":"object","properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"mode":{"minLength":1}}}],"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"properties":{"mode":{"enum":["safe"]}}}],"oneOf":[{"properties":{"mode":{"maxLength":8}}},{"properties":{"other":{"type":"string"}}}]}`,
			want:      `{"type":"object","properties":{"mode":{"allOf":[{"type":"string"},{"anyOf":[{"enum":["fast"]},{"enum":["safe"]}]}]},"other":{"type":"string"}}}`,
			flattened: []string{"oneOf", "anyOf", "allOf"},
		},
		{
			name:      "allOf branch sharing the anyOf alternative stays shared",
			in:        `{"type":"object","properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"mode":{"minLength":1}}}],"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"properties":{"mode":{"enum":["safe"]}}}]}`,
			want:      `{"type":"object","properties":{"mode":{"allOf":[{"type":"string"},{"minLength":1},{"anyOf":[{"enum":["fast"]},{"enum":["safe"]}]}]}}}`,
			flattened: []string{"anyOf", "allOf"},
		},
		{
			name:      "allOf alternatives on a property inside an anyOf stay allOf",
			in:        `{"anyOf":[{"allOf":[{"properties":{"mode":{"type":"string"}}},{"properties":{"mode":{"minLength":1}}}]}]}`,
			want:      `{"type":"object","properties":{}}`,
			flattened: []string{"anyOf"},
		},
		{
			name:      "allOf branch values combine with anyOf alternatives on the same property",
			in:        `{"type":"object","required":["mode"],"properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"mode":{"type":"string"}}}],"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"properties":{"mode":{"enum":["safe"]}}}]}`,
			want:      `{"type":"object","required":["mode"],"properties":{"mode":{"allOf":[{"type":"string"},{"anyOf":[{"enum":["fast"]},{"enum":["safe"]}]}]}}}`,
			flattened: []string{"anyOf", "allOf"},
		},
		{
			name:      "branches without properties contribute nothing and empty required is dropped",
			in:        `{"oneOf":[{"properties":{"id":{"type":"string"}},"required":["id"]},{"required":["id"]},{"type":"object"}]}`,
			want:      `{"type":"object","properties":{"id":{"type":"string"}}}`,
			flattened: []string{"oneOf"},
		},
		{
			name:      "branch without the property opens it for any value",
			in:        `{"type":"object","required":["mode"],"properties":{"mode":{"enum":["safe"]},"id":{"type":"string"}},"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"required":["id"]}]}`,
			want:      `{"type":"object","required":["mode"],"properties":{"mode":{"enum":["safe"]},"id":{"type":"string"}}}`,
			flattened: []string{"anyOf"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, flattened, ok := FunctionParametersToInputSchema(json.RawMessage(tt.in))
			require.True(t, ok)
			assert.ElementsMatch(t, tt.flattened, flattened)
			if tt.flattened == nil {
				assert.Equal(t, tt.want, string(got))
				return
			}
			assert.JSONEq(t, tt.want, string(got))
		})
	}
}

// The flattened schema must accept exactly the values the original accepts for
// a property: a shared constraint and the alternatives of a oneOf/anyOf combine
// by conjunction, never by flattening one into the other.
func TestFlattenedSchemaAcceptsTheOriginalPropertyValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		in    string
		value string
		want  bool
	}{
		{
			name:  "anyOf alternatives accept the first enum value",
			in:    `{"type":"object","required":["mode"],"properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"mode":{"type":"string"}}}],"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"properties":{"mode":{"enum":["safe"]}}}]}`,
			value: `{"mode":"fast"}`,
			want:  true,
		},
		{
			name:  "anyOf alternatives with a root allOf type: other enum value accepted",
			in:    `{"type":"object","required":["mode"],"properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"mode":{"type":"string"}}}],"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"properties":{"mode":{"enum":["safe"]}}}]}`,
			value: `{"mode":"safe"}`,
			want:  true,
		},
		{
			name:  "branch leaving mode open accepts a value of the other branch",
			in:    `{"type":"object","required":["mode"],"properties":{"mode":{"enum":["safe"]},"id":{"type":"string"}},"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"required":["id"]}]}`,
			value: `{"mode":"safe","id":"x"}`,
			want:  true,
		},
		{
			name:  "branch leaving mode open accepts the other branch's value with every mode constrained",
			in:    `{"type":"object","required":["mode"],"properties":{"mode":{"type":"string"},"id":{"type":"string"}},"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"required":["id"]}]}`,
			value: `{"mode":"slow","id":"x"}`,
			want:  true,
		},
		{
			name:  "branch leaving mode open accepts another value of the other branch",
			in:    `{"type":"object","required":["mode"],"properties":{"mode":{"enum":["safe"]},"id":{"type":"string"}},"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"required":["id"]}]}`,
			value: `{"mode":"fast","id":"x"}`,
			want:  false,
		},
		{
			name:  "shared enum constraint still rejects a value it excludes",
			in:    `{"type":"object","required":["mode"],"properties":{"mode":{"enum":["safe"]},"id":{"type":"string"}},"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"required":["id"]}]}`,
			value: `{"mode":"slow","id":"x"}`,
			want:  false,
		},
		{
			name:  "shared enum constraint still requires the property",
			in:    `{"type":"object","required":["mode"],"properties":{"mode":{"enum":["safe"]},"id":{"type":"string"}},"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"required":["id"]}]}`,
			value: `{"id":"x"}`,
			want:  false,
		},
		{
			name:  "anyOf alternatives with a root allOf type: non-enum value rejected",
			in:    `{"type":"object","required":["mode"],"properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"mode":{"type":"string"}}}],"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"properties":{"mode":{"enum":["safe"]}}}]}`,
			value: `{"mode":"slow"}`,
			want:  false,
		},
		{
			name:  "anyOf alternatives accept the shared allOf type",
			in:    `{"type":"object","required":["mode"],"properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"mode":{"type":"string"}}}],"anyOf":[{"properties":{"mode":{"enum":["fast"]}}},{"properties":{"mode":{"enum":["safe"]}}}]}`,
			value: `{"mode":"fast","unexpected":1}`,
			want:  true,
		},
		{
			name:  "oneOf alternatives with shared minimum",
			in:    `{"type":"object","properties":{"n":{"type":"integer"}},"allOf":[{"properties":{"n":{"minimum":1}}}],"oneOf":[{"properties":{"n":{"maximum":5}}},{"properties":{"n":{"maximum":10}}}]}`,
			value: `{"n":5}`,
			want:  true,
		},
		{
			name:  "oneOf alternatives with shared minimum: second alternative only",
			in:    `{"type":"object","properties":{"n":{"type":"integer"}},"allOf":[{"properties":{"n":{"minimum":1}}}],"oneOf":[{"properties":{"n":{"maximum":5}}},{"properties":{"n":{"maximum":10}}}]}`,
			value: `{"n":8}`,
			want:  true,
		},
		{
			name:  "oneOf alternatives with shared minimum: below the shared minimum rejected",
			in:    `{"type":"object","properties":{"n":{"type":"integer"}},"allOf":[{"properties":{"n":{"minimum":1}}}],"oneOf":[{"properties":{"n":{"maximum":5}}},{"properties":{"n":{"maximum":10}}}]}`,
			value: `{"n":0}`,
			want:  false,
		},
		{
			name:  "allOf constraints and top-level property accept an allowed mode",
			in:    `{"type":"object","properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"mode":{"minLength":2}}}]}`,
			value: `{"mode":"safe"}`,
			want:  true,
		},
		{
			name:  "allOf constraints and top-level property reject a short mode",
			in:    `{"type":"object","properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"mode":{"minLength":2}}}]}`,
			value: `{"mode":"s"}`,
			want:  false,
		},
		{
			name:  "allOf branch alternatives combine with the top-level constraint: rejected",
			in:    `{"type":"object","properties":{"mode":{"type":"string"}},"allOf":[{"properties":{"mode":{"enum":["fast"]}}},{"properties":{"mode":{"enum":["safe"]}}}]}`,
			value: `{"mode":"slow"}`,
			want:  false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			original := parseJSONValue(t, tt.in)
			got, _, ok := FunctionParametersToInputSchema([]byte(tt.in))
			require.True(t, ok)
			flattened := parseJSONValue(t, string(got))
			assert.Equal(t, tt.want, schemaAccepts(t, original, parseJSONValue(t, tt.value)))
			assert.Equal(t, tt.want, schemaAccepts(t, flattened, parseJSONValue(t, tt.value)))
		})
	}
}

func parseJSONValue(t *testing.T, raw string) any {
	t.Helper()
	var value any
	require.NoError(t, kitutil.Unmarshal([]byte(raw), &value))
	return value
}

// schemaAccepts evaluates the subset of JSON Schema the flattener emits:
// type, properties, required, enum, allOf, anyOf and numeric/text bounds.
func schemaAccepts(t *testing.T, schema any, value any) bool {
	t.Helper()
	object, ok := schema.(map[string]any)
	if !ok {
		return true
	}
	if typ, ok := object["type"].(string); ok && !matchesType(typ, value) {
		return false
	}
	if enum, ok := object["enum"].([]any); ok {
		found := slices.ContainsFunc(enum, func(item any) bool { return kitutilDeepEqual(item, value) })
		if !found {
			return false
		}
	}
	if number, ok := value.(float64); ok {
		if minimum, ok := object["minimum"].(float64); ok && number < minimum {
			return false
		}
		if maximum, ok := object["maximum"].(float64); ok && number > maximum {
			return false
		}
	}
	if text, ok := value.(string); ok {
		if minLength, ok := object["minLength"].(float64); ok && float64(len(text)) < minLength {
			return false
		}
		if maxLength, ok := object["maxLength"].(float64); ok && float64(len(text)) > maxLength {
			return false
		}
	}
	if properties, ok := object["properties"].(map[string]any); ok {
		fields, isObject := value.(map[string]any)
		if !isObject {
			return false
		}
		for _, name := range schemaRequired(object) {
			if _, present := fields[name]; !present {
				return false
			}
		}
		for name, child := range properties {
			if field, present := fields[name]; present && !schemaAccepts(t, child, field) {
				return false
			}
		}
	} else if fields, isObject := value.(map[string]any); isObject {
		for _, name := range schemaRequired(object) {
			if _, present := fields[name]; !present {
				return false
			}
		}
	} else if len(schemaRequired(object)) > 0 {
		return false
	}
	if all, ok := object["allOf"].([]any); ok {
		for _, branch := range all {
			if !schemaAccepts(t, branch, value) {
				return false
			}
		}
	}
	if anyOf, ok := object["anyOf"].([]any); ok {
		accepted := false
		for _, branch := range anyOf {
			if schemaAccepts(t, branch, value) {
				accepted = true
				break
			}
		}
		if !accepted {
			return false
		}
	}
	return true
}

func schemaRequired(object map[string]any) []string {
	var names []string
	items, _ := object["required"].([]any)
	for _, item := range items {
		if name, ok := item.(string); ok {
			names = append(names, name)
		}
	}
	return names
}

func matchesType(typ string, value any) bool {
	switch typ {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "integer", "number":
		_, ok := value.(float64)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	default:
		return true
	}
}

func kitutilDeepEqual(a, b any) bool {
	left, err := kitutil.Marshal(a)
	if err != nil {
		return false
	}
	right, err := kitutil.Marshal(b)
	if err != nil {
		return false
	}
	return string(left) == string(right)
}
