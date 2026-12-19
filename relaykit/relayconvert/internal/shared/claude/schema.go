package claude

import (
	"encoding/json"
	"reflect"
	"slices"

	"github.com/MoeForge/moego/ojson"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// topLevelUnionKeys are the schema combinators Claude rejects at the top level
// of input_schema ("input_schema does not support oneOf, allOf, or anyOf at the
// top level").
var topLevelUnionKeys = []string{"oneOf", "anyOf", "allOf"}

// FunctionParametersToInputSchema returns function parameters as a Claude
// input_schema, adding type and properties when they are missing or null.
// A top-level oneOf, anyOf or allOf is flattened into one object schema (see
// flattenTopLevelUnion) and its keywords are returned in flattened, so the
// caller can report the loss. Otherwise the client's bytes are kept, so the
// properties keep their order. ok is false when parameters are not a JSON
// object; the result is then an empty object schema.
func FunctionParametersToInputSchema(parameters json.RawMessage) (schema json.RawMessage, flattened []string, ok bool) {
	empty := json.RawMessage(`{"type":"object","properties":{}}`)
	switch kitutil.GetJsonType(parameters) {
	case "unknown", "null":
		return empty, nil, true
	case "object":
	default:
		return empty, nil, false
	}
	var fields struct {
		Type       json.RawMessage `json:"type"`
		Properties json.RawMessage `json:"properties"`
	}
	if err := kitutil.Unmarshal(parameters, &fields); err != nil {
		return empty, nil, false
	}
	schema = parameters
	var err error
	if schema, flattened, err = flattenTopLevelUnion(schema); err != nil {
		return empty, nil, false
	}
	if len(flattened) > 0 {
		fields.Type = json.RawMessage(`"object"`)
		fields.Properties = json.RawMessage(`{}`)
	}
	if len(fields.Type) == 0 || kitutil.GetJsonType(fields.Type) == "null" {
		if schema, err = ojson.SetRawBytes(schema, "type", []byte(`"object"`)); err != nil {
			return empty, nil, false
		}
	}
	if len(fields.Properties) == 0 || kitutil.GetJsonType(fields.Properties) == "null" {
		if schema, err = ojson.SetRawBytes(schema, "properties", []byte(`{}`)); err != nil {
			return empty, nil, false
		}
	}
	return schema, flattened, true
}

// flattenTopLevelUnion rewrites a schema whose top level is a oneOf, anyOf or
// allOf into a single object schema Claude accepts:
//
//   - properties of the top level and of every branch are merged in document
//     order. The top level's properties and each allOf branch's properties are
//     constraints shared by every value of the property. The branches of a
//     oneOf/anyOf are alternatives for the properties every one of them
//     declares; a branch that does not declare the property is satisfied
//     without it, so that keyword leaves the property unconstrained. A
//     property with several constraints becomes an allOf of its distinct
//     constraints; with one it keeps that constraint;
//   - required is the top level's required plus, per keyword, the
//     intersection of the branches' required for oneOf/anyOf and the union
//     for allOf;
//   - the union keywords are removed and type is set to "object"; every other
//     top-level keyword (description, additionalProperties, ...) is kept.
//
// The schema is returned unchanged, with flattened nil, when no union keyword
// is present at the top level.
func flattenTopLevelUnion(schema json.RawMessage) (json.RawMessage, []string, error) {
	root := ojson.ParseBytes(schema)
	var flattened []string
	for _, key := range topLevelUnionKeys {
		if root.Get(key).Exists() {
			flattened = append(flattened, key)
		}
	}
	if len(flattened) == 0 {
		return schema, nil, nil
	}

	var names []string
	shared := map[string][]json.RawMessage{}
	topLevelSchemas := map[string][]json.RawMessage{}
	// alternatives[keyword][prop] lists, per branch, the schema that branch
	// declares for prop, in branch order.
	alternatives := map[string]map[string][][]json.RawMessage{}
	// opened[keyword] holds the properties a keyword's branches leave open
	// because at least one branch does not declare them.
	opened := map[string]map[string]json.RawMessage{}
	for _, key := range flattened {
		opened[key] = map[string]json.RawMessage{}
	}
	var keywords []string
	seen := map[string]bool{}
	note := func(name string) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	addShared := func(object ojson.Result) {
		object.Get("properties").ForEach(func(name, value ojson.Result) bool {
			key := name.String()
			note(key)
			shared[key] = appendDistinctSchema(shared[key], value)
			return true
		})
	}
	required := stringArray(root.Get("required"))
	root.Get("properties").ForEach(func(name, value ojson.Result) bool {
		topLevelSchemas[name.String()] = appendDistinct(topLevelSchemas[name.String()], json.RawMessage(value.Raw))
		return true
	})
	addShared(root)
	for _, key := range flattened {
		branches := root.Get(key).Array()
		if key == "allOf" {
			for _, branch := range branches {
				addShared(branch)
			}
		} else {
			keywords = append(keywords, key)
			perProp := map[string][][]json.RawMessage{}
			declaredIn := map[string]map[int]bool{}
			single := map[string]json.RawMessage{}
			for branchIndex, branch := range branches {
				branch.Get("properties").ForEach(func(name, value ojson.Result) bool {
					prop := name.String()
					note(prop)
					if declaredIn[prop] == nil {
						declaredIn[prop] = map[int]bool{}
					}
					declaredIn[prop][branchIndex] = true
					for len(perProp[prop]) < len(branches) {
						perProp[prop] = append(perProp[prop], nil)
					}
					perProp[prop][branchIndex] = appendDistinctSchema(perProp[prop][branchIndex], value)
					single[prop] = json.RawMessage(value.Raw)
					return true
				})
			}
			entry := map[string][][]json.RawMessage{}
			branchOpened := map[string]json.RawMessage{}
			for prop, schemas := range perProp {
				if len(declaredIn[prop]) != len(branches) {
					// A branch that does not declare the property is satisfied
					// without it, so values the other branches restrict are
					// accepted. The property keeps only the schema the branches
					// share; a branch-only restriction would reject them.
					branchOpened[prop] = single[prop]
					continue
				}
				if !hasDifferingAlternatives(schemas) {
					// Every branch declares the same schema: it holds for the
					// property whenever the branches apply, so keep one copy as
					// a shared constraint.
					shared[prop] = appendDistinct(shared[prop], schemas[0][0])
					continue
				}
				entry[prop] = schemas
			}
			opened[key] = branchOpened
			alternatives[key] = entry
		}
		var branchRequired []string
		first := true
		for _, branch := range branches {
			branchNames := stringArray(branch.Get("required"))
			switch {
			case key == "allOf":
				branchRequired = appendMissing(branchRequired, branchNames...)
			case first:
				branchRequired = branchNames
			default:
				branchRequired = slices.DeleteFunc(branchRequired, func(name string) bool { return !slices.Contains(branchNames, name) })
			}
			first = false
		}
		required = appendMissing(required, branchRequired...)
	}
	for _, key := range flattened {
		if key == "allOf" {
			continue
		}
		for prop, schema := range opened[key] {
			// The top-level property is the schema every branch accepts, so
			// a property some branch leaves open keeps only that schema.
			if topLevel, ok := topLevelSchemas[prop]; ok {
				shared[prop] = topLevel
				continue
			}
			shared[prop] = appendDistinct(shared[prop], schema)
		}
	}

	properties := []byte{'{'}
	for i, name := range names {
		if i > 0 {
			properties = append(properties, ',')
		}
		properties = ojson.AppendJSONString(properties, name)
		properties = append(properties, ':')
		combined, err := combinePropertySchema(shared[name], alternatives, keywords, name)
		if err != nil {
			return nil, nil, err
		}
		properties = append(properties, combined...)
	}
	properties = append(properties, '}')

	out := slices.Clone(schema)
	var err error
	for _, key := range flattened {
		if out, err = ojson.DeleteBytes(out, key); err != nil {
			return nil, nil, err
		}
	}
	if out, err = ojson.SetRawBytes(out, "type", []byte(`"object"`)); err != nil {
		return nil, nil, err
	}
	if out, err = ojson.SetRawBytes(out, "properties", properties); err != nil {
		return nil, nil, err
	}
	if len(required) == 0 {
		out, err = ojson.DeleteBytes(out, "required")
	} else {
		var requiredJSON []byte
		if requiredJSON, err = kitutil.Marshal(required); err == nil {
			out, err = ojson.SetRawBytes(out, "required", requiredJSON)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	return out, flattened, nil
}

// combinePropertySchema builds the constraint for one property: every shared
// constraint (top-level property, allOf branches) holds, and so does each
// oneOf/anyOf keyword whose branches all declare the property. Within one
// keyword a schema repeated by every branch is a shared constraint too; the
// branch schemas that differ stay together as one anyOf. All parts are
// wrapped in allOf when more than one remains.
func combinePropertySchema(shared []json.RawMessage, alternatives map[string]map[string][][]json.RawMessage, keywords []string, name string) ([]byte, error) {
	parts := append([]json.RawMessage(nil), shared...)
	for _, keyword := range keywords {
		perBranch := alternatives[keyword][name]
		if len(perBranch) == 0 {
			continue
		}
		counts := map[int]int{}
		var distinct []json.RawMessage
		for _, branchSchemas := range perBranch {
			for _, schema := range branchSchemas {
				index := -1
				for i, existing := range distinct {
					if sameSchema(existing, schema) {
						index = i
						break
					}
				}
				if index < 0 {
					distinct = append(distinct, schema)
					index = len(distinct) - 1
				}
				counts[index]++
			}
		}
		var branchOnly []json.RawMessage
		for i, schema := range distinct {
			if counts[i] == len(perBranch) {
				parts = append(parts, schema)
			} else {
				branchOnly = append(branchOnly, schema)
			}
		}
		if len(branchOnly) == 1 {
			parts = append(parts, branchOnly[0])
		} else if len(branchOnly) > 1 {
			combined, err := kitutil.Marshal(map[string][]json.RawMessage{"anyOf": branchOnly})
			if err != nil {
				return nil, err
			}
			parts = append(parts, combined)
		}
	}
	parts = distinctSchemas(parts)
	if len(parts) == 0 {
		return []byte(`{}`), nil
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return kitutil.Marshal(map[string][]json.RawMessage{"allOf": parts})
}

// hasDifferingAlternatives reports whether the branches offer more than one
// schema for the same property. Branches that share one schema alternate
// nothing; that schema is a shared constraint instead.
func hasDifferingAlternatives(perBranch [][]json.RawMessage) bool {
	var first json.RawMessage
	found := false
	for _, branchSchemas := range perBranch {
		for _, schema := range branchSchemas {
			if !found {
				first, found = schema, true
				continue
			}
			if !sameSchema(first, schema) {
				return true
			}
		}
	}
	return false
}

func appendDistinct(schemas []json.RawMessage, extra json.RawMessage) []json.RawMessage {
	if slices.ContainsFunc(schemas, func(other json.RawMessage) bool { return sameSchema(other, extra) }) {
		return schemas
	}
	return append(schemas, extra)
}

func distinctSchemas(schemas []json.RawMessage) []json.RawMessage {
	var distinct []json.RawMessage
	for _, schema := range schemas {
		duplicate := false
		for _, existing := range distinct {
			if sameSchema(existing, schema) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			distinct = append(distinct, schema)
		}
	}
	return distinct
}

func sameSchema(a, b json.RawMessage) bool {
	return reflect.DeepEqual(decodeSchema(a), decodeSchema(b))
}

func decodeSchema(raw json.RawMessage) any {
	var decoded any
	if err := kitutil.Unmarshal(raw, &decoded); err != nil {
		return string(raw)
	}
	return decoded
}

func appendDistinctSchema(schemas []json.RawMessage, value ojson.Result) []json.RawMessage {
	raw := json.RawMessage(value.Raw)
	if slices.ContainsFunc(schemas, func(other json.RawMessage) bool { return sameSchema(other, raw) }) {
		return schemas
	}
	return append(schemas, raw)
}

func stringArray(value ojson.Result) []string {
	var values []string
	for _, item := range value.Array() {
		if item.Type == ojson.String {
			values = appendMissing(values, item.String())
		}
	}
	return values
}

func appendMissing(values []string, items ...string) []string {
	for _, item := range items {
		if !slices.Contains(values, item) {
			values = append(values, item)
		}
	}
	return values
}
