package octonomy

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
)

// ListOptions carries the limit/offset paging controls shared by every list
// endpoint. Embed it in a resource's *ListParams. The server defaults to a limit
// of 50 and caps it at 200.
type ListOptions struct {
	Limit  int
	Offset int
}

func (o ListOptions) apply(q url.Values) {
	if o.Limit > 0 {
		q.Set("limit", strconv.Itoa(o.Limit))
	}
	if o.Offset > 0 {
		q.Set("offset", strconv.Itoa(o.Offset))
	}
}

// Pagination is the metadata block returned alongside every list response.
// Next and Previous are absolute URLs for the adjacent pages, or nil at an edge.
type Pagination struct {
	Limit    int     `json:"limit"`
	Offset   int     `json:"offset"`
	Count    int     `json:"count"`
	Next     *string `json:"next"`
	Previous *string `json:"previous"`
}

// The list envelope every Octonomy endpoint returns -- {"data": [...],
// "pagination": {...}} -- is declared once per resource on this line, as TagList
// (tags.go), VocabularyList (vocabularies.go), TagAliasList (aliases.go),
// ResourceTagList and TagResourceList (resources.go) and AuditLogList
// (audit.go), rather than once as a generic list type with a type parameter for
// the row, as main has. Type parameters need Go 1.18 and this line targets Go
// 1.13, so a new resource repeats the two-field struct instead of instantiating
// a shared one. Only the Data field differs; Pagination and ListOptions above
// carry no type parameter and so needed no such treatment.

// Page is one page of a list endpoint, as Each walks it.
//
// It stands where main's generic list type stood in main's Each at 5e40964: the
// page function returns a Page and Each hands each of its rows to the callback
// as an interface{}. Every list envelope above implements it, so a list
// method's result is returned from a page function as it is.
//
// Its one method is unexported, which keeps a caller from writing a Page of its
// own but does NOT seal the interface: a caller's struct that embeds a Page or
// one of the list types satisfies it by promotion. Each therefore accepts
// exactly the six list pointers above and refuses any other Page with an error
// (see pageRows), so a wrapper is a refusal rather than a panic. A page
// function in a test can still return a fake page: build one of the list
// types above from its exported Data and Pagination fields.
type Page interface {
	// contents returns the page's rows, each boxed as the VALUE type the list
	// holds (a Tag for a *TagList, never a *Tag), and a pointer to its
	// pagination block. A nil receiver returns (nil, nil): Each reads the nil
	// block as a typed nil, which an interface comparison with nil misses.
	//
	// A new list type implements it beside rows() -- doList's parameter type
	// embeds Page, so one that does not fails to compile there -- and joins
	// the case in pageRows, without which Each refuses it at runtime.
	// identityLists (transport_test.go) is held to the source, and
	// TestEach_HandsTheCallbackTheListsElementValue walks every type it names,
	// so a list type missing from pageRows fails there.
	contents() ([]interface{}, *Pagination)
}

// pageRows is the one place Each reads a Page, and it reads only the six list
// pointers this package declares. The unexported method does not keep other
// types out: a caller's
//
//	type wrapped struct{ octonomy.Page }
//
// satisfies Page by promotion, and calling contents through a wrapped{} whose
// Page is nil -- or through a nil *wrapped embedding a *TagList -- panics in
// this package, which never panics. A type switch over the concrete types
// dispatches only to their own nil-safe contents, and ok is false for
// everything else.
func pageRows(p Page) (rows []interface{}, pagination *Pagination, ok bool) {
	switch p.(type) {
	case *TagList, *VocabularyList, *TagAliasList, *ResourceTagList, *TagResourceList, *AuditLogList:
		rows, pagination = p.contents()
		return rows, pagination, true
	}
	return nil, nil, false
}

// Each walks every page of a list endpoint and calls fn once per item.
//
// IT ISSUES ONE HTTP REQUEST PER PAGE. A walk of 4,000 tags at the server's
// default page size is 80 round trips, not one. This package promises no hidden
// behavior, so the cost is in the name and stated here rather than buried:
// Each is a loop you did not have to write, not a bulk endpoint. Raise
// start.Limit to trade requests for response size -- the server's ceiling is
// 200, and it silently clamps anything larger.
//
// start seeds the walk. A zero ListOptions starts at the beginning with the
// server's default page size; set Offset to resume (see the return value) and
// Limit to choose the page size.
//
// page fetches one page. It receives the ListOptions Each has computed for that
// page and MUST pass them through to the list method, which is what advances
// the walk. Its result is a Page, which every list envelope this package
// declares implements, so a list method's (*TagList, error) is returned from it
// as it is:
//
//	offset, err := octonomy.Each(ctx, octonomy.ListOptions{Limit: 200},
//		func(ctx context.Context, o octonomy.ListOptions) (octonomy.Page, error) {
//			return client.Tags.List(ctx, &octonomy.TagListParams{
//				ListOptions:   o,
//				ApplicationID: octonomy.String("commerce"),
//			})
//		},
//		func(item interface{}) error {
//			tag, ok := item.(octonomy.Tag)
//			if !ok {
//				return fmt.Errorf("walk tags: got a %T", item)
//			}
//			fmt.Println(tag.Slug)
//			return nil
//		},
//	)
//
// A closure taking extra arguments is how the nested list routes are walked
// too -- Tags.ListAliases, Tags.ListResources, Resources.ListTags, and the
// ListAuditLogs pair all fit the same shape, with their positional ids captured
// from the enclosing scope.
//
// # The callback receives interface{}
//
// main's Each, at 5e40964, is generic -- one type parameter for the row, over
// its generic list type -- and hands fn a row of that type. Type parameters
// need Go 1.18, so on this line fn receives each row as an interface{} holding
// the list's element VALUE: a Tag for a *TagList, a Vocabulary for a
// *VocabularyList, a ResourceTag for a *ResourceTagList, never a pointer. Assert it back with the two-value form shown above. The one-value
// form, item.(octonomy.Tag), panics in your callback when the page function
// returns a different list type than the assertion names, and the two closures
// are easy to edit apart. A failed assertion returned as an error stops the
// walk like any other callback error, with the offset of the row it refused.
//
// # The returned offset
//
// Each returns start.Offset plus the number of items it successfully processed
// -- equivalently, the offset of the first item it did NOT process, which is
// what makes it a resume point. On a fetch failure that is the start of the
// page that failed; on a callback failure it is the failing item.
//
// The offset is meaningful even when the error is not: a walk that dies on page
// 40 of 100 hands back 39 pages of progress instead of discarding it.
//
// AN OFFSET IS A POSITION, NOT AN IDENTITY, so what a resume does with it is
// conditional on the drift below. Where the collection is totally ordered and
// unchanged, resuming re-delivers the item that failed rather than stepping
// over it. Where it is not -- anything written since, and on a server
// older than 3.2.1 the tags list even with nothing written -- that offset may
// address a different row, so a resume MAY retry the failed item and may just
// as well skip it.
//
// Neither at-least-once nor at-most-once is on offer, and a stable ORDER BY
// would not buy them either: a row inserted or removed BEFORE the offset shifts
// everything after it, deterministic sort or not. Ordering removes the separate
// hazard of an undefined result order, nothing more.
//
// A keyset cursor -- naming the last row seen instead of counting past it --
// removes the positional shift, but it is only ever as stable as the key it
// seeks on, and that varies by endpoint here. Vocabularies, aliases and (since
// server 3.2.1) tags sort on name and slug, both of which a caller can edit
// mid-walk: rename a row you already passed to something later and it comes
// round again; rename one ahead of you to something earlier and you never see
// it. Audit logs and assignments sort on a timestamp that is set once at insert
// and never updated, so a cursor over those really would be stable.
//
// Moot in any case, and not only because the server exposes no cursor (below):
// the list filters all narrow a set rather than resume from a position, so a
// caller cannot assemble a keyset walk on top of them either.
//
// Even on an immutable key a cursor gives continuity, not a consistent view of
// a moving collection. Only a SNAPSHOT gives that, and it is the server's to
// offer.
//
// IT IS ALSO NOT A POLLING CURSOR. Resuming from the offset a SUCCESSFUL walk
// returned is not a reliable way to find what has been created since: a new row
// sorting after the old tail does turn up there, but one sorting before it
// never will, and on a collection that shrank the offset simply points past the
// end. To see new items, walk again from the beginning.
//
// # Offset drift is real and is not solvable here
//
// The server pages by limit/offset and offers no cursor, so the window shifts
// under concurrent writes. A row that sorts before the current page pushes
// every later row one place right, and Each delivers one item twice; a row
// removed behind the cursor pulls them one place left, and Each never sees one.
//
// Deletion counts on every list. Assignments and resource tags are removed
// outright. Tags, vocabularies and aliases are only DEACTIVATED, which would
// look like a reprieve except that an unfiltered list returns active rows only
// -- so the row leaves the walked set either way.
//
// The sort order is PER ENDPOINT, not one rule. Vocabularies and tag aliases
// order by (name, slug, id), and so do tags SINCE SERVER 3.2.1 (before that they
// had no order at all -- see below); audit logs by (created_at DESC, id);
// assignments and resource tags by (assigned_at DESC, id).
//
// # The tags list was unordered before server 3.2.1, which was worse than drift
//
// THIS CAVEAT IS QUALIFIED BY SERVER VERSION RATHER THAN DELETED, and that is a
// decision rather than an oversight (octonomy-go#49). The SDK performs no
// version handshake -- nothing here can tell a fixed server from an unfixed one
// at runtime -- so a caller pointed at an older deployment still has the whole
// hazard, with no warning available except this one. Deleting the passage on
// the day the fix shipped would have been correct about the newest server and
// silently wrong about every other.
//
// Before server 3.2.1, GET /tags carried no ORDER BY. Its view annotates
// usage_count, which makes the query a GROUP BY, and Django drops a model's
// Meta.ordering from aggregate queries -- so Tag.Meta.ordering was dropped and
// the SQL ended at GROUP BY (verified against a running 3.1.0 server, where
// Django's own queryset.ordered reported false).
//
// LIMIT/OFFSET WITHOUT ORDER BY IS UNDEFINED. Each page is a separate query and
// the database is free to answer two of them in different orders, so a walk of
// such a tags list can repeat or miss rows WITH NO CONCURRENT WRITES AT ALL --
// reproduced upstream at 23 duplicated and 23 missed out of 100 rows. The order
// observed was usually stable while the rows were unchanged, because it fell
// out of one hash-aggregate plan; nothing promised that, and an ANALYZE, growth
// past work_mem or a planner version change was enough to alter it.
//
// Server 3.2.1 added the order it lacked (upstream octonomy#162): the list
// orders by (name, slug, id), and the id tiebreaker is what makes the chain
// total, since name and slug are both non-unique. Verified against a running
// 3.2.1 server by the same method that established the original claim --
// queryset.ordered now reports true, the emitted SQL ends at ORDER BY
// "tags"."name" ASC, "tags"."slug" ASC, "tags"."id" ASC, and both /api/v1 and
// /api/v2 answer from the one fixed view. main's
// TestIntegration_TagsListPagesInATotalOrder, at 5e40964, walks it one row per
// page against the pinned harness and pins the result; that test is not ported
// to this line (docs/compat-test-disposition.md).
//
// So AGAINST 3.2.1 AND NEWER the tags list is exactly as safe to walk as
// vocabularies and aliases, and no safer: ordering makes a FIXED result set
// page deterministically, it does not hand you a snapshot. Everything in
// "Offset drift is real" above still applies to it. AGAINST 3.2.0 AND OLDER,
// treat a tags walk as best-effort unless the filtered set fits in one page,
// where the question does not arise.
//
// # What a caller can actually do
//
// NO CLIENT CAN FIX EITHER PROBLEM. Re-reading a page cannot distinguish a
// shifted window from a changed one, and this package will not pretend
// otherwise by de-duplicating and calling it exactness. What does help:
//
//   - Narrow the walk with a filter that does not change while it runs
//     (ApplicationID, VocabularyID, Type), so the set is small -- and small
//     enough to fit one page is the only fully safe size on any list, since a
//     single request cannot drift against itself. On a pre-3.2.1 tags list that
//     is not merely the safest size but the only sound one.
//   - De-duplicate on ID. That is cheap and removes the double-delivery half.
//   - DETECT the other half, which is the part that leaves no trace: keep the
//     Pagination.Count from the first page and compare it with the number of
//     distinct IDs walked. Read it in ONE DIRECTION ONLY, and only for a
//     complete walk that started at offset 0 -- Count is the size of the whole
//     collection, not of the part still ahead, so a walk resumed at offset 100
//     of 150 legitimately sees 50 and is not short. Fewer distinct IDs than
//     Count proves rows were missed; equality proves nothing, since a
//     concurrent create and delete cancel out in the total. It recovers
//     nothing, but it turns one silent wrong answer into a known one.
//   - Walk when nothing is writing.
//
// Each never retries. A cancelled context is observed before the next callback
// rather than only at the next fetch, so a walk cancelled part-way through its
// final page still returns ctx.Err() and the offset reached.
func Each(
	ctx context.Context,
	start ListOptions,
	page func(context.Context, ListOptions) (Page, error),
	fn func(item interface{}) error,
) (int, error) {
	if page == nil {
		return start.Offset, errors.New("octonomy: Each: page function is nil")
	}
	if fn == nil {
		return start.Offset, errors.New("octonomy: Each: callback is nil")
	}
	if start.Offset < 0 {
		return 0, fmt.Errorf("octonomy: Each: start.Offset is %d, want >= 0", start.Offset)
	}
	if start.Limit < 0 {
		return start.Offset, fmt.Errorf("octonomy: Each: start.Limit is %d, want >= 0", start.Limit)
	}

	offset := start.Offset
	for {
		pageStart := offset
		p, err := page(ctx, ListOptions{Limit: start.Limit, Offset: pageStart})
		if err != nil {
			return pageStart, err
		}
		if p == nil {
			return pageStart, errors.New("octonomy: Each: page function returned a nil Page with no error")
		}
		rows, pagination, ok := pageRows(p)
		if !ok {
			return pageStart, fmt.Errorf("octonomy: Each: page function returned a %T, which is not one of this package's list types; return the list method's result itself", p)
		}
		// A typed nil -- a nil *TagList inside a non-nil Page -- is the shape
		// `return nil, nil` takes in a page function whose own variable is a
		// *TagList, and a p == nil test cannot see it. contents reports it as a
		// nil block rather than dereferencing the receiver.
		if pagination == nil {
			return pageStart, fmt.Errorf("octonomy: Each: page function returned a nil %T with no error", p)
		}

		// The server echoes the offset it actually served. If it does not match
		// the one Each asked for, the page function did not apply the Offset it
		// was handed -- the NON-TERMINATING misuse, the one that would re-fetch
		// this same page forever and deliver it again each time. Refuse instead
		// of looping.
		//
		// This catches only the non-terminating shape, and deliberately claims
		// no more. A dropped Limit is invisible here, and a page function that
		// ignores everything still passes on a walk that fits in one page --
		// where it also happens to be correct, since there was no second page
		// to advance to.
		if pagination.Offset != pageStart {
			return pageStart, fmt.Errorf(
				"octonomy: Each: page function ignored the ListOptions it was given: asked for offset %d, server served %d",
				pageStart, pagination.Offset)
		}

		for _, item := range rows {
			// Checked per item, not per page. Handing ctx to the page function
			// is not enough on the LAST page: there is no next fetch to notice
			// the cancellation, so a walk cancelled part-way through it would
			// deliver the rest of the page and return a nil error. A
			// non-blocking receive is cheap next to the request that fetched
			// the page.
			select {
			case <-ctx.Done():
				return offset, ctx.Err()
			default:
			}
			if err := fn(item); err != nil {
				return offset, err
			}
			offset++
		}

		// Two independent stop conditions, and both are load-bearing. Next is
		// the server's own end-of-collection signal. An empty page is the one
		// that guarantees termination regardless: without forward progress the
		// loop could not advance even if Next kept saying otherwise.
		if len(rows) == 0 || pagination.Next == nil {
			return offset, nil
		}
	}
}
