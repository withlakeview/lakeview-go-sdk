package lakeview

import "fmt"

// hiddenText stands in for a credential when a value is printed.
const hiddenText = "[hidden]"

// hidden returns what is printed in place of a credential. An empty one stays
// empty, so the output still tells a missing value from a set one.
func hidden(secret string) string {
	if secret == "" {
		return ""
	}
	return hiddenText
}

func hiddenPointer(secret *string) *string {
	if secret == nil {
		return nil
	}
	return Ptr(hidden(*secret))
}

// printHidden prints v, a copy whose credentials are already replaced, with
// the verb and flags the caller gave.
func printHidden(f fmt.State, verb rune, v any) {
	fmt.Fprintf(f, fmt.FormatString(f, verb), v)
}
