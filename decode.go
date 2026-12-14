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

// decodeObject reads a JSON object into out, after checking that every field
// the API always sends is there.
func decodeObject(b []byte, out any, always ...string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(b, &object); err != nil {
		return err
	}
	for _, field := range always {
		if !present(object, field) {
			return &MissingFieldError{Field: field}
		}
	}
	return json.Unmarshal(b, out)
}

// decodeResource reads a JSON:API resource: its id into id, its attributes
// into attributes and, when the resource has them, its relationships.
func decodeResource(b []byte, id *string, attributes, relationships any, always ...string) error {
	var resource map[string]json.RawMessage
	if err := json.Unmarshal(b, &resource); err != nil {
		return err
	}
	if !present(resource, "id") {
		return &MissingFieldError{Field: "id"}
	}
	if err := json.Unmarshal(resource["id"], id); err != nil {
		return err
	}
	if !present(resource, "attributes") {
		return &MissingFieldError{Field: "attributes"}
	}
	if err := decodeObject(resource["attributes"], attributes, always...); err != nil {
		return err
	}
	if relationships != nil && present(resource, "relationships") {
		return json.Unmarshal(resource["relationships"], relationships)
	}
	return nil
}

// decodeResourceMeta reads the meta a JSON:API resource carries itself into
// meta, a pointer to a pointer that stays nil when the resource has none.
// always is set when the API always sends it.
func decodeResourceMeta(b []byte, meta any, always bool) error {
	var resource map[string]json.RawMessage
	if err := json.Unmarshal(b, &resource); err != nil {
		return err
	}
	if !present(resource, "meta") {
		if always {
			return &MissingFieldError{Field: "meta"}
		}
		return nil
	}
	return json.Unmarshal(resource["meta"], meta)
}

// document reads the top level of an answer: data, and meta and included when
// the caller wants them. A nil target is not read.
type document struct {
	data, meta, included any
	// metaAlways is set when the API always sends meta with this answer.
	metaAlways bool
}

func (d *document) UnmarshalJSON(b []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return err
	}
	if d.data != nil {
		if !present(top, "data") {
			return &MissingFieldError{Field: "data"}
		}
		if err := json.Unmarshal(top["data"], d.data); err != nil {
			return wrongShape("data", err)
		}
	}
	if d.meta != nil {
		if present(top, "meta") {
			if err := json.Unmarshal(top["meta"], d.meta); err != nil {
				return wrongShape("meta", err)
			}
		} else if d.metaAlways {
			return &MissingFieldError{Field: "meta"}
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
		return &MissingFieldError{Field: field}
	}
	return err
}

// costPreview reads the answer to a dry run, which carries only a cost estimate.
type costPreview struct {
	cost OperationCost
}

func (p *costPreview) UnmarshalJSON(b []byte) error {
	var meta struct {
		Cost *OperationCost `json:"cost"`
	}
	if err := (&document{meta: &meta, metaAlways: true}).UnmarshalJSON(b); err != nil {
		return err
	}
	if meta.Cost == nil {
		return &MissingFieldError{Field: "cost"}
	}
	p.cost = *meta.Cost
	return nil
}
