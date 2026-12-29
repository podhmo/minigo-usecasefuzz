package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Results is one run over all targets.
type Results struct {
	Minigo      string         `json:"minigo"`   // commit under test, as given with -commit
	Complete    bool           `json:"complete"` // ran the nightly set, not targets picked by name
	GoVersion   string         `json:"go_version"`
	Targets     []TargetResult `json:"targets"`
	Differences []Difference   `json:"differences"`
}

type TargetResult struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Version string `json:"version"`
	Counts
}

// target is a row of targets.tsv.
type target struct {
	name, url, commit, version string
	nightly                    bool
	skip                       []string // names from skip.tsv
}

func runCommand(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	bin := fs.String("minigo", "", "minigo binary to test (required)")
	commit := fs.String("commit", "", "commit the binary was built from, recorded in the results")
	srcDir := fs.String("src-dir", ".src", "where the targets are checked out")
	logDir := fs.String("log-dir", "out/logs", "where the raw output of minigo test goes")
	timeout := fs.Duration("timeout", 3*time.Minute, "limit for one package under minigo")
	all := fs.Bool("all", false, "run the targets outside the nightly set too")
	jobs := fs.Int("jobs", runtime.NumCPU(), "packages tested at once under minigo")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *bin == "" {
		return errors.New("run needs -minigo")
	}
	if *jobs < 1 {
		return errors.New("-jobs must be at least 1")
	}
	for _, p := range []*string{bin, srcDir, logDir} {
		abs, err := filepath.Abs(*p)
		if err != nil {
			return err
		}
		*p = abs
	}
	if *all && fs.NArg() > 0 {
		return errors.New("-all takes no target names")
	}
	targets, err := readTargets("targets.tsv", "skip.tsv", fs.Args(), *all)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*logDir, 0o755); err != nil {
		return err
	}

	goVersion, err := output(ctx, ".", "go", "env", "GOVERSION")
	if err != nil {
		return err
	}
	res := Results{Minigo: *commit, Complete: fs.NArg() == 0, GoVersion: strings.TrimSpace(string(goVersion)), Differences: []Difference{}}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
		sem  = make(chan struct{}, *jobs)
	)
	res.Targets = make([]TargetResult, len(targets))
	pkgs := make([]map[string]oracle, len(targets))
	dirs := make([]map[string]string, len(targets))
	// go test runs before any minigo test starts: a library that measures time
	// would fail on a busy machine
	for i, t := range targets {
		res.Targets[i] = TargetResult{Name: t.name, URL: t.url, Version: t.version}
		dir := filepath.Join(*srcDir, t.name+"@"+t.commit)
		if err := fetch(ctx, t, dir); err != nil {
			return fmt.Errorf("%s: %w", t.name, err)
		}
		if pkgs[i], dirs[i], err = runOracle(ctx, t, dir); err != nil {
			return fmt.Errorf("%s: %w", t.name, err)
		}
	}
	for i, t := range targets {
		for _, pkg := range slices.Sorted(maps.Keys(pkgs[i])) {
			wg.Go(func() {
				sem <- struct{}{}
				defer func() { <-sem }()
				start := time.Now()
				out, err := runMinigo(ctx, *bin, dirs[i][pkg], pkgs[i][pkg], *timeout)
				log := filepath.Join(*logDir, strings.ReplaceAll(pkg, "/", "_")+".txt")
				if werr := os.WriteFile(log, out, 0o644); err == nil {
					err = werr
				}
				counts, diffs := comparePackage(t.name, pkg, pkgs[i][pkg], parseMinigoTest(out))
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", pkg, err))
					return
				}
				res.Targets[i].add(counts)
				res.Differences = append(res.Differences, diffs...)
				fmt.Fprintf(os.Stderr, "%-50s %4d match %3d fail %3d stopped %3d unsupported %6.1fs\n",
					pkg, counts.Match, counts.Fail, counts.Stopped, counts.Unsupported, time.Since(start).Seconds())
			})
		}
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	sortDifferences(res.Differences)
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(res)
}

// readTargets reads the targets: the ones in only, whatever their set, or the
// nightly set, or every one with all.
func readTargets(targetsFile, skipFile string, only []string, all bool) ([]target, error) {
	rows, err := readTSV(targetsFile, 5)
	if err != nil {
		return nil, err
	}
	var targets []target
	index := map[string]int{}
	for _, r := range rows {
		if _, ok := index[r[0]]; ok {
			return nil, fmt.Errorf("%s: target %q is listed twice", targetsFile, r[0])
		}
		if r[4] != "nightly" && r[4] != "manual" {
			return nil, fmt.Errorf("%s: %s is in set %q, want nightly or manual", targetsFile, r[0], r[4])
		}
		index[r[0]] = len(targets)
		targets = append(targets, target{name: r[0], url: r[1], commit: r[2], version: r[3], nightly: r[4] == "nightly"})
	}
	skips, err := readTSV(skipFile, 3)
	if err != nil {
		return nil, err
	}
	for _, r := range skips {
		i, ok := index[r[0]]
		if !ok {
			return nil, fmt.Errorf("%s: no target %q", skipFile, r[0])
		}
		targets[i].skip = append(targets[i].skip, r[1])
	}
	if len(only) == 0 {
		if !all {
			targets = slices.DeleteFunc(targets, func(t target) bool { return !t.nightly })
		}
		return targets, nil
	}
	var picked []target
	for _, name := range only {
		i, ok := index[name]
		if !ok {
			return nil, fmt.Errorf("%s: no target %q", targetsFile, name)
		}
		picked = append(picked, targets[i])
	}
	return picked, nil
}

func readTSV(path string, columns int) ([][]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rows [][]string
	n := 0
	for line := range strings.Lines(string(b)) {
		n++
		line = strings.TrimRight(line, "\r\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cells := strings.Split(line, "\t")
		if len(cells) != columns {
			return nil, fmt.Errorf("%s:%d: %d columns, want %d", path, n, len(cells), columns)
		}
		rows = append(rows, cells)
	}
	return rows, nil
}

// fetch checks the pinned commit out into dir, unless it is there already.
// The directory is named after the commit, so a new pin never has to replace
// what is there.
func fetch(ctx context.Context, t target, dir string) error {
	if err := checkout(ctx, t, dir); err != nil {
		return err
	}
	// a library from before modules has no go.mod, and an interrupted run may
	// have left the checkout without it
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); errors.Is(err, os.ErrNotExist) {
		if _, err := output(ctx, dir, "go", "mod", "init", strings.TrimPrefix(t.url, "https://")); err != nil {
			return err
		}
	}
	_, err := output(ctx, dir, "go", "mod", "download")
	return err
}

func checkout(ctx context.Context, t target, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		if head, err := output(ctx, dir, "git", "rev-parse", "HEAD"); err == nil && strings.TrimSpace(string(head)) == t.commit {
			return nil
		}
	}
	fmt.Fprintf(os.Stderr, "fetching %s %s\n", t.name, t.version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"git", "init", "-q"},
		{"git", "fetch", "-q", "--depth", "1", t.url, t.commit},
		{"git", "checkout", "-q", t.commit},
	} {
		if _, err := output(ctx, dir, args...); err != nil {
			return err
		}
	}
	return nil
}

// runOracle runs go test and returns the verdicts and the directory of
// every package that has tests.
func runOracle(ctx context.Context, t target, dir string) (map[string]oracle, map[string]string, error) {
	args := []string{"go", "test", "-json", "-count=1", "-vet=off"}
	if len(t.skip) > 0 {
		args = append(args, "-skip", anyOf(t.skip))
	}
	out, testErr := output(ctx, dir, append(args, "./...")...)
	pkgs, err := parseGoTest(bytes.NewReader(out))
	if err == nil {
		err = testErr
	}
	if err != nil {
		return nil, nil, err
	}
	list, err := output(ctx, dir, "go", "list", "-f", "{{.ImportPath}}\t{{.Dir}}", "./...")
	if err != nil {
		return nil, nil, err
	}
	dirs := map[string]string{}
	for line := range strings.Lines(string(list)) {
		pkg, d, _ := strings.Cut(strings.TrimSpace(line), "\t")
		dirs[pkg] = d
	}
	return pkgs, dirs, nil
}

// runMinigo runs the tests that go test ran. minigo test exits 1 for a
// failing test, which is a result and not an error.
func runMinigo(ctx context.Context, bin, dir string, want oracle, timeout time.Duration) ([]byte, error) {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if supported(name) && !strings.Contains(name, "/") {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	// -timeout asks the interpreter to stop; the context is for one that hangs
	ctx, cancel := context.WithTimeout(ctx, timeout+30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "test", "-v", "-timeout", timeout.String(), "-run", anyOf(names), ".")
	cmd.Dir = dir
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return append(out, "\nminigo test: killed, it ignored -timeout\n"...), nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch {
		case exit.ExitCode() > 1:
			// a Go panic of the interpreter itself, or a bad flag
			out = fmt.Appendf(out, "\nminigo test: minigo itself failed: %v\n", exit)
		case !exit.Exited():
			return out, err
		}
		err = nil
	}
	return out, err
}

// anyOf is a -run or -skip pattern for exactly these top-level tests.
func anyOf(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = regexp.QuoteMeta(n)
	}
	return "^(" + strings.Join(quoted, "|") + ")$"
}

func output(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	// a GIT_DIR of the caller (a hook, git bisect) must not redirect fetch
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_DIR=") || strings.HasPrefix(kv, "GIT_WORK_TREE=") || strings.HasPrefix(kv, "GIT_INDEX_FILE=")
	})
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		err = fmt.Errorf("%s: %w\n%s", strings.Join(args[:2], " "), err, bytes.TrimSpace(stderr.Bytes()))
	}
	return out, err
}
