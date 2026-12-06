package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
)

// errInvalidConfigPatch marks a request body UpdateConfig rejects with 400.
// Projector failures are a different error so a valid document is not reported
// as a bad request.
var errInvalidConfigPatch = errors.New("invalid config merge patch")

// configMergePatchFromRequest reads one JSON value and returns the object
// UpdateConfig merges into the stored configuration.
func configMergePatchFromRequest(r *http.Request) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalidConfigPatch, err)
	}
	return configMergePatchDocument(raw)
}

// configMergePatchDocument validates raw as a configuration merge patch and
// returns the object UpdateConfig merges.
//
// Values are copied from the request. Re-encoding ConfigMergePatch would drop
// false, 0, and "" because the generated fields use omitempty and omitzero,
// and the merge would leave the stored value unchanged. Object keys are
// rewritten to the schema names, including a single case-insensitive match,
// and keys the schema does not define are omitted.
func configMergePatchDocument(raw json.RawMessage) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, errInvalidConfigPatch
	}
	var patch ConfigMergePatch
	if err := json.Unmarshal(raw, &patch); err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalidConfigPatch, err)
	}
	projected, err := projectJSON(raw, reflect.TypeOf(patch))
	if err != nil {
		return nil, fmt.Errorf("project config merge patch: %w", err)
	}
	return projected, nil
}

// projectJSON copies raw onto typ. Null is kept, so a merge patch can delete a
// key. Scalars keep the submitted token, so false, 0, and "" survive.
func projectJSON(raw json.RawMessage, typ reflect.Type) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || !json.Valid(raw) {
		return nil, errors.New("invalid JSON value")
	}
	if bytes.Equal(raw, []byte("null")) {
		return json.RawMessage("null"), nil
	}
	typ = concreteType(typ)
	switch typ.Kind() { //nolint:exhaustive // other kinds keep the submitted JSON token
	case reflect.Struct:
		return projectObject(raw, typ)
	case reflect.Slice, reflect.Array:
		return projectArray(raw, typ.Elem())
	case reflect.Map:
		return projectMap(raw, typ)
	case reflect.Bool:
		if !bytes.Equal(raw, []byte("true")) && !bytes.Equal(raw, []byte("false")) {
			return nil, errors.New("expected JSON boolean")
		}
		return cloneRaw(raw), nil
	case reflect.String:
		if raw[0] != '"' {
			return nil, errors.New("expected JSON string")
		}
		return cloneRaw(raw), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		if !isJSONNumber(raw) {
			return nil, errors.New("expected JSON number")
		}
		return cloneRaw(raw), nil
	default:
		// interface{} and json.RawMessage accept any JSON value.
		return cloneRaw(raw), nil
	}
}

func concreteType(typ reflect.Type) reflect.Type {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if inner, ok := nullableElem(typ); ok {
		return concreteType(inner)
	}
	return typ
}

// nullableElem reports the value type of an oapi-codegen Nullable[T].
// Nullable is a map in Go, but its JSON shape is T or null.
func nullableElem(typ reflect.Type) (reflect.Type, bool) {
	if typ.Kind() != reflect.Map || typ.Key().Kind() != reflect.Bool {
		return nil, false
	}
	if typ.PkgPath() != "github.com/oapi-codegen/nullable" {
		return nil, false
	}
	return typ.Elem(), true
}

func projectObject(raw json.RawMessage, typ reflect.Type) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, errors.New("expected JSON object")
	}

	fields := exportedJSONFields(typ)
	out := make(map[string]json.RawMessage)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("expected string key")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		field, ok := lookupJSONField(fields, key)
		if !ok {
			continue
		}
		projected, err := projectJSON(cloneRaw(val), field.typ)
		if err != nil {
			return nil, err
		}
		// Later duplicates win, matching encoding/json.
		out[field.name] = projected
	}
	end, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := end.(json.Delim); !ok || delim != '}' {
		return nil, errors.New("expected end of JSON object")
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func projectArray(raw json.RawMessage, elem reflect.Type) (json.RawMessage, error) {
	elem = concreteType(elem)
	switch elem.Kind() { //nolint:exhaustive // scalar arrays keep the submitted JSON
	case reflect.Struct, reflect.Map, reflect.Slice, reflect.Array, reflect.Interface:
	default:
		if len(raw) == 0 || raw[0] != '[' {
			return nil, errors.New("expected JSON array")
		}
		return cloneRaw(raw), nil
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '[' {
		return nil, errors.New("expected JSON array")
	}
	items := make([]json.RawMessage, 0)
	for dec.More() {
		var el json.RawMessage
		if err := dec.Decode(&el); err != nil {
			return nil, err
		}
		projected, err := projectJSON(cloneRaw(el), elem)
		if err != nil {
			return nil, err
		}
		items = append(items, projected)
	}
	end, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := end.(json.Delim); !ok || delim != ']' {
		return nil, errors.New("expected end of JSON array")
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func projectMap(raw json.RawMessage, typ reflect.Type) (json.RawMessage, error) {
	elem := concreteType(typ.Elem())
	if elem.Kind() != reflect.Struct && elem.Kind() != reflect.Map && elem.Kind() != reflect.Slice && elem.Kind() != reflect.Array {
		if len(raw) == 0 || raw[0] != '{' {
			return nil, errors.New("expected JSON object")
		}
		return cloneRaw(raw), nil
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, errors.New("expected JSON object")
	}
	out := make(map[string]json.RawMessage)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("expected string key")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		projected, err := projectJSON(cloneRaw(val), elem)
		if err != nil {
			return nil, err
		}
		out[key] = projected
	}
	end, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := end.(json.Delim); !ok || delim != '}' {
		return nil, errors.New("expected end of JSON object")
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

type jsonField struct {
	name string
	typ  reflect.Type
}

func exportedJSONFields(typ reflect.Type) []jsonField {
	var direct []jsonField
	var promoted []jsonField
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		// Unexported fields are invisible, except an anonymous struct, whose
		// exported fields are still promoted. encoding/json uses the same rule.
		if !field.IsExported() && !field.Anonymous {
			continue
		}
		name, tagged := jsonFieldName(&field)
		if name == "-" {
			continue
		}
		if field.Anonymous && !tagged {
			inner := field.Type
			for inner.Kind() == reflect.Pointer {
				inner = inner.Elem()
			}
			if inner.Kind() == reflect.Struct {
				promoted = append(promoted, exportedJSONFields(inner)...)
				continue
			}
		}
		if !field.IsExported() {
			continue
		}
		direct = append(direct, jsonField{name: name, typ: field.Type})
	}

	seen := make(map[string]struct{}, len(direct)+len(promoted))
	out := make([]jsonField, 0, len(direct)+len(promoted))
	for _, field := range direct {
		if _, ok := seen[field.name]; ok {
			continue
		}
		seen[field.name] = struct{}{}
		out = append(out, field)
	}
	for _, field := range promoted {
		if _, ok := seen[field.name]; ok {
			continue
		}
		seen[field.name] = struct{}{}
		out = append(out, field)
	}
	return out
}

// jsonFieldName returns the object key for field. tagged is false when the
// struct field has no explicit name and an embedded struct should be promoted.
func jsonFieldName(field *reflect.StructField) (string, bool) {
	tag := field.Tag.Get("json")
	if tag == "" {
		return field.Name, false
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		return field.Name, false
	}
	return name, true
}

func lookupJSONField(fields []jsonField, key string) (jsonField, bool) {
	var folded []jsonField
	for _, field := range fields {
		if field.name == key {
			return field, true
		}
		if strings.EqualFold(field.name, key) {
			folded = append(folded, field)
		}
	}
	if len(folded) == 1 {
		return folded[0], true
	}
	return jsonField{}, false
}

func cloneRaw(raw json.RawMessage) json.RawMessage {
	return append(json.RawMessage(nil), raw...)
}

func isJSONNumber(raw json.RawMessage) bool {
	if len(raw) == 0 || !json.Valid(raw) {
		return false
	}
	switch raw[0] {
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return true
	default:
		return false
	}
}
