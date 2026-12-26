// Command libtests runs the test suites of pinned public libraries under
// `go test` (the oracle) and `minigo test`, and lists the tests whose
// verdicts differ.
//
//	go run ./ run -minigo ./out/minigo > out/results.json
//	go run ./ report -results out/results.json -dir out/report
//
// See README.md for the verdicts and for how CI uses both commands.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
)

// errNewDifferences makes report exit 2, apart from operational failures.
var errNewDifferences = errors.New("there are new differences")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := run(ctx, os.Args[1:])
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, "libtests:", err)
	if errors.Is(err, errNewDifferences) {
		os.Exit(2)
	}
	os.Exit(1)
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: libtests run|report [flags]")
	}
	switch args[0] {
	case "run":
		return runCommand(ctx, args[1:], os.Stdout)
	case "report":
		return reportCommand(args[1:], os.Stdout)
	}
	return fmt.Errorf("unknown command %q (want run or report)", args[0])
}
