package lakeview

import (
	"context"
	"encoding/json"
	"iter"
)

// pagedListReads is how many times a page-numbered list is read from page 1
// before giving up on a list that keeps getting shorter.
const pagedListReads = 3

// listPages reads a page-numbered list whole and then hands out its items.
// It cannot hand them out page by page: a list that changes while it is read
// is read again from page 1, and an item seen twice is kept once.
func listPages[T any](ctx context.Context, c *Client, build func(page int) (*request, error), id func(T) string) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for read := 1; ; read++ {
			items, again, err := readPagesOnce(ctx, c, build, id, read == pagedListReads)
			if err != nil {
				var zero T
				yield(zero, err)
				return
			}
			if again {
				continue
			}
			for _, item := range items {
				if !yield(item, nil) {
					return
				}
			}
			return
		}
	}
}

func readPagesOnce[T any](ctx context.Context, c *Client, build func(page int) (*request, error), id func(T) string, lastRead bool) (items []T, again bool, err error) {
	place := map[string]int{}
	var kept []*T
	highestTotal, firstLastPage := -1, 0
	for page := 1; ; page++ {
		var data []T
		var meta map[string]json.RawMessage
		r, err := build(page)
		if err != nil {
			return nil, false, err
		}
		status, body, err := c.send(ctx, r)
		if err != nil {
			return nil, false, err
		}
		if err := json.Unmarshal(body, &document{data: &data, meta: &meta}); err != nil {
			return nil, false, readError(status, err)
		}
		lastPage, err := metaInt(meta, "last_page", status)
		if err != nil {
			return nil, false, err
		}
		total, err := metaInt(meta, "total", status)
		if err != nil {
			return nil, false, err
		}
		if page == 1 {
			firstLastPage = lastPage
		}
		if total < highestTotal {
			if lastRead {
				return nil, false, &Error{Kind: ErrListPaging, Detail: "the list kept getting shorter while its pages were read, so it cannot be read whole; ask for it again later", Retryable: true}
			}
			return nil, true, nil
		}
		highestTotal = total
		if len(data) == 0 && page < lastPage {
			return nil, false, &Error{Kind: ErrListPaging, Detail: "a page before the last one came back with no items, so the rest of the list cannot be read"}
		}
		for _, item := range data {
			// An item that moved to a later page while we read is kept where it was last seen.
			if at, seen := place[id(item)]; seen {
				kept[at] = nil
			}
			place[id(item)] = len(kept)
			kept = append(kept, &item)
		}
		if page >= lastPage {
			break
		}
		if page >= 2*firstLastPage {
			return nil, false, &Error{Kind: ErrListPaging, Detail: "the list kept growing while its pages were read, so it cannot be read whole; ask for it again later", Retryable: true}
		}
	}
	for _, item := range kept {
		if item != nil {
			items = append(items, *item)
		}
	}
	return items, false, nil
}

// A caller reading one page gets typed meta. A zero total is valid, so
// check the answer itself to tell it apart from a missing total.
func checkPageMeta(top map[string]json.RawMessage, paging string) error {
	if !present(top, "meta") {
		if paging == "cursor" {
			return missingField("next_cursor")
		}
		return missingField("last_page")
	}
	if paging == "pages" {
		var meta map[string]json.RawMessage
		if err := json.Unmarshal(top["meta"], &meta); err != nil {
			return err
		}
		for _, field := range []string{"last_page", "total"} {
			if !present(meta, field) {
				return missingField(field)
			}
		}
	}
	return nil
}

func metaInt(meta map[string]json.RawMessage, field string, status int) (int, error) {
	var value *int
	if json.Unmarshal(meta[field], &value) != nil || value == nil {
		return 0, readError(status, missingField(field))
	}
	return *value, nil
}

// listCursor reads a cursor list one page at a time, handing out each page's
// items before it asks for the next.
func listCursor[T any](ctx context.Context, c *Client, build func(cursor string) (*request, error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		fail := func(err error) {
			var zero T
			yield(zero, err)
		}
		cursor, followed := "", map[string]bool{}
		for {
			var data []T
			var meta map[string]json.RawMessage
			r, err := build(cursor)
			if err != nil {
				fail(err)
				return
			}
			status, body, err := c.send(ctx, r)
			if err != nil {
				fail(err)
				return
			}
			if err := json.Unmarshal(body, &document{data: &data, meta: &meta}); err != nil {
				fail(readError(status, err))
				return
			}
			raw, sent := meta["next_cursor"]
			var next *string
			if !sent || json.Unmarshal(raw, &next) != nil {
				fail(readError(status, missingField("next_cursor")))
				return
			}
			for _, item := range data {
				if !yield(item, nil) {
					return
				}
			}
			switch {
			case next == nil:
				return
			case *next == "":
				fail(&Error{Kind: ErrListPaging, Detail: "the server sent an empty next cursor, so the rest of the list cannot be read"})
				return
			case followed[*next]:
				fail(&Error{Kind: ErrListPaging, Detail: "the server sent a next cursor it had already sent, so reading on would never end"})
				return
			}
			followed[*next] = true
			cursor = *next
		}
	}
}
