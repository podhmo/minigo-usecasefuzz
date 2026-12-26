package main

import (
	"cmp"
	"slices"
	"strings"
)

// Counts tallies the top-level tests of a target.
type Counts struct {
	Match       int `json:"match"`       // same verdict as go test, subtests included
	Fail        int `json:"fail"`        // ran, with another verdict
	Stopped     int `json:"stopped"`     // hit an interpreter trap, a timeout, or never ran
	Unsupported int `json:"unsupported"` // examples and fuzz targets, which minigo test does not run
}

func (c *Counts) add(o Counts) {
	c.Match += o.Match
	c.Fail += o.Fail
	c.Stopped += o.Stopped
	c.Unsupported += o.Unsupported
}

// Difference is one test that minigo judges differently from go test.
type Difference struct {
	Target  string `json:"target"`
	Package string `json:"package"` // import path
	Test    string `json:"test"`
	// Verdict is minigo's: fail, panic, trap, skip or pass, or "missing" for
	// a test that did not run.
	Verdict string `json:"verdict"`
	Cause   string `json:"cause"`
}

// comparePackage lists the differences of one package. Of a failing test
// and its subtests only the innermost are listed, unless the outer one also
// stopped by itself.
func comparePackage(target, pkg string, want oracle, got packageRun) (Counts, []Difference) {
	differs := func(name string) bool {
		o := got.tests[name]
		return o == nil || o.verdict != want[name]
	}
	// explained marks the ancestors of a listed difference
	explained := map[string]bool{}
	var c Counts
	var diffs []Difference

	var names []string
	for name := range want {
		if supported(name) {
			names = append(names, name)
		} else if !strings.Contains(name, "/") {
			c.Unsupported++
		}
	}
	// innermost first
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(strings.Count(b, "/"), strings.Count(a, "/")), cmp.Compare(a, b))
	})
	for _, name := range names {
		if !differs(name) {
			continue
		}
		o := got.tests[name]
		if explained[name] && o != nil && o.verdict == "fail" {
			continue // any other verdict is the test's own, not its subtest's
		}
		if o == nil {
			if parent := parentTest(want, name); parent != "" && differs(parent) {
				continue // the parent stopped before it
			}
			o = &outcome{verdict: "missing", cause: got.note}
		}
		diffs = append(diffs, Difference{Target: target, Package: pkg, Test: name, Verdict: o.verdict, Cause: o.cause})
		for p, _, ok := cutLast(name); ok; p, _, ok = cutLast(p) {
			explained[p] = true
		}
	}

	stopped, failed := map[string]bool{}, map[string]bool{}
	for _, d := range diffs {
		top, _, _ := strings.Cut(d.Test, "/")
		if d.Verdict == "trap" || d.Verdict == "missing" {
			stopped[top] = true
		} else {
			failed[top] = true
		}
	}
	for _, name := range names {
		switch {
		case strings.Contains(name, "/"):
		case stopped[name]:
			c.Stopped++
		case failed[name]:
			c.Fail++
		default:
			c.Match++
		}
	}
	return c, diffs
}

func supported(name string) bool {
	return strings.HasPrefix(name, "Test")
}

// parentTest is the test that ran name, "" for a top-level test. A subtest's
// own name can hold slashes, so not every prefix is a test.
func parentTest(want oracle, name string) string {
	for p, _, ok := cutLast(name); ok; p, _, ok = cutLast(p) {
		if _, isTest := want[p]; isTest {
			return p
		}
	}
	return ""
}

func cutLast(name string) (parent, last string, ok bool) {
	i := strings.LastIndex(name, "/")
	if i < 0 {
		return "", name, false
	}
	return name[:i], name[i+1:], true
}

func sortDifferences(ds []Difference) {
	slices.SortFunc(ds, func(a, b Difference) int {
		return cmp.Or(cmp.Compare(a.Target, b.Target), cmp.Compare(a.Package, b.Package), cmp.Compare(a.Test, b.Test))
	})
}
