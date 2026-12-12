package lakeview

import "encoding/json"

// Nullable is a request field that can be left out, sent as a value or sent
// as null. The zero value leaves the field out; [Value] and [Null] give the
// other two.
type Nullable[T any] struct {
	value T
	state uint8 // 0 left out, 1 value, 2 null
}

// Value returns a field that is sent with v.
func Value[T any](v T) Nullable[T] { return Nullable[T]{value: v, state: 1} }

// Null returns a field that is sent as null, which clears it on the server.
func Null[T any]() Nullable[T] { return Nullable[T]{state: 2} }

// IsZero reports whether the field is left out of the request.
func (n Nullable[T]) IsZero() bool { return n.state == 0 }

// queryValue is what the field sends in a query string, where the word null
// stands for null, and whether it is sent at all.
func (n Nullable[T]) queryValue() (any, bool) {
	if n.state == 2 {
		return "null", true
	}
	return n.value, n.state == 1
}

// MarshalJSON writes the value, or null.
func (n Nullable[T]) MarshalJSON() ([]byte, error) {
	if n.state != 1 {
		return []byte("null"), nil
	}
	return json.Marshal(n.value)
}

// Dict is a JSON object with any keys. The API writes an empty one as [],
// which Dict reads as an empty map.
type Dict[V any] map[string]V

// UnmarshalJSON reads an object, or an empty array as no entries.
func (d *Dict[V]) UnmarshalJSON(b []byte) error {
	if string(b) == "[]" {
		*d = Dict[V]{}
		return nil
	}
	return json.Unmarshal(b, (*map[string]V)(d))
}
