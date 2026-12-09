# API mapping

How SDK methods map to Octonomy REST endpoints. The vendored specs are the reference for endpoints,
parameters, and field names; this page is the client-side view.

- [`openapi-v2.yaml`](openapi-v2.yaml) — `/api/v2`, server **3.2.2**. The default surface.
- [`openapi.yaml`](openapi.yaml) — `/api/v1`, server **3.2.2**. Both specs now track the same server
  release.

**One exception, and it is load-bearing: the vendored spec is wrong about response envelopes.** On
the versioned API surface the server wraps every payload under `data` — lists as
`{"data": [...], "pagination": {...}}` and single resources as `{"data": {...}}` — and the generated
spec documents neither. Where the two disagree the running server wins. See
[Responses](#responses).

**The health probes are outside that rule**, as they are outside `/api/<version>` itself: they answer
with a bare `{"status": "ok"}` and no envelope at all. See [Health probes](#health-probes).

## Base URL and headers

Path segments are escaped exactly once, so an id containing a space, `%`, or `#` addresses the
resource it names. That matters most on `/resources/{resource_type}/{resource_id}`, where the id is a
caller-chosen external identifier rather than a uuid and `ReplaceTags` is destructive.

**A resource id containing a `/` cannot be addressed at all**, however it is escaped. The server's
route is a Django `<str:resource_id>` converter, and WSGI hands it a path with `%2F` already decoded,
so the segment splits and nothing matches — probed against 3.1.0, an envelope-less `404`, which the
SDK surfaces as `IsUnexpectedStatus` rather than `IsNotFound`. The server's own validator accepts a
slash, so this is a gap between what Octonomy will **store** and what it will **route**: such a row
can be created through `Assignments.Create`, whose id travels in the body, and then never read back
through the `/resources` routes.

The client targets `Config.BaseURL + /api/<version>`, where the version comes from
`Config.APIVersion` and defaults to `APIV2`. Every request **on that versioned surface** carries:

| Header | Source | Required |
| ------ | ------ | -------- |
| `Authorization: Bearer <token>` | `Config.Token` | yes |
| `X-Tenant-ID` | `Config.TenantID` | yes |
| `X-Actor-ID` | `Config.ActorID` or `WithActor(...)` | no |
| `Accept: application/json` | always | — |
| `Content-Type: application/json` | requests with a body | — |
| `User-Agent` | `Config.UserAgent` (default `octonomy-go/<version>`) | — |
| `X-Namespace-Type` / `X-Namespace-ID` | `WithNamespace(...)` | no — **v2 only**, all-or-nothing |
| `X-Request-ID` | `WithRequestID(...)` | no — sent **only** when you supply one; the server mints `req_<uuid>` otherwise |

**That table describes the versioned API surface.** `/health/live` and `/health/ready` sit at the
server root, outside `/api/<version>`, and authenticate nobody, so the SDK sends them **no
`Authorization`, no `X-Tenant-ID`, no `X-Actor-ID`, and no namespace or request-id headers** — from a
fully configured `Client` just as from a credential-free one. They do still carry `Accept` and
`User-Agent`, which identify the client rather than authorize it. See
[Health probes](#health-probes).

## API version and namespace scoping

| Surface | Prefix | Namespace axis |
| ------- | ------ | -------------- |
| `APIV2` *(default)* | `/api/v2` | yes — merchant / sub-tenant partitions below the application |
| `APIV1` | `/api/v1` | no — global only; the server rejects namespace headers with `namespace_not_supported` |

Namespace is per-request (`WithNamespace`, `WithGlobalNamespace`) and has no `Config` field on
purpose: omitting the headers is a legal request that returns the **global** namespace with a `200`,
so a client-level default would silently mis-scope reads rather than fail.

| Option | Contributes | Applies to |
| ------ | ----------- | ---------- |
| `WithNamespace(type, id)` | `X-Namespace-Type` + `X-Namespace-ID` headers | v2 only; `global` is a reserved type |
| `WithGlobalNamespace()` | nothing (absence selects global) | any |
| `WithApplication(id)` | `application_id` query param | **bodyless requests only**; required on a namespaced one |
| `WithIncludeGlobal()` | `include_global=true` query param | v2 reads only |

**Application scope follows the body.** On a bodyless request (`GET`, `HEAD`, `DELETE`) the query
string is authoritative, so `WithApplication` is how you set it. On a `POST` or `PATCH` the **body**
is authoritative and `WithApplication` is refused: probed against 3.1.0, the query value persists on
a namespaced create but is **dropped** on a global one, and a body `application_id` beats the query
in both. Honoring the option there would silently produce a tenant-shared row for a caller who asked
for application scope. Write bodies carry `ApplicationID`, which is authoritative in every case.

`include_global` is a **query** parameter, not a header, and the server ignores it on writes; the SDK
refuses it there for the same reason.

### Rejected before the request is sent

The transport refuses these locally, with an error naming the SDK-level fix and no HTTP round trip:
a namespace on a v1 client, a half-set or reserved (`global`) namespace pair, a blank application id,
a namespaced **bodyless** request with no application, `WithIncludeGlobal` on a write, and
`WithIncludeGlobal` alongside `scope=merchant`.

"Bodyless" is the real criterion for that last one, not "read": on a GET, HEAD, or DELETE the query
string is the whole request, so the check is complete. A namespaced `POST`/`PATCH` is still sent —
its application may be a body field the transport cannot see without reflection, and the server
answers `403` naming the namespace grant if it truly is missing.

**Contradictory scope is refused, never resolved by precedence.** That covers `WithApplication`
against a `*ListParams` field, and either scope option against a second call to itself with a
different value — `WithApplication("a"), WithApplication("b")` is an error, not "b wins". Repeating
the same value is fine. The one legitimate override is `WithGlobalNamespace()`, which clears the
namespace so a later `WithNamespace` can set a new one; cancelling deliberately and contradicting
yourself are different acts.

The server rejects all but the last two by name too, so most of these are ergonomics rather than
correctness. The exceptions are the two `include_global` refusals, which the server does **not**
report: on a write it ignores the parameter, and on a `scope=merchant` resolution it discards it in
favor of the scope (`effective_resolution_scope` returns `include_global` false on that branch,
whatever the query said). Either way the caller asked for global rows, did not get them, and would
see no sign the option did nothing — so the SDK makes it loud.

### Response fields

**All seven** v2 response schemas that carry namespace identity have `NamespaceType` and
`NamespaceID` (`*string`, decode-only): `Tag`, `Vocabulary`, `TagAlias`, `Assignment`, `TagResource`,
`ResourceTag`, and `AuditLog`. Both are nil for a global row, and on every `/api/v1` response. They
are server-set from the `X-Namespace-*` headers and never accepted in a write body, so they appear on
no `*Create` / `*Update`. Scope is fixed at
creation: changing `application_id`, `namespace_type`, or `namespace_id` on a PATCH is a
`409 scope_immutable`.

Match it with `IsScopeImmutable`. It is deliberately **not** matched by `IsConflict`, which keys on
`conflict` — a fixed-scope refusal read as a duplicate slug sends a caller down a retry path that
cannot succeed. Re-create the row in the target scope instead; no payload adjustment makes the PATCH
work. `APIError.Details` names the offending fields, each mapped to its own message.

`TagAlias.TagID` is decode-only on the response but is not immutable: `TagAliasUpdate.TagID`
re-points an alias at a different tag, which is an ordinary edit rather than a scope change. The new
target must satisfy the same rules a create does — active, same tenant, and scope-compatible (an
application-specific tag takes aliases only in its own application, else `application_mismatch`; a
namespaced alias may target only a global or same-namespace tag). An inactive target is a plain
`validation_error`, not `inactive_tag`, which the server reserves for assignment.

## Scopes

Service tokens carry scopes enforced by the server: `tags:read`, `tags:write`, `audit:read`. Read
methods need `tags:read`; mutating methods need `tags:write`.

**`audit:read` is separate, and only the three audit routes need it.** A token granted `tags:read`
and `tags:write` but not `audit:read` reads and writes tags perfectly well and gets a `403 forbidden`
(`IsForbidden`) from `AuditLogs.List`, `Tags.ListAuditLogs`, and `Resources.ListAuditLogs` — never an
empty page. It is a token misconfiguration rather than a caller mistake, so retrying or narrowing the
filters will not help.

## Implemented

**This table is the only complete resource inventory for the SDK.** The README,
`architecture.md`, `roadmap.md`, and `versioning.md` link here rather than reproducing it — they name
individual resources, and occasionally a route, only where they are making some other point — so a
new method is added in one place. Every group the vendored contracts publish is implemented; paths are relative to
`BaseURL + /api/<version>` except the two health routes, which sit at the server root.

> **One machine-checked sibling.** [`contract-coverage.yaml`](contract-coverage.yaml) carries the
> same operations in a form `make contract-check` asserts on every pull request — each row naming the
> Go method that implements it, and failing when the vendored contract publishes something the file
> does not account for. It is the enforcement; this table is the explanation, with the request and
> response detail a YAML row has nowhere to put. Adding a method means editing both, and the gate
> fails if you skip the other one.

| SDK method | HTTP | Path |
| ---------- | ---- | ---- |
| `Vocabularies.Create` | POST | `/vocabularies` |
| `Vocabularies.Get` | GET | `/vocabularies/{id}` |
| `Vocabularies.List` | GET | `/vocabularies` |
| `Vocabularies.Update` | PATCH | `/vocabularies/{id}` |
| `Vocabularies.Delete` | DELETE | `/vocabularies/{id}` |
| `Tags.Create` | POST | `/tags` |
| `Tags.Get` | GET | `/tags/{id}` |
| `Tags.List` | GET | `/tags` |
| `Tags.Update` | PATCH | `/tags/{id}` |
| `Tags.Delete` | DELETE | `/tags/{id}` |
| `Tags.ListAliases` | GET | `/tags/{tag_id}/aliases` |
| `Aliases.Create` | POST | `/tag-aliases` |
| `Aliases.Get` | GET | `/tag-aliases/{id}` |
| `Aliases.List` | GET | `/tag-aliases` |
| `Aliases.Update` | PATCH | `/tag-aliases/{id}` |
| `Aliases.Delete` | DELETE | `/tag-aliases/{id}` |
| `Tags.Resolve` | GET | `/tag-resolution` |
| `Assignments.Create` | POST | `/tag-assignments` |
| `Assignments.Remove` | DELETE | `/tag-assignments` — **with a body** |
| `Assignments.BulkAssign` | POST | `/tag-assignments/bulk-assign` |
| `Assignments.BulkRemove` | POST | `/tag-assignments/bulk-remove` |
| `Resources.ListTags` | GET | `/resources/{resource_type}/{resource_id}/tags` |
| `Resources.ReplaceTags` | POST | `/resources/{resource_type}/{resource_id}/tags` |
| `Tags.ListResources` | GET | `/tags/{tag_id}/resources` |
| `AuditLogs.List` | GET | `/audit-logs` |
| `Tags.ListAuditLogs` | GET | `/tags/{tag_id}/audit-logs` |
| `Resources.ListAuditLogs` | GET | `/resources/{resource_type}/{resource_id}/audit-logs` |
| `Health.Live` | GET | `/health/live` — **server root, no `/api` prefix, no credentials** |
| `Health.Ready` | GET | `/health/ready` — **server root, no `/api` prefix, no credentials** |

### Update bodies

**A PATCH sends only the fields you set, and each one replaces rather than merges.** A field the
server never sees is a column it leaves alone; nothing is deep-merged, so setting `Metadata`
replaces the whole stored object rather than adding keys to it.

Every field of `TagUpdate`, `VocabularyUpdate`, and `TagAliasUpdate` is an `octonomy.Optional[T]`,
which says one of **three** things:

```go
octonomy.TagUpdate{Name: octonomy.Set("Autumn")}       // {"name":"Autumn"}    — set it
octonomy.TagUpdate{ParentID: octonomy.Null[string]()}  // {"parent_id":null}   — clear it
octonomy.TagUpdate{}                                   // {}                   — touch nothing
```

Read one back with `Get`, and tell the other two apart with `IsZero` (omitted) and `IsNull`:

```go
if id, ok := update.ParentID.Get(); ok {
	// the PATCH will set parent_id to id
} else if update.ParentID.IsNull() {
	// the PATCH will clear it
}
```

**Why three states and not a pointer.** Every optional field used to be a `*T` with `omitempty`,
where `nil` meant "leave this one alone". That spends the pointer's one spare state on
absent-versus-set and leaves nothing to say `null` with, so **a caller could not un-nest a tag,
detach it from a vocabulary, or remove a description at all** — the request was inexpressible rather
than awkward ([#64](https://github.com/octoverse-id/octonomy-go/issues/64)). Nothing about the old
shape was a lie; what was missing was a way to say the third thing. The field tag is `omitzero`
(Go 1.24), not `omitempty`, because `omitempty` never omits a struct.

#### Which nulls the server accepts

The vendored v2 contract marks seven properties `nullable: true` across the three patch schemas.
Three of the seven are `application_id`, which every resource refuses as a scope change, so the
**reachable** set is four. Verified live, one PATCH per row, re-reading the row after each:

| Field | `Null[T]()` | |
| ----- | ----------- | --- |
| `TagUpdate.ParentID` | `200` | link cleared |
| `TagUpdate.VocabularyID` | `200` | link cleared |
| `TagUpdate.Description` | `200` | cleared to null |
| `VocabularyUpdate.Description` | `200` | cleared to null |
| `*Update.ApplicationID` | `409` *or* `200` | `scope_immutable` when the row **has** an application; a no-op that clears nothing when it is already tenant-shared — see below |
| everything else | `400` | `validation_error`: "This field may not be null." |

`TagAliasUpdate` has **no** clearable field: `application_id` is its only nullable property, and
nulling it clears nothing either way.

A null `ApplicationID` on a row that is **already** tenant-shared answers `200` — the server refuses
a scope *change*, not the literal null, so the no-op case passes. That is not permission to clear
one.

The SDK refuses none of these locally. Which fields are nullable is a server rule; re-running server
validation in the client is out of bounds here, and the server names the offending field in
`APIError.Details`.

#### Metadata is emptied with `Set`, never with `Null`

```go
octonomy.TagUpdate{Metadata: octonomy.Set(octonomy.Metadata{"team": "growth"})} // replaces the object
octonomy.TagUpdate{Metadata: octonomy.Set(octonomy.Metadata{})}                 // sends {} — empties it
octonomy.TagUpdate{}                                                            // omits the key
```

`metadata` is **not** nullable on any of the three patch serializers — `"metadata": null` is a `400`
— so `octonomy.Null[octonomy.Metadata]()` compiles and is always refused. `Set` of a *nil* map
(`var m octonomy.Metadata; octonomy.Set(m)`) encodes as `null` and is refused the same way; write
`Set(octonomy.Metadata{})`.

This field is what [#37](https://github.com/octoverse-id/octonomy-go/issues/37) was about. `Metadata`
is `map[string]any`, and `encoding/json` counts a zero-length map as empty under `omitempty`, so
while the field was a plain map `Metadata{}` sent **no** `metadata` key at all and a caller asking to
clear the object got a 200 with the old object still in place and no error. `omitzero` cannot repeat
that: it consults `Optional.IsZero`, which reports which of the three states the field is in and
never inspects the payload, so an empty map that was `Set` explicitly still goes out.

The server supports the empty: `metadata` is a plain optional JSON field on all three patch
serializers, and `{}` sets the stored object to `{}`.

### List parameters

`TagListParams` exposes the full server filter set: `application_id`, `include_shared`, `is_active`,
`parent_id`, `q` (as `Query`), `slug`, `type`, `vocabulary_id`, plus `Limit`/`Offset` from the embedded
`ListOptions`. `VocabularyListParams` exposes `application_id`, `include_shared`, `is_active`,
`q` (as `Query`), `slug`, and paging — it was missing the `q`/`slug` pair until
[#36](https://github.com/octoverse-id/octonomy-go/issues/36), which is why older code pages the
whole list to find a vocabulary by slug. `TagAliasListParams` exposes `application_id`,
`include_shared`, `is_active`, `q` (as `Query`), `slug`, `tag_id`, and paging.

**`slug` is an exact match and `q` is not.** On all three lists the server matches `slug` exactly
and reads `q` as a case-insensitive substring of the name *or* the slug, so `q` is the search box
and `slug` is the lookup.

**`is_active` absent means active rows only.** The server applies that default on the tag, vocabulary,
and alias lists alike, so a nil `IsActive` is not "every row". Since `Delete` is deactivation,
`IsActive: octonomy.Bool(false)` is how you find deleted ones.

### Resolution parameters

`Tags.Resolve` is not a list, so `TagResolveParams` embeds no `ListOptions`. It carries
`ApplicationID`, `Type`, and `Scope`; the required `slug` is a positional argument. `ApplicationID`
both filters and **orders** — with it set, a row in that application outranks a tenant-shared one
carrying the same slug.

`Scope` is typed (`ResolutionScopeGlobal`, `ResolutionScopeMerchant`), not a free string: the spec
describes it as a bare `string` while the server accepts exactly two values. An unset `Scope` is
omitted rather than sent empty.

**`Scope` is documented on both surfaces, and is sent on both.** The vendored `openapi.yaml` carries
it on `GET /api/v1/tag-resolution` as of the `3.1.1` refresh; it was absent only while that file was
pinned at server `1.0.0`, which predates the parameter. Sending it on v1 was already correct against
a running server — probed against 3.1.0, the v1 route validates it by name, rejecting
`scope=merchant` on a global request and an unknown value with `Use 'global' or 'merchant'` — and the
refreshed spec now says so. Gating it to `APIV2` would have refused a call every current deployment
supports: the SDK has no version handshake, so it cannot tell a 1.0-era v1 server from a 3.1 one.
Against a server old enough to predate the parameter it is dropped like any unknown query parameter,
which is the exposure every post-`1.0.0` addition shares.

**`global` is legal here and reserved elsewhere.** As a *scope* it pins the tenant-shared namespace;
as an `X-Namespace-Type` it is refused (see `WithNamespace`). `ResolutionScopeMerchant` resolves
inside the request's own namespace, so the SDK refuses it locally on a request that has none —
`checkScopeCoherence` already carried that guard, and this endpoint is the first to reach it from a
resource method. `ResolutionScopeGlobal` needs no namespace, and from a namespaced request it does
not need `WithIncludeGlobal` either: the server adds the global namespace to the authorized set for
**this route only** when it sees `scope=global`, deliberately not treating the parameter as a general
alias for `include_global`. Passing both anyway is redundant, not contradictory, and is allowed.

**`WithIncludeGlobal` with `ResolutionScopeMerchant` is refused**, though — they ask for opposite
things, and the server resolves the conflict silently in favor of the scope rather than reporting it.
Drop one: omit the option to stay inside the namespace, or omit the merchant scope to let global rows
back in.

**The two alias list routes take different parameter sets, on purpose.** `Aliases.List` takes
`TagAliasListParams` (eight filters); `Tags.ListAliases` takes `TagListAliasesParams`, which carries
only the five the contract documents for `GET /tags/{tag_id}/aliases` — `application_id`,
`include_shared`, `is_active`, and paging. One server function backs both routes, so `q` and `slug`
would in fact be honored on the nested one; exposing them would put this SDK ahead of the published
contract on a route the server is free to narrow, and is the kind of divergence the drift gate (#18)
exists to catch. `tag_id` has no meaning there at all — the path names the tag.

## Assignments

Assignments are the one group where the vendored spec is wrong about **two** response shapes, and
where three request shapes differ from every other resource. All four calls carry their payload in
the body, so `WithApplication` is refused on all of them — each write struct names its own
`ApplicationID`, which is authoritative.

| Call | Shape worth knowing |
| ---- | ------------------- |
| `Create` | Idempotent. Re-assigning returns the existing row with `200` rather than `201`, and is not an error. Name the tag with **exactly one** of `TagID`, `AliasID`, `AliasSlug`. |
| `Remove` | A `DELETE` **carrying a JSON body** — the row has no id route, so the four body fields identify it. Removing what is not there is a `204`. |
| `BulkAssign` | All or nothing; one unknown id fails the whole call. Takes `TagIDs`, `AliasSlugs`, or both. |
| `BulkRemove` | A **`POST`**, not a `DELETE`. Canonical tag ids only — no alias form. Tolerates ids that match nothing. |

`Assignment.ApplicationID` is a plain `string` rather than the `*string` the other models carry: an
assignment is always application-scoped, so there is no tenant-shared case to represent. `Remove`
deletes the row outright — the exception to Octonomy's deactivate-don't-delete rule, since an
assignment is a link and an inactive link is an absent one.

**The two bulk responses are composites, and `openapi-v2.yaml` describes neither correctly.** It
claims `bulk-assign` returns a bare array and documents *no schema at all* for `bulk-remove`. Probed
against a running 3.1.0 server:

```
POST /tag-assignments/bulk-assign
  {"data":{"created":1,"existing":0,"skipped":0,"assignments":[{...}]}}

POST /tag-assignments/bulk-remove
  {"data":{"removed":1}}
```

A `[]Assignment` decoder written from the spec returns an empty slice and a nil error against that
body — #32 in a new place — so both go through `doData` with a result struct, and the envelope
assertion is what catches a mis-routed decode.

**The bulk results require their keys.** `doData` requires the `data` envelope to hold an object that
decodes to a resource with a real identity, which is the right line for a resource: past that, a
zero-valued `Assignment` has an empty `ID` and nobody reads it as an answer. A composite of counters
is different — `created: 0, existing: 0` with no rows is an ordinary result,
and `removed: 0` is the most common answer bulk remove gives — so a body whose keys the server renamed
would be read as "nothing needed doing" instead of as the contract break it is. A missing `created`,
`existing`, `assignments`, or `removed` is therefore an error. `Skipped` is exempt (it is vestigial),
and a present-but-null `assignments` normalizes to an empty non-nil slice, as `doList` does for a null
page.

`BulkAssignResult.Skipped` is **always zero** on 3.1.x and exists only because the server emits it.
Nothing is skipped because nothing is tolerated: an unknown tag id fails the entire call, and an id
outside the request's namespace is reported identically to one that exists nowhere, so the response
cannot be used to probe for tags the caller may not read. Both bulk calls cap at the deployment's
`MAX_BULK_TAGS`, 200 by default.

## Resource tags

The resource's side of tagging. `ResourceTag` is a tag as seen **from** a resource, with the `Tag`
nested whole; `TagResource` is a resource as seen **from** a tag. Both carry the namespace pair.

**`ReplaceTags` replaces — it does not merge.** Every tag on the resource and absent from the request
is removed. To add a tag, read the current set and send the union. And **an empty replace is legal**:
`ResourceReplace` with no `TagIDs` and no `AliasSlugs` clears every tag, returning `Created: 0` with
`Removed` equal to what was there. That is a deliberate difference from `BulkAssign`, which refuses an
empty request — so an empty slice arriving from a filter that matched nothing wipes the resource
silently and successfully. The whole operation is atomic and shares one `operation_id` across every
event it emits.

`ResourceReplace` carries no `ResourceType` or `ResourceID` even though the contract lists them: they
come from the path, and the server overwrites whatever a body sends.

**The replace response is a third composite, and the spec is wrong about it twice.** It claims a bare
array *and* claims the elements are `ResourceTag`. Probed against a running 3.1.0 server:

```
POST /resources/cart/{id}/tags
  {"data":{"created":1,"removed":0,"tags":[{"id":"…","slug":"…","usage_count":1,…}]}}
```

Those are **`Tag`** values — no `assignment_id`, no `assigned_at`. A client written from the spec
decodes an empty slice and a nil error; one that fixed only the envelope decodes tags with every field
empty. `ResourceReplaceResult` therefore requires `created`, `removed`, and `tags`, on the same
reasoning as the bulk results: zero is an ordinary answer, so a renamed key would read as "nothing
needed changing".

| Call | Shape worth knowing |
| ---- | ------------------- |
| `ListTags` | `ApplicationID` is **required** — the only list in this SDK where that holds. Supply it in the params or with `WithApplication`. |
| `ReplaceTags` | Full replace. Empty request clears the resource. Body carries the application, so `WithApplication` is refused. |
| `Tags.ListResources` | `ApplicationID` optional here; unset spans every application the caller can see. |

`ResourceListTagsParams.IncludeInactive` is **not** the `is_active` filter the tag and alias lists
take — different parameter, different polarity. Nil means active-only; `true` *widens* to include
deactivated tags. There is no way to ask for deactivated tags alone.

## Audit logs

Octonomy's append-only mutation history, written by the server as a side effect of the mutation each
row describes. **List-only, on all three routes: no `Get`, no writes, and no `/audit-logs/{id}`** —
a single row is reached by filtering the collection. Every route needs `audit:read` (see
[Scopes](#scopes)).

Rows arrive **newest first** (`created_at` descending, `id` as a stable tiebreak), so offset paging
walks backwards through history.

| Call | Filters |
| ---- | ------- |
| `AuditLogs.List` | the full set: `action`, `actor_id`, `application_id`, `entity_id`, `entity_type`, `operation_id`, `resource_id`, `resource_type`, `tag_id` |
| `Tags.ListAuditLogs` | `action`, `actor_id`, `application_id`, `operation_id` |
| `Resources.ListAuditLogs` | `action`, `actor_id`, `application_id`, `operation_id` |

The two nested routes take narrower params types than the collection, matching what the contract
documents for each — as `TagListAliasesParams` does against `TagAliasListParams`. One filter function
serves all three routes on server 3.1.x, so `entity_type` would be honored on the tag route too;
exposing it would put the SDK ahead of the published contract on a route the server is free to
narrow. Every filter is an **exact match**, they combine with AND, and the server ignores one set to
the empty string.

**`EntityType` and `Action` are spelled differently for assignments.** The entity is
`tag_assignment` while its actions are `assignment.created` and `assignment.removed`; the other three
agree with themselves (`tag` / `tag.*`, `tag_alias` / `tag_alias.*`, `vocabulary` / `vocabulary.*`).
Since both are exact-match filters, `EntityType: octonomy.String("assignment")` returns an empty page
rather than an error.

**`OperationID` is the field that makes a multi-row mutation reconstructable.** `Resources.ReplaceTags`
and both bulk calls write one row per assignment they touch, all sharing an operation id, so the
removals and additions of a single replace read as one act rather than as unrelated churn. Read any
row of an operation, then list by its `OperationID` for the rest. `RequestID` correlates a row with
the one HTTP request that produced it, and with `APIError.RequestID` for a request that failed. The
server mints `req_<uuid>` when the caller sends none; pass `WithRequestID` to supply your own and
join the row to your service's logs ([#5](https://github.com/octoverse-id/octonomy-go/issues/5)).
The SDK never mints one for you — see the request-correlation section of the README for why, and for
the 100-character ceiling the server's column imposes.

**`Changes` is `Metadata` — an open object — and it has to be.** The contract gives the field no type
at all. What the server writes is `{"before": {…}, "after": {…}}`: a create carries `after` alone, an
update carries the changed fields on both sides. But a `tag.deactivated` that cascaded to aliases adds
a third key, `cascaded_alias_ids`, whose value is an **array**:

```json
{"before": {"is_active": true}, "after": {"is_active": false}, "cascaded_alias_ids": ["…", "…"]}
```

A `Before`/`After` struct would drop that silently, and a `map[string]Metadata` would fail to decode
the row and take the whole page with it, since one bad element fails the list. So callers read
`log.Changes["after"].(map[string]any)`.

**An unknown tag or resource is an empty page here, not a `404`.** These routes filter the audit table
by `tag_id` or by `(resource_type, resource_id)` and never load the entity, so a row that never
existed, one that was deactivated, and one outside the request's namespace all answer `200` with no
rows — unlike every other `/tags/{id}` route. Only a `tagID` that is not a uuid fails, and it fails at
the server's router: an envelope-less `404` that surfaces as `IsUnexpectedStatus`.

On `/api/v2`, audit reads are **namespace-filtered and global rows fail closed**. A namespaced read
(`WithNamespace`) returns that namespace's rows and no global ones; `WithIncludeGlobal` asks for both,
and only widens what the request *asks* for — a token holding an exact merchant grant with no global
authority still sees none, silently absent rather than as an error. A global request sees global rows
only. There is no way to read across namespaces in one call.

## Health probes

Liveness and readiness, and **the one group that is outside the API surface in three ways at once**:
the routes sit at the server root rather than under `/api/<version>`, they authenticate nobody, and
their body is a bare `{"status": "ok"}` with **no `data` envelope**. They are the natural readiness
check for anything embedding Octonomy.

| Call | HTTP | Answers |
| ---- | ---- | ------- |
| `Health.Live` | `GET /health/live` | `200 {"status": "ok"}`, unconditionally — the process is up |
| `Health.Ready` | `GET /health/ready` | `200 {"status": "ok"}`, or its not-ready `503 {"status": "unavailable"}` |

**How promptly `Ready` goes false depends on the server.** Since server 3.2.2 the probe checks the
database on every call by running `SELECT 1`, so once the database is gone a probe no longer answers
`200` off a stale pooled connection. Typically it answers `503`; a check that hangs instead can leave
the caller with no answer before its deadline, which the SDK reports as `ErrUnreachable`. A `200`
says no more than that the database answered: `SELECT 1` reads no table, so a server whose database
was never migrated reports ready too. Before 3.2.2, a worker reusing a pooled connection could keep
answering `200` for up to 60 seconds after the database went away, and a dead connection could escape
as a bare `500`. The SDK reports that `500` as `CodeUnexpectedStatus`, not `IsNotReady`, because no
status body comes with it ([upstream octonomy#177](https://github.com/octoverse-id/octonomy/issues/177)).

**Two entry points, one code path.** `New` requires a `Token` and a `TenantID`, so a caller with
neither could not construct a client at all in order to reach an endpoint that needs neither —
`NewHealthClient` is the credential-free constructor that fixes it:

```go
probe, err := octonomy.NewHealthClient("https://octonomy.example.com",
	octonomy.WithHealthHTTPClient(&http.Client{Timeout: 2 * time.Second})) // usually what a probe loop wants
st, err := probe.Health.Ready(ctx)
```

A caller who already holds a full `client` reaches the same code through `client.Health.Ready(ctx)`:
same path, same method, and the same credential behavior — the token is not sent to a route that does
not authenticate. The one header that can differ between the two entry points is `User-Agent`, since
`Config.UserAgent` and `WithHealthUserAgent` are set independently; leave both at their defaults and
the requests are byte-for-byte identical. A `HealthClient` exposes `Health` and nothing else, and the transport refuses a
credential-free client outright rather than sending a blank `Authorization` header.

`Live` and `Ready` take **no** `RequestOption`, and the option set splits in two on why.
`WithNamespace`, `WithApplication`, `WithIncludeGlobal`, and `WithActor` are scoping or attribution
knobs for the versioned, tenant-scoped API, and none of them means anything on a route with no
tenant; accepting and ignoring them would be exactly the silent no-op the SDK refuses elsewhere.

`WithRequestID` is the one that *would* do something, and it is excluded anyway. The server's request
middleware runs on these routes too — probed against 3.1.0, `/health/ready` echoes a caller-supplied
`X-Request-ID` back and mints one when there is none. But a probe mutates nothing, so it writes no
audit row and emits no event, and its non-2xx carries `{"status": …}` rather than the error envelope:
of the four sinks that make a correlation id worth sending, a probe reaches only the server's log
line. Options on that path would cost the identical-request property above, which is what lets both
entry points share one code path and one test suite.

### Unreachable and unready are different failures

They mean different things operationally — *wait and re-probe* versus *look for the process* — so the
SDK never collapses them into one error:

```go
st, err := probe.Health.Ready(ctx)
switch {
case err == nil:
	// ready; st.Status is the server's own word ("ok")
case octonomy.IsNotReady(err):
	// answered, and said it cannot serve: back off and re-probe.
	// AsAPIError(err).Details["status"] carries the server's word.
case errors.Is(err, octonomy.ErrUnreachable):
	// no response at all — refused, DNS, TLS, timeout, cancelled context
default:
	// everything else — a gateway's error page, say, or a bare 500
}
```

| Outcome | What arrived | Result |
| ------- | ------------ | ------ |
| Ready | 2xx + `{"status": …}` | `*HealthStatus`, nil error |
| Not ready | non-2xx + `{"status": …}` | `*APIError`, `not_ready`, `IsNotReady` |
| Not a probe answer | non-2xx, other body | `*APIError`, `CodeUnexpectedStatus` |
| No answer | nothing | `errors.Is(err, ErrUnreachable)`, **no** `*APIError` |
| 2xx with no `status` | 2xx, other body | an error, never a zero-valued `HealthStatus` |

**`not_ready` is not the status-to-code mapping [`CodeUnexpectedStatus`](#responses-with-no-error-envelope)
exists to forbid.** That rule bans *inferring* a code from an HTTP status the SDK did not generate.
Nothing is inferred here: the code is established by the health view's own `{"status": …}` payload,
which is as much a server-authored body as `{"error": {…}}` is. A 503 whose body is an HTML error
page is classified as `CodeUnexpectedStatus` exactly as it would be anywhere else — which is what
keeps "the application says it is unready" apart from "a load balancer answered because nothing is
behind it". The server never sends the string `not_ready`; it is the SDK's name for a state the
server expresses as a status plus a body.

`ErrUnreachable` is not health-specific: **every** call in this package wraps it around a request
that got no response, so `errors.Is(err, octonomy.ErrUnreachable)` distinguishes "the server never
answered" from "the server answered and said no" on any method. The cause survives the wrap, so
`errors.Is(err, context.DeadlineExceeded)` still works alongside it.

## Responses

Every 2xx **on the versioned API** that carries a payload is wrapped in a `data` envelope; the health
probes, outside `/api/<version>`, are the exception and carry none. The SDK unwraps it for you; the
wire column is what the server actually sends.

| Call | On the wire | You get |
| ---- | ----------- | ------- |
| Single resource (`Create`/`Get`/`Update`) | `{"data": {...}}` | the resource — `*Tag`, `*Vocabulary`, `*TagAlias`, `*Assignment` |
| Composite (`Tags.Resolve`) | `{"data": {...}}` | `*TagResolution` — a payload, not a resource |
| Composite (`Assignments.BulkAssign`) | `{"data": {"created", "existing", "skipped", "assignments"}}` | `*BulkAssignResult` |
| Composite (`Assignments.BulkRemove`) | `{"data": {"removed"}}` | `*BulkRemoveResult` |
| Composite (`Resources.ReplaceTags`) | `{"data": {"created", "removed", "tags"}}` | `*ResourceReplaceResult` — `tags` are `Tag`, not `ResourceTag` |
| List | `{"data": [...], "pagination": {...}}` | `*List[T]` |
| Delete | `204`, no body | `error` only (deactivation on the server) |
| Error | `{"error": {"code", "message", "details", "request_id"}}` | `*APIError` |
| Health probe | `{"status": "ok"}` — **no envelope** | `*HealthStatus` ([above](#health-probes)) |

`Pagination` carries `limit`, `offset`, `count`, `next`, and `previous`. `count` is the **total**
across all pages, not the size of this one; `next` is nil exactly on the last page; and the server
echoes back the `offset` and the **clamped** `limit` it actually served (ask for 500 and you get
200).

`octonomy.Each` **reads** two of those: `next` to stop, and the echoed `offset` to catch a page
function that dropped the `ListOptions` it was handed instead of looping on it forever. It never
reads `count` or the echoed `limit` — but the clamp is why it advances by the number of items that
*arrived* rather than by the `Limit` it asked for, and `count` is what a caller needs in order to
detect a short walk — one-way, and only for a complete walk from offset 0, since `count` is the size
of the whole collection rather than of the part still ahead. All four are asserted against a real
server in `integration_test.go`.

**Ordering is per endpoint.** Vocabularies and tag aliases order by `(name, slug, id)`; tags by the
same chain **from server 3.2.1**, and by nothing at all before it (below); audit logs by
`(created_at DESC, id)`; assignments and resource tags by `(assigned_at DESC, id)`.

**`GET /tags` had no ordering at all before server 3.2.1**, and the caveat is *version-qualified
rather than removed* ([#49](https://github.com/octoverse-id/octonomy-go/issues/49)) — the same shape
as the `Scope`-on-`/api/v1` note above, and for the same reason: the SDK does no version handshake,
so it cannot tell which server a caller is pointed at. The list annotates `usage_count`, which makes
the query a `GROUP BY`, and Django drops `Meta.ordering` from aggregate queries, so `Tag.Meta.ordering`
was silently dropped — the emitted SQL ended at `GROUP BY` and Django's own `queryset.ordered`
reported false. `LIMIT`/`OFFSET` over an unordered query is undefined, so paging it could repeat or
miss rows even with no concurrent writes; upstream reproduced 23 duplicated and 23 missed out of 100.

[Server 3.2.1](https://github.com/octoverse-id/octonomy/issues/162) adds the explicit
`order_by("name", "slug", "id")` after the annotation, on the one view both `/api/v1` and `/api/v2`
route to, and re-arms Django's `UnorderedObjectListWarning` on DRF's slicing path so a future
unordered list fails the server's CI instead of shipping. Re-verified here against a running 3.2.1
container: `queryset.ordered` is `true`, the statement ends at
`ORDER BY "tags"."name" ASC, "tags"."slug" ASC, "tags"."id" ASC`, and a one-row-per-page walk of a
fixture whose name, slug and insertion order all disagree returns the same sequence as a single-page
read, with nothing repeated and nothing missed.

| Server | Walking `GET /tags` |
| ------ | ------------------- |
| **≤ 3.2.0** | Best-effort. Rows can repeat or vanish with **no concurrent writes**. Safe only if the filtered set fits one page |
| **≥ 3.2.1** | Same as vocabularies and aliases: a **fixed** result set pages deterministically, and ordinary offset drift still applies to a changing one |

The `≥ 3.2.1` row is the whole guarantee: an `ORDER BY` makes a fixed set deterministic, it does not
give a snapshot. A row inserted, renamed or deactivated mid-walk still shifts every later offset, and
since `name` and `slug` are both mutable a cursor would not settle it either. There is no cursor
parameter on any list, and the filters narrow a set rather than resume from a position, so one cannot
be assembled client-side.

**Quiescing writes is the only way to *guarantee* a complete walk.** A walk under concurrent writes
may happen to be complete; nothing tells you whether it was. Re-walking and unioning by id *reduces*
the risk without removing it — a row created and then deactivated between the two walks is absent
from both, and so is one deactivated ahead of the first walk's cursor and never reactivated. A
`count` that matches proves nothing either, since one create and one delete cancel out in the total.
A `count` **mismatch** is the one-directional signal that the list drifted under you; treat it as
proof you must re-walk, and never treat its absence as proof you need not.

A 2xx whose **envelope** does not match the shape above is an error, never a zero value. Decoding a
wrapped body straight into a `*Tag` yields an empty struct with a nil error, and an unexpected list
shape is indistinguishable from an empty page — so the client rejects both instead of returning
something that looks like data. A missing `data` key, a null `data` where a resource was expected, an
empty body, and a list with no usable `pagination` block are all errors. An empty page
(`"data": []`, or `"data": null`) is not: it decodes to an empty non-nil slice either way.

**The guarantee reaches one level into the envelope.** A `data` object that is empty (`{}`), null, or
not an object is an error, and so is such an element inside a list page or inside a composite's array
of rows — `{"data": [null]}` and `{"data": {"assignments": [{}]}}` included. Each would otherwise
hand back a zero-valued resource with a nil error, and only the id makes that obvious: an empty
`Slug`, a nil `Metadata`, or an `AssignedAt.IsZero()` reads as a plausible value
([#40](https://github.com/octoverse-id/octonomy-go/issues/40)). Errors on a list element name its
index, since nothing else in the response points at the bad row.

**Every decoded model must also carry its identity.** A non-empty object is still a well-formed one:
`{"data": {"id": null}}` and `{"data": {"identifier": "tag_1"}}` both decode to a blank resource with
a nil error, because `encoding/json` ignores a null for a string field and skips unknown keys. So
each model names the field that identifies its row — `id` everywhere except `assignment_id` on
`ResourceTag` and `resource_id` on `TagResource` — and a blank one after a successful decode is an
error naming the field. Two models also name a nested resource, because the contracts mark it
required and the route exists to deliver it: `ResourceTag.tag.id` (a resource tag hands back the tag
inline rather than an id to look up) and `TagResolution.tag.id`. The lists come from the vendored
schemas' `required:` entries.

It stops short of requiring every field a resource documents. That is the server's validation, not
the client's, and a contract that added a required field would otherwise break this SDK on a response
it can read perfectly well; a drift against the published schema is the gate's job
([#18](https://github.com/octoverse-id/octonomy-go/issues/18)), from the other side.

The composites are the exception, and require their keys on decode: `BulkAssignResult`,
`BulkRemoveResult`, `ResourceReplaceResult`, and `TagResolution` carry no id of their own, so nothing
about them looks wrong when they arrive blank — see the reason given [above](#assignments).

## Error codes

| Code | Status | Helper |
| ---- | ------ | ------ |
| `validation_error` | 400 | `IsValidation` |
| `authentication_required` | 401 | `IsAuthError` |
| `forbidden` | 403 | `IsForbidden` |
| `not_found` | 404 | `IsNotFound` |
| `conflict` | 409 | `IsConflict` |
| `tenant_mismatch` | 400 | `IsTenantMismatch` |
| `application_mismatch` | 400 | `IsApplicationMismatch` |
| `inactive_tag` | 400 | `IsInactiveTag` |
| `scope_immutable` | 409 | `IsScopeImmutable` — **not** matched by `IsConflict` ([above](#response-fields)) |
| `namespace_not_supported` | 400 | `IsNamespaceNotSupported` |
| `namespace_invalid` | 400 | `IsNamespaceInvalid` |
| `namespaced_writes_disabled` | 403 | `IsNamespacedWritesDisabled` |
| `namespace_api_disabled` | 503 | `IsNamespaceAPIDisabled` |
| `ambiguous_resolution` | 400 | `IsAmbiguousResolution` |
| `not_ready` | 503 | `IsNotReady` — **SDK-assigned**, health probes only ([below](#health-probes)) |

`namespaced_writes_disabled` and `namespace_api_disabled` are **operator** states, not caller errors:
the deployment has `NAMESPACE_WRITE_ENABLED` or `NAMESPACE_V2_API_ENABLED` off. Retrying or changing
the payload will not help.

### Resolution does not use 404, and its only reachable tie is the type tie

`Tags.Resolve` answers an **unmatched slug with a `400 validation_error`**, not a `404`. The branch
that means "nothing is called that" is `IsValidation`, and `IsNotFound` reports false. A
`ResolutionScopeGlobal` request from a caller without the authority to see global rows returns that
same error, indistinguishable on purpose: distinguishing them would disclose the existence of rows
the caller may not read.

Two matches of equal specificity are refused rather than broken arbitrarily, and the axis that
disambiguates them arrives in `Details`:

| Tie | Code | Helper | `Details` key | Fix |
| --- | ---- | ------ | ------------- | --- |
| Canonical tags of different types | `validation_error` | `IsValidation` | `type` | set `TagResolveParams.Type` |

Verified against a running 3.1.0 server rather than read off the spec, which describes neither.

**`ambiguous_resolution` (`IsAmbiguousResolution`) is not reachable through this route**, and an
earlier revision of this table listed it here as the application tie. It is not one: resolution that
names no application searches application-shared rows alone, one that names an application ranks that
application's rows above the shared ones, and a namespaced request must name an application at all —
three rules that leave no same-rung tie for the server to report. A slug that exists only inside an
application therefore resolves to the ordinary "no match" `400`, not to a tie. The server's guard is
defence-in-depth for its own internal callers and its own test suite says so; the helper stays, since
a code that arrives in an envelope is preserved verbatim whatever raises it.

### Responses with no error envelope

A non-2xx that did not carry `{"error": {...}}` gets `CodeUnexpectedStatus` (`IsUnexpectedStatus`)
and never a code derived from its HTTP status. It means the failure did not come from Octonomy's
application layer — a proxy, a load balancer, or a server with no route for the requested API
version. **`IsNotFound` is therefore true only for a real Octonomy `not_found`.**

The previous behavior mapped a bare 404 to `not_found`, so a deployment with no `/api/v2` route
looked to every caller like an empty taxonomy with no error at all. A code that *does* arrive in an
envelope is preserved verbatim, including one this SDK has no constant for, which is what keeps a
`503 namespace_api_disabled` distinguishable from an infrastructure 503.

Response bodies are read with a 32 MiB ceiling; exceeding it returns `ErrResponseTooLarge`.

A **non-2xx** whose body exceeds the ceiling still comes back as an `*APIError` carrying the status
and `CodeUnexpectedStatus`, wrapping `ErrResponseTooLarge` so `errors.Is` still reaches it. Dropping
it to a bare read error would take a whole class of failures — the large ones — out of `AsAPIError`
and `IsUnexpectedStatus` while every other response of the same status kept working. A **2xx** read
failure stays a plain read error: a success status with an unusable payload has no classification
worth preserving.

## Not yet implemented

Every endpoint group the vendored contracts publish is implemented. Remaining gaps are within
implemented resources — see [roadmap.md](roadmap.md), which tracks them against their issues.

That emptiness is now checked rather than asserted. `unimplemented:` in
[`contract-coverage.yaml`](contract-coverage.yaml) is where a deliberate gap is recorded, with its
reason, and the drift gate fails on any published operation that has neither a Go method nor such a
row — so this section cannot quietly go stale the way it did while the server moved from 1.0.0 to
3.1.0. See [development.md](development.md#contract-drift).
