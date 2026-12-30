package lakeview

import (
	"bytes"
	"encoding/json"
	"errors"
)

// present reports whether an object has the field with a value that is not null.
func present(object map[string]json.RawMessage, field string) bool {
	raw, ok := object[field]
	return ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// decodeResource reads a JSON:API resource: its id into id, its attributes
// into attributes and, when the resource has them, its relationships and meta.
func decodeResource(b []byte, id *string, attributes, relationships, meta any) error {
	var resource map[string]json.RawMessage
	if err := json.Unmarshal(b, &resource); err != nil {
		return err
	}
	if !present(resource, "id") {
		return missingField("id")
	}
	if err := json.Unmarshal(resource["id"], id); err != nil {
		return err
	}
	if !present(resource, "attributes") {
		return missingField("attributes")
	}
	if err := json.Unmarshal(resource["attributes"], attributes); err != nil {
		return err
	}
	if meta != nil && present(resource, "meta") {
		if err := json.Unmarshal(resource["meta"], meta); err != nil {
			return err
		}
	}
	if relationships != nil && present(resource, "relationships") {
		return json.Unmarshal(resource["relationships"], relationships)
	}
	return nil
}

// document reads the top level of an answer: data, and meta and included when
// the caller wants them. A nil target is not read.
type document struct {
	data, meta, included any
	paging               string
}

func (d *document) UnmarshalJSON(b []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return err
	}
	if d.data != nil {
		if !present(top, "data") {
			return missingField("data")
		}
		if err := json.Unmarshal(top["data"], d.data); err != nil {
			return wrongShape("data", err)
		}
	}
	if d.meta != nil && present(top, "meta") {
		if err := json.Unmarshal(top["meta"], d.meta); err != nil {
			return wrongShape("meta", err)
		}
	}
	if d.paging != "" {
		if err := checkPageMeta(top, d.paging); err != nil {
			return err
		}
	}
	if d.included != nil && present(top, "included") {
		return wrongShape("included", json.Unmarshal(top["included"], d.included))
	}
	return nil
}

// wrongShape names the top-level field whose value is of the wrong JSON
// type, such as a data that should be a list and is an object. Such a field
// is as absent as a missing one. A wrong type deeper inside names its own field.
func wrongShape(field string, err error) error {
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &mismatch) && mismatch.Field == "" {
		return missingField(field)
	}
	return err
}
