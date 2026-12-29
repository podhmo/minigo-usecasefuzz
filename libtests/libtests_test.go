package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParseMinigoTest(t *testing.T) {
	got := parseMinigoTest([]byte(`=== RUN   TestOK
no newline--- PASS: TestOK (0.00s)
=== RUN   TestLog
    a_test.go:1:
        want 1
        got 2
--- FAIL: TestLog (0.01s)
=== RUN   TestSub
=== RUN   TestSub/a
=== RUN   TestSub/b
--- FAIL: TestSub (0.02s)
    --- PASS: TestSub/a (0.00s)
    --- TRAP: TestSub/b (0.00s)
        runtime trap: runtime trap: no member at 0xc000012345
        Traceback (most recent call first):
=== RUN   TestNamed
--- FAIL: TestNamed (0.00s)
    --- FAIL: TestNamed/f(0xc000012345) (0.00s)
    --- PASS: TestNamed/f(0xc000012360) (0.00s)
minigo test: a_test.go:9: example: ExampleX is not supported
minigo test: test timed out after 1m0s
FAIL
`))
	want := packageRun{
		tests: map[string]*outcome{
			"TestOK":    {verdict: "pass"},
			"TestLog":   {verdict: "fail", cause: "a_test.go:1: want 1"},
			"TestSub":   {verdict: "fail"},
			"TestSub/a": {verdict: "pass"},
			"TestSub/b": {verdict: "trap", cause: "runtime trap: no member at 0x…"},
			"TestNamed": {verdict: "fail"}, "TestNamed/f(0x…)": {verdict: "fail"}, "TestNamed/f(0x…)#2": {verdict: "pass"},
		},
		note: "test timed out after 1m0s",
	}
	if !reflect.DeepEqual(got, want) {
		g, _ := json.Marshal(got.note)
		t.Errorf("note %s", g)
		for n, o := range got.tests {
			t.Errorf("%s: %+v", n, *o)
		}
	}
}

func TestParseGoTestFailure(t *testing.T) {
	for _, in := range []string{
		`{"Action":"fail","Package":"p","Test":"TestX"}`,
		`{"Action":"build-fail","ImportPath":"p"}`,
	} {
		if _, err := parseGoTest(strings.NewReader(in)); err == nil {
			t.Errorf("%s: no error", in)
		}
	}
}

func TestParseGoTestNames(t *testing.T) {
	// the second to start ends first
	got, err := parseGoTest(strings.NewReader(`{"Action":"run","Package":"p","Test":"TestX/f(0xc000012345)"}
{"Action":"run","Package":"p","Test":"TestX/f(0xc000012360)"}
{"Action":"skip","Package":"p","Test":"TestX/f(0xc000012360)"}
{"Action":"pass","Package":"p","Test":"TestX/f(0xc000012345)"}`))
	want := map[string]oracle{"p": {"TestX/f(0x…)": "pass", "TestX/f(0x…)#2": "skip"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("parseGoTest = %v, %v, want %v", got, err, want)
	}
}

// An interrupted run can leave a checkout without the go.mod it needs.
func TestFetchCompletesCheckout(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		out, err := output(t.Context(), dir, append([]string{"git", "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "x")
	target := target{name: "x", url: "https://example.com/x", commit: git("rev-parse", "HEAD")}
	if err := fetch(t.Context(), target, dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err != nil || !strings.HasPrefix(string(b), "module example.com/x\n") {
		t.Errorf("go.mod: %q, %v", b, err)
	}
}

func TestComparePackage(t *testing.T) {
	want := oracle{
		"TestSame": "pass", "TestSkipped": "skip",
		"TestSub": "pass", "TestSub/a": "pass", "TestSub/b": "pass",
		"TestCut": "pass", "TestCut/a": "pass", "TestCut/b": "pass",
		"TestRenamed": "pass", "TestRenamed/a": "pass",
		"TestSlash": "pass", "TestSlash/ok": "pass", "TestSlash/a/b": "pass",
		"TestBoth": "pass", "TestBoth/a": "pass",
		"TestLate": "pass",
		"ExampleX": "pass", "FuzzX": "pass", "FuzzX/seed#0": "pass",
	}
	got := packageRun{note: "test timed out after 1m0s", tests: map[string]*outcome{
		"TestSame": {verdict: "pass"}, "TestSkipped": {verdict: "skip"},
		"TestSub": {verdict: "fail"}, "TestSub/a": {verdict: "pass"}, "TestSub/b": {verdict: "fail", cause: "b"},
		"TestCut": {verdict: "trap", cause: "cut"}, "TestCut/a": {verdict: "pass"},
		"TestRenamed": {verdict: "pass"}, "TestRenamed/_": {verdict: "pass"},
		"TestSlash": {verdict: "pass"}, "TestSlash/ok": {verdict: "pass"},
		"TestBoth": {verdict: "trap", cause: "later"}, "TestBoth/a": {verdict: "fail", cause: "a"},
	}}
	counts, diffs := comparePackage("t", "p", want, got)
	if w := (Counts{Match: 2, Fail: 1, Stopped: 5, Unsupported: 2}); counts != w {
		t.Errorf("counts = %+v, want %+v", counts, w)
	}
	sortDifferences(diffs)
	var lines []string
	for _, d := range diffs {
		lines = append(lines, strings.Join([]string{d.Test, d.Verdict, d.Cause}, " "))
	}
	w := []string{
		"TestBoth trap later",
		"TestBoth/a fail a",
		"TestCut trap cut",
		"TestLate missing test timed out after 1m0s",
		"TestRenamed/a missing test timed out after 1m0s",
		"TestSlash/a/b missing test timed out after 1m0s",
		"TestSub/b fail b",
	}
	if !reflect.DeepEqual(lines, w) {
		t.Errorf("differences = %q, want %q", lines, w)
	}
}

// TestReport runs the report command the way CI does on successive nights.
func TestReport(t *testing.T) {
	dir := t.TempDir()
	report := func(commit string, diffs ...Difference) (string, error) {
		t.Helper()
		b, err := json.Marshal(Results{Minigo: commit, Targets: []TargetResult{{Name: "lib"}}, Differences: diffs})
		if err != nil {
			t.Fatal(err)
		}
		in := filepath.Join(t.TempDir(), "results.json")
		if err := os.WriteFile(in, b, 0o644); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		err = reportCommand([]string{"-results", in, "-dir", dir}, &out)
		return out.String(), err
	}
	a := Difference{Target: "lib", Package: "p", Test: "TestA", Verdict: "fail", Cause: "1"}
	b := Difference{Target: "lib", Package: "p", Test: "TestB", Verdict: "trap", Cause: "x|y`z"}

	if out, err := report("c1", a); err != nil || !strings.Contains(out, "First run: 1 ") {
		t.Fatalf("first run: %v\n%s", err, out)
	}
	moved := a
	moved.Cause = "2" // another message only
	if out, err := report("c2", moved); err != nil || !strings.Contains(out, "No change") {
		t.Fatalf("same verdicts: %v\n%s", err, out)
	}
	if out, err := report("c3", moved, b); !errors.Is(err, errNewDifferences) || !strings.Contains(out, "New differences (1)") {
		t.Fatalf("new difference: %v\n%s", err, out)
	}
	list, _, err := readList(filepath.Join(dir, listFile))
	if err != nil {
		t.Fatal(err)
	}
	if want := []known{{moved, "c1"}, {b, "c3"}}; !reflect.DeepEqual(list, want) {
		t.Errorf("list = %+v, want %+v", list, want)
	}
	if out, err := report("c4", b); err != nil || !strings.Contains(out, "No longer different (1)") {
		t.Fatalf("fixed: %v\n%s", err, out)
	}
	page, err := os.ReadFile(filepath.Join(dir, reportFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), "`x\\|y'z`") {
		t.Errorf("cause is not escaped:\n%s", page)
	}
}

// A target that leaves the nightly set takes its rows with it, but a run of
// picked targets does not touch the others.
func TestUpdateTargetsLeftOut(t *testing.T) {
	gone := known{Difference{Target: "gone", Package: "p", Test: "TestA", Verdict: "fail"}, "c1"}
	res := Results{Minigo: "c2", Targets: []TargetResult{{Name: "lib"}}}
	if list, _ := update([]known{gone}, res); !reflect.DeepEqual(list, []known{gone}) {
		t.Errorf("picked targets: list = %+v", list)
	}
	res.Complete = true
	if list, ch := update([]known{gone}, res); len(list) != 0 || len(ch.fixed) != 0 {
		t.Errorf("complete run: list = %+v, fixed = %+v", list, ch.fixed)
	}
}

func TestTargetFiles(t *testing.T) {
	read := func(all bool, only ...string) []target {
		t.Helper()
		targets, err := readTargets("targets.tsv", "skip.tsv", only, all)
		if err != nil {
			t.Fatal(err)
		}
		return targets
	}
	nightly, all := read(false), read(true)
	if len(nightly) == 0 || len(nightly) >= len(all) {
		t.Fatalf("%d nightly targets of %d", len(nightly), len(all))
	}
	i := slices.IndexFunc(all, func(t target) bool { return !t.nightly })
	if got := read(false, all[i].name); len(got) != 1 || got[0].name != all[i].name {
		t.Errorf("a manual target picked by name: %v", got)
	}
	if _, err := readTargets("targets.tsv", "skip.tsv", []string{"no-such"}, false); err == nil {
		t.Error("unknown target accepted")
	}
	if err := runCommand(t.Context(), []string{"-minigo", "x", "-jobs", "0"}, io.Discard); err == nil {
		t.Error("-jobs 0 accepted")
	}
}
