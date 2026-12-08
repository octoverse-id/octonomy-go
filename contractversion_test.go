package octonomy

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// --- the guard over which server contract this repository claims to vendor ----
//
// Fourteen places in this repository state which server contract the SDK vendors.
// `make contract-check` checks THREE of them -- the two specs' info.version and
// the <!-- contract-version: --> marker in docs/versioning.md, all three via
// tools/contractdrift's checkRecordedVersion. The rest are prose, and before
// this guard nothing checked them at all (#86).
//
// That is not hypothetical. #84 refreshed the contract to 3.2.1 and its first
// pass moved eight of the fourteen and missed six -- docs/api.md x2,
// docs/architecture.md, docs/development.md, docs/roadmap.md x2. Every gate
// stayed green. A reviewer and an independent outside pass each found the same
// six; had neither looked, the repository would have merged with its API
// reference and its contributor instructions naming a contract it no longer
// vendored.
//
// # Why this is an INVERSE registry
//
// The obvious check -- "no stale version anywhere in tracked files" -- is worse
// than useless here. Of the 3.2.0 mentions that survived #84, eighteen of
// twenty-three were CORRECT: a decision taken when the server was 3.2.0, an
// ordering caveat naming the servers that lack the ORDER BY, a behaviour
// verified against a running 3.2.0, a schema comparison whose whole point is the
// old version, and released CHANGELOG history. A checker that cannot tell those
// from a stale claim either fires eighteen false positives or, tuned to silence
// them, stops catching the real thing.
//
// So the predicate is not "mentions a version". It is "names the contract this
// SDK currently vendors", and the two are not the same -- which is precisely the
// distinction #84's first pass failed to make.
//
// The shape that fits is docs/contract-coverage.yaml's: fail closed, and turn
// "not the current contract" into a decision with a reason attached. Every
// version token in a scoped file must EITHER equal the recorded marker, OR match
// a category in contractVersionExemptions, which carries a written reason. A
// token that is neither fails, naming the file, the line, and both readings.
//
// A registry of sites that MUST match is the weaker form and is deliberately
// refused, for the same reason #77 refused its cheap proxy: it catches drift in
// the sites someone remembered to register and is silent on the one nobody did,
// which is the failure that actually happened.
//
// # What this guard CANNOT do, stated here rather than in the issue
//
//   - It is SYNTACTIC. It checks that an exemption exists and that its reason is
//     non-empty. It cannot check that the reason is TRUE. A wrong exemption
//     passes, and no amount of work here changes that.
//   - It cannot classify a new mention on its own. A contributor writing a new
//     sentence about an older server has to say which category it is. Making
//     that a decision rather than an omission is the whole of what this buys.
//   - Category patterns exempt by SHAPE, not per site. "probed against 3.1.0" is
//     a verification note by construction, so a new one needs no ceremony; a new
//     "both vendored at server 3.1.0" matches nothing and fails, which is the
//     case that matters. The cost is that a category written too loosely would
//     exempt a real defect, so each pattern is anchored to the words that make it
//     the category it claims to be.
//   - It says nothing about the two specs or the marker. checkRecordedVersion
//     already owns those three, and duplicating them here would give two gates
//     one job and let each assume the other is doing it.
//   - It reads the files git TRACKS when git can say what they are
//     (repositoryFiles), so a new file is invisible to it until `git add`. That
//     is the price of not failing on a developer's untracked notes (#110), and CI
//     pays none of it. What keeps `go test` from replaying a cached PASS after
//     that `git add` is a set of directory reads and one Stat of the index, which
//     no unit test here can observe; recordCheckoutForTestCache says what they
//     cover, the one sequence they cannot, and why each has to stay.

// contractVersionMarker is the one mechanized statement of the targeted contract.
// tools/contractdrift asserts it against both specs' info.version; this guard
// reads it as the value every prose claim is measured against.
var contractVersionMarker = regexp.MustCompile(`<!--\s*contract-version:\s*([0-9]+\.[0-9]+\.[0-9]+)\s*-->`)

// versionToken is three dotted numbers and NOTHING ELSE. Narrowing it to "3.x"
// would encode the server's current major into the guard and stop working the
// day the server ships 4.0.0 -- and the compat line vendors a 1.0.0 contract
// today, so the major is not a reliable discriminator even now.
//
// It deliberately does NOT match a SemVer prerelease suffix. "3.2.1-or-newer" is
// valid prerelease SYNTAX and is English in prose: matching it swallowed the
// version-range caveat underneath and reported the whole phrase as an
// unclassified version. A real prerelease (2.0.0-rc.1) is caught on its 2.0.0
// base by the sdk-version category, which is the only place prereleases appear.
var versionToken = regexp.MustCompile(`\b[0-9]+\.[0-9]+\.[0-9]+\b`)

// urlSpan matches a bare URL so a version can be tested for CONTAINMENT in it
// rather than mere proximity to one.
var urlSpan = regexp.MustCompile(`https?://[^\s)\]>"'` + "`" + `]+`)

// contractVersionExemption is one category of version mention that is NOT a
// claim about the contract this SDK currently vendors.
//
// Reason is required and is checked for emptiness: an exemption whose reason is
// blank is itself a finding, because the reason is the only thing separating a
// classified mention from an unexamined one.
type contractVersionExemption struct {
	Name   string
	Reason string
	// Match reports whether this occurrence is covered.
	Match func(site versionSite) bool
}

// versionSite is one occurrence of a version token, with enough context to
// classify it.
//
// Prev carries the PRECEDING lines, and it is load-bearing rather than
// convenience. Prose wraps: "probed against\n// 3.1.0, /health/ready echoes..."
// puts the phrase that makes it a verification note on a different line from the
// version it qualifies. A classifier that reads one line at a time reports every
// wrapped note as unclassified, and the fix a contributor reaches for is to
// loosen the category until it stops complaining -- which is how a guard stops
// catching anything.
type versionSite struct {
	Path  string
	Prev  string // the preceding lines, joined
	Line  string
	Token string
	Idx   int // byte offset of Token within Line
}

// before returns the text preceding the token, spanning into the previous lines,
// with each line break -- and the comment marker that resumes the next line --
// read as the one space it stands for.
//
// Look-back alone did not make wrapped prose classifiable. A phrase that is
// itself split by the wrap -- "from\nserver 3.2.1" in the README, "from\n// server"
// in a Go comment -- never matched "from server", so the site passed only while
// its version equalled the marker, and #134 found it unclassified the moment the
// marker moved. Joining the wrap gives a phrase across a line break exactly the
// reading it has on one line: it adds no phrase a category accepts, so it can
// exempt only what the same words would exempt unwrapped.
func (s versionSite) before() string {
	return wrapBreak.ReplaceAllString(s.Prev+"\n"+s.Line[:s.Idx], " ")
}

// wrapBreak is a line break plus the indentation and comment marker (// or #)
// that continue a wrapped sentence on the next line.
var wrapBreak = regexp.MustCompile(`[ \t]*\n[ \t]*(?:(?://+|#+)[ \t]*)?`)

// after returns the text following the token on its own line.
func (s versionSite) after() string { return s.Line[s.Idx+len(s.Token):] }

// containsAny reports whether line holds any of the given lowercase phrases.
func containsAny(line string, phrases ...string) bool {
	lower := strings.ToLower(line)
	for _, p := range phrases {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

// precededBy reports whether any phrase appears within window bytes before the
// token, spanning into the previous lines. Anchoring on proximity rather than on
// the whole file keeps one sentence from exempting an unrelated version further
// down.
func (s versionSite) precededBy(window int, phrases ...string) bool {
	b := s.before()
	return containsAny(b[max(len(b)-window, 0):], phrases...)
}

// followedBy reports whether any phrase appears within window bytes after the
// token. Version-range caveats qualify from either side -- "before 3.2.1" and
// "3.2.1 and newer" are the same category read from opposite ends.
//
// The window stops at the end of the token's sentence. A phrase in the NEXT
// sentence qualifies a different statement, and reading across the boundary is
// how docs/development.md's "both at release **3.2.1**. When targeting a new
// server contract, refresh..." passed as server history -- on " contract," and
// " refresh", from a sentence about something else -- while it named a contract
// the repository no longer vendored (#134).
func (s versionSite) followedBy(window int, phrases ...string) bool {
	a := s.after()
	a = a[:min(window, len(a))]
	if end := sentenceEnd.FindStringIndex(a); end != nil {
		a = a[:end[0]]
	}
	return containsAny(a, phrases...)
}

// sentenceEnd is a full stop, question or exclamation mark -- after any closing
// emphasis, code span or bracket -- followed by whitespace or the end of the line.
var sentenceEnd = regexp.MustCompile("[.!?][*_`)\\]]*(?:\\s|$)")

// contractVersionExemptions is the registry. Order does not matter; the first
// match wins and its name is reported when a test asks why a token passed.
//
// THE HARNESS PIN IS A CATEGORY OF ITS OWN, AND THAT IS LOAD-BEARING. The
// container the integration suite runs against is pinned independently of the
// vendored contract -- the two were 3.1.0 and 3.2.0 simultaneously until #84,
// and the harness-pin CHANGELOG entry says so in as many words. They happen to
// be EQUAL today, which is the trap: a guard that let them pass by equality
// would look correct now and break the next time the pin legitimately leads the
// contract, which is the normal state rather than the exception. So the pin is
// matched by ROLE -- the image reference it sits in -- and never by value.
// TestHarnessPinIsExemptByRoleNotByValue pins that distinction while the two
// values still agree.
var contractVersionExemptions = []contractVersionExemption{
	{
		Name:   "ipv4-address",
		Reason: "Not a version at all. 127.0.0.1 and 0.0.0.0 contain a three-dotted-number substring; an address is identified by a fourth octet on either side.",
		Match: func(s versionSite) bool {
			return strings.HasSuffix(s.before(), ".") ||
				regexp.MustCompile(`^\.[0-9]`).MatchString(s.after())
		},
	},
	{
		Name:   "harness-image-pin",
		Reason: "The container floor for the integration suite, deliberately independent of the vendored contract. Matched by the image reference it sits in, never by value: the two numbers were 3.1.0 and 3.2.0 at the same time until #84.",
		Match: func(s versionSite) bool {
			// The floor is the same role from the other side: the oldest image
			// the pin may name, which since #134 is a different number from the
			// pin itself (3.2.1 against 3.2.2). Matched by the word that makes it
			// a floor, never by its value.
			return strings.Contains(s.Line, "octonomy:"+s.Token) ||
				s.precededBy(60, "harness_image", "harness image", "ghcr.io/") ||
				s.followedBy(16, " is a floor", " is the floor", " as a floor", " as the floor")
		},
	},
	{
		Name:   "verification-note",
		Reason: "Records behaviour observed against a running server of that version. Re-pointing it at a newer server would assert a probe nobody ran.",
		Match: func(s versionSite) bool {
			// "probed" and "verified" are the discriminators, and they must be
			// PRESENT -- a bare "against" is not one. "The SDK is written against
			// server 3.1.0" is a stale CLAIM, and an earlier revision of this
			// category exempted it, which is the category-too-loose failure this
			// guard's own doc comment warns about, committed in the guard itself.
			//
			// The bare forms stay because the real sites wrap across lines:
			// "verified across tags, vocabularies ... on server\n// 3.1.0)." and
			// "also probed, via /api/v3 on 3.1.0". No sentence claiming what is
			// vendored says it was probed.
			return s.precededBy(90,
				"probed", "verified", "observed against", "reproduced against",
				"against a running", "against a live", "captured from a live") ||
				s.followedBy(40, " was verified", " container", " harness", " server, where", " on postgres")
		},
	},
	{
		Name:   "version-range-caveat",
		Reason: "Names the servers on one side of a behaviour change (the tags ORDER BY, the namespace surface). The boundary is a fact about those releases and does not move when the vendored contract does.",
		Match: func(s versionSite) bool {
			// Both comparison signs, in both spellings: "\u2264 3.2.0" was recognised
			// and its mirror "\u2265 3.2.1" was not, so the second row of the same
			// table in docs/api.md passed only while it equalled the marker (#134).
			// A trailing "+" is the same caveat whether or not the sentence goes
			// on after it on the same line.
			return s.precededBy(30,
				"pre-", "before", "older than", "and older", "\u2264", "<=", "\u2265", ">=", "as of the", "from server",
				"since", "pointed at", "post-", "on a server older than") ||
				s.followedBy(26,
					" and newer", " and older", " or newer", " or older", "-or-newer", "-or-older",
					"** and", "` and", "** or", "` or", "+ ", " which predates", ", which predates") ||
				strings.TrimSpace(s.after()) == "+"
		},
	},
	{
		Name:   "dated-decision-record",
		Reason: "Describes a decision taken when the server WAS that version. A statement about the past, and re-pointing it would falsify the record.",
		Match: func(s versionSite) bool {
			return s.precededBy(90, "decision", "was settled", "kept, and why", "revisit", "accepted for", "at the time", "an earlier plan", "one live policy") ||
				s.followedBy(60, " makes `/api/v2` the", " makes /api/v2 the", " minor", " is a behavioural patch")
		},
	},
	{
		Name:   "server-history",
		Reason: "Narrates what the server shipped when, or which contract this SDK sat on before a refresh. The reason a mechanism exists, not a claim about what is vendored now.",
		Match: func(s versionSite) bool {
			// The history verbs count on EITHER side of the token. "added the" and
			// "fixed it" were recognised only before it, so "server 3.2.1 added the
			// ORDER BY" and "Server 3.2.1 fixed it" passed only while they equalled
			// the marker (#134).
			//
			// So does link text pointing at an upstream server ISSUE or PULL
			// REQUEST: "[Server 3.2.1](.../octonomy/issues/162)" names the release
			// that carried that change. A release or tag link is deliberately not
			// enough -- "vendored at [server 3.2.1](.../releases/tag/v3.2.1)" is a
			// claim, and a link to the release proves nothing about it.
			return s.precededBy(110,
				"shipped", "the server was", "while the server", "added the", "fixed it", "fixed the",
				"had no", "sat on", "sit on", "came to sit", "was written against", "moved",
				"drifted", "pinned at server", "predates", "server changelog") ||
				s.followedBy(60, " contract while", " contract,", " and had drifted", " refresh says", " refresh", " threads", " with a second", " with an entire",
					" added the", " adds the", " fixed it", " fixed the") ||
				strings.HasPrefix(s.after(), "](https://github.com/octoverse-id/octonomy/issues/") ||
				strings.HasPrefix(s.after(), "](https://github.com/octoverse-id/octonomy/pull/")
		},
	},
	{
		Name:   "go-toolchain-version",
		Reason: "A Go toolchain or language version, not a server contract version.",
		Match: func(s versionSite) bool {
			return s.precededBy(40, "go ", "go1.", "golang", "go-version", "toolchain", "gotoolchain") ||
				strings.HasPrefix(s.Token, "1.13") || strings.HasPrefix(s.Token, "1.24") || strings.HasPrefix(s.Token, "1.25")
		},
	},
	{
		Name:   "sdk-version",
		Reason: "A version of THIS module, not of the server contract. The SDK versions independently of the server (docs/versioning.md), so its numbers never track the marker.",
		Match: func(s versionSite) bool {
			if s.Path == "version.go" {
				return true
			}
			// BY CONTEXT, NEVER BY VALUE. An earlier revision exempted every
			// token starting 2.0.0 / 0. / 1.0.1 outright, so "The specs are
			// vendored at server 2.0.0" passed -- a stale contract claim waved
			// through because its digits looked like an SDK release. That is the
			// same by-value mistake the harness-pin category exists to refuse,
			// reproduced two categories down. The server and this module share a
			// number space; only the surrounding words separate them.
			return s.precededBy(80,
				"octonomy-go", "sdk version", "version =", "`version`", "user-agent", "useragent",
				"semver", "changelog heading", "release/v", "tagged", "this module",
				"version constant", "constant read",
				"prerelease", "bump", "alpha", "rc.", "shipping `/api/v2` support as a") ||
				s.followedBy(40, " minor", " major", " patch", " prerelease", "-alpha", "-rc", " tag")
		},
	},
	{
		Name:   "compat-line-contract",
		Reason: "Names the contract vendored by support/go1.13, which tracks its own marker and is not this module's. That line's refresh is scoped on #90; until then its version is deliberately behind.",
		Match: func(s versionSite) bool {
			return s.precededBy(110, "compat line", "support/go1.13", "compat branch", "info.version:", "still at")
		},
	},
	{
		Name:   "external-reference",
		Reason: "A version inside a third-party URL or spec identifier (Keep a Changelog, SemVer, the OpenAPI format version).",
		Match: func(s versionSite) bool {
			// The token must sit INSIDE the URL, not merely after one on the same
			// line. An earlier revision searched the preceding 60 bytes for
			// "https://", so "[Contract](https://example.com/spec) is vendored at
			// server 3.1.0" was exempted by a link that had nothing to do with the
			// version.
			for _, span := range urlSpan.FindAllStringIndex(s.Line, -1) {
				if s.Idx >= span[0] && s.Idx+len(s.Token) <= span[1] {
					return true
				}
			}
			return s.precededBy(24, "openapi: ", "openapi version")
		},
	},
	{
		Name:   "gate-test-fixture",
		Reason: "A literal inside a gate's own fixtures, which must name versions the repository does not vendor in order to prove the gate can fail. Includes this guard's own file: it cannot both demonstrate a stale claim and forbid writing one.",
		Match: func(s versionSite) bool {
			if s.Path == "contractversion_test.go" {
				return true
			}
			return strings.HasSuffix(s.Path, "_test.go") && strings.HasPrefix(s.Path, "tools/")
		},
	},
}

// contractVersionSkipDirs are directories whose contents are out of scope
// wholesale, each for a stated reason rather than because it was inconvenient.
var contractVersionSkipDirs = map[string]string{
	".git":         "not tracked content",
	"docs/designs": "dated design records. A design doc describes the state at the moment it was written, exactly as a released CHANGELOG entry does, and editing one to track the contract would falsify the record it exists to be.",
}

// contractVersionSkipFiles are individual files out of scope, with reasons.
var contractVersionSkipFiles = map[string]string{
	"docs/openapi.yaml":    "generated from the server, and its info.version is one of the three things checkRecordedVersion already asserts.",
	"docs/openapi-v2.yaml": "generated from the server, and its info.version is one of the three things checkRecordedVersion already asserts.",
}

// inScope reports whether a path is scanned, and why not when it is not.
func inScope(path string) (bool, string) {
	if reason, ok := contractVersionSkipFiles[path]; ok {
		return false, reason
	}
	for dir, reason := range contractVersionSkipDirs {
		if path == dir || strings.HasPrefix(path, dir+"/") {
			return false, reason
		}
	}
	switch filepath.Ext(path) {
	case ".md", ".go", ".yml", ".yaml", ".sh":
		return true, ""
	}
	if filepath.Base(path) == "Makefile" {
		return true, ""
	}
	return false, "not a prose or source file this guard reads"
}

// changelogHistoryStart returns the line number (1-based) of the first RELEASED
// heading in CHANGELOG.md. Everything from there down is history and out of
// scope wholesale, on the #49 / #77 precedent: a released entry describes what
// shipped, and editing it to track the current contract would rewrite the
// record. [Unreleased] is above it and IS in scope, because it describes the
// release being prepared now.
func changelogHistoryStart(body string) int {
	for i, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "## [") && !strings.HasPrefix(line, "## [Unreleased]") {
			return i + 1
		}
	}
	return 0 // no released heading yet: the whole file is in scope
}

// readContractVersionMarker returns the version recorded in docs/versioning.md.
func readContractVersionMarker(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("docs", "versioning.md"))
	if err != nil {
		t.Fatalf("read docs/versioning.md: %v", err)
	}
	found := contractVersionMarker.FindAllStringSubmatch(string(raw), -1)
	switch len(found) {
	case 0:
		t.Fatal("docs/versioning.md carries no <!-- contract-version: X.Y.Z --> marker. " +
			"It is the value every prose claim in this repository is measured against, and " +
			"tools/contractdrift asserts it against both specs' info.version.")
	case 1:
	default:
		t.Fatalf("docs/versioning.md carries %d contract-version markers; exactly one is the "+
			"whole point of it being the single recorded value", len(found))
	}
	return found[0][1]
}

// contractVersionFinding is one token the guard could not classify.
type contractVersionFinding struct {
	Path  string
	Line  int
	Token string
	Text  string
}

// scanContractVersions reads every in-scope file repositoryFiles lists under dir
// that is present on disk, and returns every version token that neither equals
// the marker nor matches a registered exemption. Paths in findings are relative
// to dir, slash-separated, which is the form the exemptions match on.
func scanContractVersions(t *testing.T, dir, marker string) []contractVersionFinding {
	t.Helper()
	files, _, err := repositoryFiles(dir)
	if err != nil {
		t.Fatalf("list the repository's files: %v", err)
	}
	var findings []contractVersionFinding
	for _, path := range files {
		if ok, _ := inScope(path); !ok {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if errors.Is(err, fs.ErrNotExist) {
			continue // tracked, but absent from this checkout: see repositoryFiles
		}
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		findings = append(findings, scanContractVersionsIn(path, string(raw), marker)...)
	}
	return findings
}

// scanContractVersionsIn classifies every version token in one file's body.
func scanContractVersionsIn(path, body, marker string) []contractVersionFinding {
	var findings []contractVersionFinding

	historyFrom := 0
	if path == "CHANGELOG.md" {
		historyFrom = changelogHistoryStart(body)
	}

	lines := strings.Split(body, "\n")
	for i, line := range lines {
		lineNo := i + 1
		if historyFrom > 0 && lineNo >= historyFrom {
			break
		}
		// Two lines of look-back. Prose wraps, and the phrase that classifies
		// a mention is regularly on the line above it.
		prev := strings.Join(lines[max(i-2, 0):i], "\n")
		for _, m := range versionToken.FindAllStringIndex(line, -1) {
			token := line[m[0]:m[1]]
			if token == marker {
				continue
			}
			site := versionSite{Path: path, Prev: prev, Line: line, Token: token, Idx: m[0]}
			if classifyContractVersion(site) != "" {
				continue
			}
			findings = append(findings, contractVersionFinding{
				Path: path, Line: lineNo, Token: token, Text: strings.TrimSpace(line),
			})
		}
	}
	return findings
}

// repositoryFiles lists the candidate files under dir, as slash-separated paths
// relative to it, and names which source answered: "git" or "walk". The caller
// filters them by scope.
//
// It used to walk the directory, which read whatever else was in the checkout --
// an untracked notes.md, an ignored file under code-review/ -- and failed
// `go test` on one developer's machine over a file the repository does not
// contain (#110, found on the compat port in #109). When git can answer,
// `git ls-files` is the tracked set, exactly. The cost runs the other way: a new
// file is read once it is in the index and not before, so run the guard after
// `git add`. CI reads a fresh checkout of the commit, where nothing is untracked.
//
// Two things git lists are still not read, and neither is new: a tracked file
// absent from the checkout -- deleted, or outside a sparse checkout -- has no
// copy on disk, and the walk never saw it either; CI's checkout is full. A
// tracked symlink is read through to its target, as the walk read it.
//
// When git cannot answer for dir, it walks instead. That is the direction that
// fails closed -- reading more rather than less -- and each case is one where
// git's answer would be missing or wrong: no git binary; no repository at all,
// as in the module cache; a repository that encloses dir without tracking any of
// it, which lists nothing and would pass vacuously (a module cache under a home
// directory kept in git); or git refusing a checkout another user owns
// (safe.directory). In the last case the walk reads untracked files again,
// which is #110 on that machine; overriding git's ownership check from a test
// would be the worse trade.
func repositoryFiles(dir string) (files []string, source string, err error) {
	if files, ok := gitTrackedFiles(dir); ok {
		return files, "git", nil
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if _, skipped := contractVersionSkipDirs[rel]; skipped {
				return fs.SkipDir
			}
			return nil
		}
		files = append(files, rel)
		return nil
	})
	return files, "walk", err
}

// gitTrackedFiles returns the files git tracks under dir, and false when git
// cannot answer for it -- see repositoryFiles for the cases.
func gitTrackedFiles(dir string) ([]string, bool) {
	cmd, err := gitIn(dir, "ls-files", "-z")
	if err != nil {
		return nil, false
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	var files []string
	for name := range bytes.SplitSeq(out, []byte{0}) {
		if len(name) > 0 {
			files = append(files, string(name))
		}
	}
	if len(files) == 0 {
		return nil, false // an enclosing repository that tracks none of dir
	}
	recordCheckoutForTestCache(dir)
	return files, true
}

// gitIn returns a git command that runs in dir and finds its repository from dir
// alone.
//
// Git exports GIT_DIR, GIT_INDEX_FILE and the rest to every hook, so a guard run
// from one would otherwise list whatever index the hook was handed. A partial
// index lists part of the tree, and a non-empty answer about the wrong tree is
// the one fail-open the empty-listing check cannot see. The variables removed
// are the ones git itself clears before it works in another repository, asked of
// the git that will run (`git rev-parse --local-env-vars`) rather than copied
// here, where a newer git's addition would be missed.
func gitIn(dir string, args ...string) (*exec.Cmd, error) {
	out, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = withoutVariables(os.Environ(), strings.Fields(string(out)))
	return cmd, nil
}

// withoutVariables returns environ minus every entry named in names, which are
// upper case as --local-env-vars prints them. An entry's name is upper-cased
// before the comparison because Windows' environment is case-insensitive, so a
// git_dir set there can be read as GIT_DIR. Elsewhere git ignores a lower-case
// git_dir, so dropping one changes nothing.
func withoutVariables(environ, names []string) []string {
	drop := map[string]bool{}
	for _, name := range names {
		drop[name] = true
	}
	kept := []string{} // non-nil: a nil exec.Cmd.Env inherits everything
	for _, kv := range environ {
		if name, _, _ := strings.Cut(kv, "="); !drop[strings.ToUpper(name)] {
			kept = append(kept, kv)
		}
	}
	return kept
}

// recordCheckoutForTestCache makes `go test`'s result cache depend on what git
// would list. Both calls in it are load-bearing, and their results are not
// needed.
//
// The cache replays a PASS unless something the test process opened or stat-ed
// has changed, and it cannot see what a subprocess read. The old walk opened
// every directory it read, so a new file there changed a recorded listing;
// `git ls-files` opens none, and without this a new file carrying a stale claim,
// created and `git add`ed between two runs, replayed the first run's PASS
// (verified on #110, in both a checkout and a linked worktree). So it opens every
// directory outside .git, and a new path anywhere is a new entry in one of them.
// Opening only the directories that hold tracked files is not enough: a file
// created inside an untracked directory that already existed changes no listing
// those directories record.
//
// That does not cover a file that was already there, untracked, during the last
// run and is then `git add`ed, because only the index changes. The Stat of
// <dir>/.git/index covers it when that is where the index is. Wherever it is not
// -- a linked worktree, a submodule or a --separate-git-dir checkout, where .git
// is a file, or a copy tracked inside a larger repository -- the index is
// outside the module, `go test` rechecks only files inside the module, and that
// one sequence can replay a PASS. `go test -count=1` runs it regardless, and
// CI's fresh checkout never matches a cached run.
func recordCheckoutForTestCache(dir string) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir // it changes on every git command, and objects/ is large
		}
		return nil
	})
	_, _ = os.Stat(filepath.Join(dir, ".git", "index"))
}

// classifyContractVersion returns the name of the first exemption covering this
// occurrence, or "" when none does.
func classifyContractVersion(site versionSite) string {
	for _, ex := range contractVersionExemptions {
		if ex.Match(site) {
			return ex.Name
		}
	}
	return ""
}

// siteIn builds a versionSite for a token on a single line, for the guard's own
// tests. Production scanning supplies Prev; these cases are deliberately
// single-line, because a category that needs look-back to reject a stale claim
// would be a category that rejects nothing when the claim fits on one line.
func siteIn(path, line, token string) versionSite {
	return versionSite{Path: path, Line: line, Token: token, Idx: strings.Index(line, token)}
}

// Every version this repository writes down is either the contract it vendors or
// a classified exception.
//
// This is the guard #86 asked for. It fails closed: a version token that matches
// no category is a finding, reported with both readings so the contributor
// chooses rather than guesses.
func TestEveryContractVersionMentionIsCurrentOrExempt(t *testing.T) {
	marker := readContractVersionMarker(t)

	findings := scanContractVersions(t, ".", marker)
	if len(findings) == 0 {
		return
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%d version mention(s) are neither the recorded contract (%s) nor a registered exemption:\n\n",
		len(findings), marker)
	for _, f := range findings {
		text := f.Text
		if len(text) > 120 {
			text = text[:117] + "..."
		}
		fmt.Fprintf(&b, "  %s:%d  %s\n      %s\n", f.Path, f.Line, f.Token, text)
	}
	b.WriteString("\nEach one is one of two things, and only you can say which:\n")
	fmt.Fprintf(&b, "  (a) It names the contract this SDK vendors, and is now STALE. Change it to %s.\n", marker)
	b.WriteString("  (b) It is deliberately about another version -- a verification note, a version-range\n" +
		"      caveat, a dated decision, the harness pin, a toolchain or SDK version. Add it to\n" +
		"      contractVersionExemptions in contractversion_test.go, WITH A REASON.\n\n" +
		"#84 moved eight of fourteen such sites and missed six, with every gate green. This guard\n" +
		"exists so the sixth is a decision rather than an omission.")
	t.Error(b.String())
}

// Every exemption carries a reason, because the reason is the only thing
// separating a classified mention from an unexamined one.
func TestEveryContractVersionExemptionHasAReason(t *testing.T) {
	seen := map[string]bool{}
	for _, ex := range contractVersionExemptions {
		if strings.TrimSpace(ex.Name) == "" {
			t.Error("an exemption has no name; findings report the name that let a token pass")
		}
		if len(strings.TrimSpace(ex.Reason)) < 30 {
			t.Errorf("exemption %q has no usable reason. This guard cannot check that a reason is "+
				"TRUE, so a reason that says nothing is the same as no classification at all", ex.Name)
		}
		if ex.Match == nil {
			t.Errorf("exemption %q has no Match func", ex.Name)
		}
		if seen[ex.Name] {
			t.Errorf("two exemptions are named %q; the name is what a finding reports", ex.Name)
		}
		seen[ex.Name] = true
	}
	for path, reason := range contractVersionSkipFiles {
		if len(strings.TrimSpace(reason)) < 30 {
			t.Errorf("skipped file %q has no usable reason", path)
		}
	}
	for dir, reason := range contractVersionSkipDirs {
		if dir == ".git" {
			continue
		}
		if len(strings.TrimSpace(reason)) < 30 {
			t.Errorf("skipped directory %q has no usable reason", dir)
		}
	}
}

// The harness pin is exempt by ROLE, never by value.
//
// This is the trap #86 named. scripts/octonomy-harness.sh and the composite
// action pin a container floor that is deliberately independent of the vendored
// contract; the two numbers were 3.1.0 and 3.2.0 simultaneously until #84. They
// are EQUAL today, so a guard that let the pin pass by equality would look
// correct and break the next time the pin legitimately leads -- which is the
// normal state, not the exception.
//
// This test pins the distinction WHILE THE TWO VALUES STILL AGREE, which is the
// only window in which a by-value implementation is indistinguishable from a
// by-role one.
func TestHarnessPinIsExemptByRoleNotByValue(t *testing.T) {
	const pinned = "9.9.9" // deliberately not the marker, and not any real release

	line := `OCTONOMY_HARNESS_IMAGE="${OCTONOMY_HARNESS_IMAGE:-ghcr.io/octoverse-id/octonomy:` + pinned + `}"`
	if got := classifyContractVersion(siteIn("scripts/octonomy-harness.sh", line, pinned)); got != "harness-image-pin" {
		t.Errorf("a harness pin that does NOT equal the marker must still be exempt by role, got %q.\n"+
			"An implementation that exempts the pin by comparing it to the contract version passes "+
			"today (the two agree) and fails the next time the pin leads the contract.", got)
	}

	// The converse: the same number in a sentence CLAIMING what is vendored must
	// not inherit the pin's exemption.
	claim := "The two specs are vendored at server " + pinned + "."
	if got := classifyContractVersion(siteIn("docs/api.md", claim, pinned)); got != "" {
		t.Errorf("a claim about the vendored contract must not be exempt, got %q", got)
	}
}

// The guard can fail, and these are the shapes it must catch.
//
// The `make contract-test` standard: assert the finding, not just the green path.
// A guard nobody has seen fail is a guard nobody should trust.
func TestContractVersionGuardCatchesAStaleClaim(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		prev     string
		line     string
		token    string
		exempt   bool
		whatItIs string
	}{
		{
			name:     "a stale vendored-at claim",
			path:     "docs/api.md",
			line:     "`openapi-v2.yaml` — `/api/v2`, server **3.1.0**. The default surface.",
			token:    "3.1.0",
			exempt:   false,
			whatItIs: "the exact shape #84 missed six times",
		},
		{
			name:     "a stale both-vendored-at claim",
			path:     "AGENTS.md",
			line:     "both vendored at server **3.1.0**. Read the v2 spec when adding a resource.",
			token:    "3.1.0",
			exempt:   false,
			whatItIs: "the AGENTS.md site, which instructs every future contributor",
		},
		{
			name:     "a verification note",
			path:     "transport.go",
			line:     "// there. Probed against 3.1.0, the query value persists on a namespaced read.",
			token:    "3.1.0",
			exempt:   true,
			whatItIs: "records a probe that was actually run against that version",
		},
		{
			name:     "a version-range caveat",
			path:     "README.md",
			line:     "Against **3.2.0 and older**, treat a tags walk as best-effort.",
			token:    "3.2.0",
			exempt:   true,
			whatItIs: "names the servers lacking the ORDER BY; the boundary does not move",
		},
		{
			name:     "a verification note that WRAPPED onto the next line",
			path:     "transport.go",
			line:     "// 3.1.0).",
			prev:     "// (verified across tags, vocabularies, aliases, and assignments on server",
			token:    "3.1.0",
			exempt:   true,
			whatItIs: "prose wraps; the phrase that classifies a mention is regularly on the line above",
		},
		{
			name:     "a stale claim that wrapped is still NOT exempt",
			path:     "docs/api.md",
			line:     "server **3.1.0**. The default surface.",
			prev:     "Both specs are vendored from the Octonomy server and both track",
			token:    "3.1.0",
			exempt:   false,
			whatItIs: "look-back must not become a way for any nearby sentence to exempt a claim",
		},
		// The three below were found by an outside review of this guard's first
		// revision, and each was a real bypass. They are the category-too-loose
		// failure this file's own doc comment warns about, committed inside the
		// guard that warns about it -- which is why they are pinned rather than
		// just fixed.
		{
			name:     "a stale claim using bare 'against'",
			path:     "docs/api.md",
			line:     "The SDK is written against server 3.1.0.",
			token:    "3.1.0",
			exempt:   false,
			whatItIs: "verification-note once accepted a bare 'against'; only 'probed'/'verified' establish a probe",
		},
		{
			name:     "a stale claim whose digits look like an SDK release",
			path:     "docs/api.md",
			line:     "The specs are vendored at server 2.0.0.",
			token:    "2.0.0",
			exempt:   false,
			whatItIs: "sdk-version once matched on the token's VALUE -- the same by-value mistake the harness-pin category exists to refuse",
		},
		{
			name:     "a stale claim on a line that also has a link",
			path:     "docs/api.md",
			line:     "[Contract](https://example.com/spec) is vendored at server 3.1.0.",
			token:    "3.1.0",
			exempt:   false,
			whatItIs: "external-reference once matched a URL merely NEAR the token; the token must sit inside it",
		},
		{
			name:     "a version genuinely inside a URL",
			path:     "CHANGELOG.md",
			line:     "based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),",
			token:    "1.1.0",
			exempt:   true,
			whatItIs: "containment is the test, and it must still accept the real case",
		},
		{
			name:     "the harness pin",
			path:     "scripts/octonomy-harness.sh",
			line:     `: "${OCTONOMY_HARNESS_IMAGE:-ghcr.io/octoverse-id/octonomy:3.1.0}"`,
			token:    "3.1.0",
			exempt:   true,
			whatItIs: "a container floor, a different number by role",
		},
		// #134 moved the marker off 3.2.1 and found ten correct mentions of it
		// that no category had ever classified -- each had passed only by
		// equalling the marker -- and one stale claim a category was swallowing.
		// The first seven are those shapes; the last three are the claims the
		// widened categories must still refuse.
		{
			name:     "a range caveat whose PHRASE is split by the wrap",
			path:     "README.md",
			prev:     "sort order is per endpoint — vocabularies and aliases by `(name, slug, id)`, and tags too *from",
			line:     "server 3.2.1* (see below), audit logs and assignments by their timestamp descending.",
			token:    "3.2.1",
			exempt:   true,
			whatItIs: "look-back found the line above but never matched a phrase broken across it",
		},
		{
			name:     "a range caveat split by the wrap of a Go comment",
			path:     "pagination.go",
			prev:     "\t// order by (name, slug, id), and so do tags from",
			line:     "\t// server 3.1.0 (before that they were unordered).",
			token:    "3.1.0",
			exempt:   true,
			whatItIs: "the comment marker that resumes the line is part of the wrap, not of the sentence",
		},
		{
			name:     "a range caveat with ≥",
			path:     "docs/api.md",
			line:     "| **≥ 3.2.1** | Same as vocabularies and aliases: a **fixed** result set pages deterministically |",
			token:    "3.2.1",
			exempt:   true,
			whatItIs: "the mirror of the ≤ row above it in the same table",
		},
		{
			name:     "a range caveat whose + ends the line",
			path:     "examples/tags/main.go",
			line:     "\t// request cannot shift under itself. Paging it is fine against a 3.2.1+",
			token:    "3.2.1",
			exempt:   true,
			whatItIs: "the same caveat as \"3.2.1+ server\", wrapped one word earlier",
		},
		{
			name:     "server history whose verb follows the version",
			path:     "pagination.go",
			line:     "// Server 3.2.1 fixed it (upstream octonomy#162): the list now orders by",
			token:    "3.2.1",
			exempt:   true,
			whatItIs: "\"fixed it\" was recognised only before the token",
		},
		{
			name:     "a version as the link text of an upstream server issue",
			path:     "docs/api.md",
			line:     "[Server 3.2.1](https://github.com/octoverse-id/octonomy/issues/162) adds the explicit",
			token:    "3.2.1",
			exempt:   true,
			whatItIs: "names the release that carried that change",
		},
		{
			name:     "the harness floor",
			path:     "integration_suite_test.go",
			line:     "// This test is also why scripts/octonomy-harness.sh treats 3.2.1 as a floor.",
			token:    "3.2.1",
			exempt:   true,
			whatItIs: "the oldest image the pin may name, a different number from the pin since #134",
		},
		{
			name:     "a stale claim whose NEXT sentence carries a history phrase",
			path:     "docs/development.md",
			prev:     "`docs/openapi-v2.yaml` (`/api/v2`) and `docs/openapi.yaml` (`/api/v1`) are vendored from the Octonomy",
			line:     "server, both at release **3.1.0**. When targeting a new server contract, refresh **both** (the server",
			token:    "3.1.0",
			exempt:   false,
			whatItIs: "the site #134 found exempt on \" contract,\" and \" refresh\" from the following sentence",
		},
		{
			name:     "a stale claim linking the server RELEASE",
			path:     "docs/api.md",
			line:     "Both specs are vendored at [server 3.1.0](https://github.com/octoverse-id/octonomy/releases/tag/v3.1.0).",
			token:    "3.1.0",
			exempt:   false,
			whatItIs: "only an issue or pull-request link names a change; a release link proves nothing about a claim",
		},
		{
			name:     "a stale claim split by the wrap of a Go comment",
			path:     "doc.go",
			prev:     "// surface, /api/v2 (server release",
			line:     "// 3.1.0), and can be pointed at /api/v1 instead.",
			token:    "3.1.0",
			exempt:   false,
			whatItIs: "joining the wrap must give a claim its one-line reading, which is a claim",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			site := siteIn(tc.path, tc.line, tc.token)
			site.Prev = tc.prev
			got := classifyContractVersion(site)
			if tc.exempt && got == "" {
				t.Errorf("%s should be exempt (%s) but matched no category.\n  line: %s",
					tc.name, tc.whatItIs, tc.line)
			}
			if !tc.exempt && got != "" {
				t.Errorf("%s must NOT be exempt (%s) but matched %q.\n  line: %s\n"+
					"A category loose enough to swallow this is a category that stops catching the "+
					"thing this guard exists for.", tc.name, tc.whatItIs, got, tc.line)
			}
		})
	}
}

// Released CHANGELOG entries are history, and the cut is the first released
// heading rather than a line number somebody maintains.
func TestChangelogHistoryIsOutOfScopeFromTheFirstReleasedHeading(t *testing.T) {
	body := "# Changelog\n\n## [Unreleased]\n\nvendored at server 9.9.9\n\n## [2.0.0-rc.1] - 2026-09-22\n\nvendored at server 8.8.8\n"
	at := changelogHistoryStart(body)
	if at != 7 {
		t.Fatalf("history starts at the first released heading (line 7), got %d", at)
	}

	// And a CHANGELOG with nothing released yet is entirely in scope, rather than
	// entirely skipped -- which is the direction that fails safe.
	if got := changelogHistoryStart("# Changelog\n\n## [Unreleased]\n\nvendored at server 9.9.9\n"); got != 0 {
		t.Errorf("with no released heading the whole file is in scope, got cut at %d", got)
	}
}

// The scope exclusions are decisions, so they are enumerated rather than implied.
func TestContractVersionScopeExclusionsAreDeliberate(t *testing.T) {
	for _, path := range []string{"docs/openapi.yaml", "docs/openapi-v2.yaml"} {
		if ok, reason := inScope(path); ok || reason == "" {
			t.Errorf("%s must be out of scope with a reason: checkRecordedVersion already owns it", path)
		}
	}
	if ok, _ := inScope("docs/designs/octonomy-3.1-upgrade-go113.md"); ok {
		t.Error("docs/designs/ is a dated record and must be out of scope wholesale")
	}
	for _, path := range []string{"docs/api.md", "AGENTS.md", "README.md", "transport.go", "scripts/octonomy-harness.sh"} {
		if ok, _ := inScope(path); !ok {
			t.Errorf("%s carries contract claims and must be in scope", path)
		}
	}
}

// The guard reads what the repository TRACKS when git can say what that is, and
// not the rest of the checkout (#110). Built on a throwaway repository so the
// untracked, ignored and deleted cases are real rather than assumed: a local
// notes file carrying a stale claim must not fail anyone's `go test`, and a
// tracked one still must.
func TestContractVersionGuardReadsOnlyTrackedFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git binary: repositoryFiles walks instead, and the git path is what this test is about")
	}
	// Every git call here goes through gitIn, which already drops a hook's
	// GIT_DIR and GIT_INDEX_FILE. What is left to shut out is the developer's
	// own configuration, and HOME does that on any git; GIT_CONFIG_GLOBAL alone
	// needs 2.32. Nothing here commits, so no hook or signing setting is reached.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	git := func(dir string, args ...string) {
		t.Helper()
		cmd, err := gitIn(dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(dir, name, body string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	listed := func(files []string) string { return strings.Join(files, ",") }

	// A claim no exemption covers, measured against a marker it does not equal.
	const stale, marker = "The two specs are vendored at server 9.9.9.\n", "7.7.7"
	dir := t.TempDir()
	git(dir, "init", "-q")
	write(dir, ".gitignore", "ignored/\n")
	write(dir, "docs/tracked.md", stale)
	write(dir, "docs/deleted.md", stale)
	write(dir, "notes.md", stale)           // untracked
	write(dir, "ignored/scratch.md", stale) // ignored
	git(dir, "add", ".gitignore", "docs/tracked.md", "docs/deleted.md")
	if err := os.Remove(filepath.Join(dir, "docs", "deleted.md")); err != nil {
		t.Fatal(err)
	}
	const tracked = ".gitignore,docs/deleted.md,docs/tracked.md"

	t.Run("git lists exactly the tracked set", func(t *testing.T) {
		files, source, err := repositoryFiles(dir)
		if err != nil || source != "git" {
			t.Fatalf("a git work tree must be listed by git, got %q, %v", source, err)
		}
		if got := listed(files); got != tracked {
			t.Errorf("want the tracked files, slash-separated, the deleted one included; got %q", got)
		}
	})

	t.Run("only the tracked stale claim is a finding", func(t *testing.T) {
		got := scanContractVersions(t, dir, marker)
		if len(got) != 1 || got[0].Path != "docs/tracked.md" || got[0].Line != 1 || got[0].Token != "9.9.9" {
			t.Errorf("want one finding at docs/tracked.md:1, and nothing from the untracked, ignored "+
				"or deleted files; got %+v", got)
		}
	})

	t.Run("a hook's repository variables do not redirect the listing", func(t *testing.T) {
		// What a hook hands its children, pointed at a second repository whose
		// index holds one unrelated file: a non-empty answer about the wrong tree.
		other := t.TempDir()
		git(other, "init", "-q")
		write(other, "elsewhere.md", "unrelated\n")
		git(other, "add", "elsewhere.md")
		t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
		t.Setenv("GIT_WORK_TREE", other)
		t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))

		files, source, err := repositoryFiles(dir)
		if err != nil || source != "git" {
			t.Fatalf("got %q, %v", source, err)
		}
		if got := listed(files); got != tracked {
			t.Errorf("the listing must come from the repository at dir, not from the environment; got %q", got)
		}
	})

	t.Run("an enclosing repository that tracks none of dir is walked", func(t *testing.T) {
		// ignored/ sits inside a repository that lists nothing under it, which
		// is a module cache under a home directory kept in git. Taking that empty
		// answer would scan nothing and pass.
		files, source, err := repositoryFiles(filepath.Join(dir, "ignored"))
		if err != nil || source != "walk" {
			t.Fatalf("an empty listing must fall back to the walk, got %q, %v", source, err)
		}
		if got := listed(files); got != "scratch.md" {
			t.Errorf("the walk reads what is there, got %q", got)
		}
	})

	t.Run("with no git binary the walk reads everything but .git", func(t *testing.T) {
		t.Setenv("PATH", "")
		files, source, err := repositoryFiles(dir)
		if err != nil || source != "walk" {
			t.Fatalf("without git the walk must answer, got %q, %v", source, err)
		}
		if got := listed(files); got != ".gitignore,docs/tracked.md,ignored/scratch.md,notes.md" {
			t.Errorf("the fallback reads every file outside .git, got %q", got)
		}
	})

	t.Run("with no .git the walk reads everything", func(t *testing.T) {
		if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
			t.Fatal(err)
		}
		files, source, err := repositoryFiles(dir)
		if err != nil || source != "walk" {
			t.Fatalf("without .git the walk must answer, got %q, %v", source, err)
		}
		if got := listed(files); got != ".gitignore,docs/tracked.md,ignored/scratch.md,notes.md" {
			t.Errorf("the fallback reads every file, which fails closed; got %q", got)
		}
		if got := scanContractVersions(t, dir, marker); len(got) != 3 {
			t.Errorf("with nothing to say what is tracked, every stale claim is a finding; got %+v", got)
		}
	})
}

// The variables gitIn removes are matched without regard to case, as Windows
// matches them, and removing every one of them must not hand exec.Cmd a nil Env,
// which would inherit the lot.
func TestWithoutVariablesDropsGitsLocalVariablesInAnyCase(t *testing.T) {
	local := []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"}
	environ := []string{"PATH=/bin", "GIT_DIR=/a", "git_index_file=/b", "Git_Work_Tree=/c",
		"GIT_EDITOR=vi", "=C:=C:\\", "NOEQUALS"}
	got := strings.Join(withoutVariables(environ, local), " ")
	if want := `PATH=/bin GIT_EDITOR=vi =C:=C:\ NOEQUALS`; got != want {
		t.Errorf("want %q, got %q", want, got)
	}
	if env := withoutVariables([]string{"GIT_DIR=/a"}, local); env == nil || len(env) != 0 {
		t.Errorf("an environment with everything removed must be empty and non-nil, got %#v", env)
	}
}
