package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// oracle is what `go test -json` said about one package: test name (with
// "/" for subtests) to pass, fail or skip.
type oracle map[string]string

// parseGoTest reads a `go test -json` stream into one oracle per package.
// It fails when go test itself fails: there is nothing to compare with then.
func parseGoTest(r io.Reader) (map[string]oracle, error) {
	pkgs := map[string]oracle{}
	dec := json.NewDecoder(r)
	for {
		var ev struct{ Action, Package, Test, ImportPath, Output string }
		if err := dec.Decode(&ev); err == io.EOF {
			return pkgs, nil
		} else if err != nil {
			return nil, fmt.Errorf("go test -json: %w", err)
		}
		switch ev.Action {
		case "build-fail":
			return nil, fmt.Errorf("go test cannot build %s", ev.ImportPath)
		case "fail":
			return nil, fmt.Errorf("go test fails: %s %s (list the test in skip.tsv if that is expected)", ev.Package, ev.Test)
		case "pass", "skip":
			if ev.Test == "" {
				continue
			}
			if pkgs[ev.Package] == nil {
				pkgs[ev.Package] = oracle{}
			}
			pkgs[ev.Package][testName(ev.Test)] = ev.Action
		}
	}
}

// outcome is what `minigo test -v` said about one test.
type outcome struct {
	verdict string // pass, fail, skip, panic or trap
	cause   string // first line that explains a verdict other than pass
}

// packageRun is the parsed output of `minigo test -v` for one package.
type packageRun struct {
	tests map[string]*outcome
	note  string // the runner's own last diagnostic, for tests that never ran
}

var (
	// Not anchored at the start: a test that prints without a final newline
	// leaves its text in front of the marker.
	verdictLine = regexp.MustCompile(`--- (PASS|FAIL|SKIP|PANIC|TRAP): (\S+) \(\d+\.\d+s\)$`)
	runLine     = regexp.MustCompile(`^=== (?:RUN|NAME|CONT) +(\S+)$`)
	// a log line whose message starts on the next line
	emptyLog  = regexp.MustCompile(`^\S+\.go:\d+:$`)
	addresses = regexp.MustCompile(`0x[0-9a-f]{6,}`)
)

func parseMinigoTest(out []byte) packageRun {
	res := packageRun{tests: map[string]*outcome{}}
	firstLog := map[string]string{}
	running := "" // the test whose log lines are being streamed
	detail := ""  // the test whose --- line was the last one
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		line := sc.Text()
		if m := runLine.FindStringSubmatch(line); m != nil {
			running, detail = testName(m[1]), ""
			continue
		}
		if m := verdictLine.FindStringSubmatch(line); m != nil {
			name := testName(m[2])
			running, detail = "", name
			// of the subtests that share a name, one that did not pass counts
			if o := res.tests[name]; o == nil || o.verdict == "pass" {
				res.tests[name] = &outcome{verdict: strings.ToLower(m[1])}
			}
			continue
		}
		text := strings.TrimSpace(line)
		if note, ok := strings.CutPrefix(line, "minigo test: "); ok {
			if !strings.HasSuffix(note, " is not supported") {
				res.note = note
			}
			continue
		}
		switch {
		case text == "":
		case detail != "":
			// a panic or trap explains itself below its --- line
			if o := res.tests[detail]; o.cause == "" && (o.verdict == "panic" || o.verdict == "trap") {
				o.cause = text
			}
		case running != "" && (firstLog[running] == "" || emptyLog.MatchString(firstLog[running])):
			firstLog[running] = strings.TrimSpace(firstLog[running] + " " + text)
		}
	}
	for name, o := range res.tests {
		if o.cause == "" && o.verdict != "pass" {
			o.cause = firstLog[name]
		}
		o.cause = cleanCause(o.cause)
	}
	res.note = cleanCause(res.note)
	return res
}

// testName makes the name of a subtest comparable between runs: one named
// after a value spells the addresses in it.
func testName(s string) string { return addresses.ReplaceAllString(s, "0x…") }

const maxCause = 200

// cleanCause makes a message comparable between runs and fit for one TSV cell.
func cleanCause(s string) string {
	const trap = "runtime trap: "
	for strings.HasPrefix(s, trap+trap) { // a failed init is reported again by later tests
		s = strings.TrimPrefix(s, trap)
	}
	s = addresses.ReplaceAllString(s, "0x…")
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxCause {
		s = string(r[:maxCause]) + "…"
	}
	return s
}
