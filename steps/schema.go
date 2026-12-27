package steps

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

const schemaID = "https://raw.githubusercontent.com/nanostack-dev/saltimbanque/main/schema/steps.schema.json"

// Schema returns the JSON Schema of the YAML form, for editors and forms. It is
// built from the tables that Parse uses. It describes keys and shapes; rules
// that link steps to each other are only in Validate.
func Schema() []byte {
	top := properties(scriptFields)
	top["steps"] = object{
		"type": "array", "minItems": 1, "maxItems": maxItems, "items": ref("step"),
		"description": "The steps, in order. The first failure ends the run.",
	}
	root := object{
		"$schema": "http://json-schema.org/draft-07/schema#", "$id": schemaID,
		"title": "saltimbanque steps", "description": "A browser script for saltimbanque.",
		"type": "object", "additionalProperties": false, "required": []string{"steps"}, "properties": top,
		"definitions": object{
			"step":        object{"oneOf": stepShapes()},
			"target":      targetShape(),
			"pattern":     textShape("matches"),
			"comparison":  textShape("matches", "contains"),
			"mock":        mapShape(mockKeys, "url"),
			"response":    mapShape(responseKeys, "url"),
			"credentials": mapShape(credentialKeys, "username", "password"),
			"video":       object{"type": "object", "additionalProperties": false, "properties": properties(videoKeys)},
		},
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		panic(err) // the tables hold only strings, numbers and maps
	}
	return b.Bytes()
}

func properties[T any](fields []field[T]) object {
	out := object{}
	for _, f := range fields {
		out[f.name] = described(f.schema, f.doc)
	}
	return out
}

// described adds a description. Draft 7 ignores the neighbours of $ref.
func described(schema object, doc string) object {
	out := object{"description": doc}
	if _, isRef := schema["$ref"]; isRef {
		out["allOf"] = []object{schema}
		return out
	}
	for k, v := range schema {
		out[k] = v
	}
	return out
}

func stepShapes() []object {
	var out []object
	for _, spec := range verbs {
		out = append(out, stepShape(spec))
	}
	return out
}

// stepShape describes the steps of one verb.
func stepShape(spec verbSpec) object {
	verb := string(spec.name)
	keys := index(slices.DeleteFunc(slices.Clone(stepFields), func(f field[Step]) bool {
		return f.name != verb && !slices.Contains(spec.options, f.name)
	}))
	props := object{}
	for name, f := range keys {
		props[name] = described(f.schema, f.doc)
	}
	if spec.form != "" {
		props[verb] = described(object{"const": spec.form}, keys[verb].doc)
	}
	shape := object{
		"title": spec.String(), "type": "object", "additionalProperties": false,
		"required": join([]string{verb}, spec.required), "properties": props,
	}
	if len(spec.oneOf) > 0 {
		shape["oneOf"] = required(spec.oneOf)
	}
	if len(spec.atMost) > 0 {
		shape["oneOf"] = append(required(spec.atMost), object{"not": object{"anyOf": required(spec.atMost)}})
	}
	if verb == string(Click) {
		shape["dependencies"] = object{"optional": []string{"timeout_ms"}}
	}
	return shape
}

func required(keys []string) []object {
	var out []object
	for _, k := range keys {
		out = append(out, object{"required": []string{k}})
	}
	return out
}

func targetShape() object {
	return object{
		"description": `An element: button "Sign in", or a map with one of role, label, placeholder, text, testid, alt, title and css.`,
		"oneOf": []object{
			{"type": "string", "pattern": `^(` + strings.Join(roles, "|") + `)(\s+"([^"\\]|\\.)+")?$`},
			{
				"type": "object", "additionalProperties": false, "properties": properties(targetFields),
				"oneOf": required(finders), "dependencies": object{"name": []string{"role"}},
			},
		},
	}
}

func mapShape[T any](fields []field[T], required ...string) object {
	return object{"type": "object", "additionalProperties": false, "required": required, "properties": properties(fields)}
}

func textShape(operators ...string) object {
	forms := []object{anyScalar}
	for _, name := range operators {
		forms = append(forms, object{
			"type": "object", "additionalProperties": false, "required": []string{name},
			"properties": object{name: anyScalar},
		})
	}
	return object{"oneOf": forms}
}
