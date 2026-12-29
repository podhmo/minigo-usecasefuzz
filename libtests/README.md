# libtests

Runs the tests of **pinned public libraries** under `go test` (the oracle) and
`minigo test`, and lists the tests that end differently. The expected results
come with the libraries, so every row is a difference between minigo and Go.

podhmo/minigo runs the nightly targets every night
([libtests.yml](https://github.com/podhmo/minigo/blob/main/.github/workflows/libtests.yml))
and keeps the list on its
[`libtests-data`](https://github.com/podhmo/minigo/tree/libtests-data) branch.

## Running it

```sh
(cd ../../minigo && go build -o /tmp/minigo ./cmd/minigo)
go run ./ run -minigo /tmp/minigo > out/results.json          # the nightly targets
go run ./ run -minigo /tmp/minigo -all > out/results.json     # the manual ones too; before a release
go run ./ run -minigo /tmp/minigo pflag toml > out/results.json
go run ./ report -results out/results.json -dir out/report
```

`run` checks the targets out into `.src` and writes the raw `minigo test -v`
output of each package to `out/logs`. It fails when `go test` itself fails,
because there is nothing to compare with then.

`report` compares the run with `differences.tsv` in `-dir`, rewrites that file
and a `README.md` for people, and prints what changed. It exits 2 when a
difference is new or a verdict changed; the first run only records. After a run
of targets picked by name, the state of the others is kept. After any other run
the rows of targets that it did not cover are dropped.

## Verdicts

| count | meaning |
|---|---|
| match | same verdict as `go test`, for the test and all its subtests |
| fail | it ran and ended differently: `fail`, `panic` or `skip` |
| stopped | an interpreter `trap`, a timeout, or `missing`: it never ran |
| unsupported | examples and fuzz targets, which `minigo test` does not run |

The counts are of top-level tests. The list names the innermost subtest that
differs. When only the message of a difference changes, it is not reported as
a change, because messages can hold random values. Addresses in the names of
subtests are masked for the same reason.

## Files

- `targets.tsv` — name, repository, commit, version, and `nightly` or `manual`;
  see below. Prefer pure Go libraries with few dependencies. The differences of
  a target that joins the nightly set count as new once.
- `skip.tsv` — target, test, reason. Tests that need the network, are flaky
  under `go test` too, depend on the speed of the machine, or take half a
  minute or more when interpreted.

## Choosing targets

Most libraries run the same parts of minigo, so every further one costs time
and finds little. What counts is what a library adds to the nightly set:

- **gain** = statements of minigo that it reaches and the nightly set does not,
  plus 30 for each cause of a difference that only it showed (count at most
  10). A cause counts also when it is fixed by now: it shows what the library
  can catch.
- **cost** = seconds under `minigo test`, summed over its packages, plus 3.

| result | what to do |
|---|---|
| gain / cost is 5 or more | `nightly` |
| less, but it showed a cause of its own | `manual` |
| less, and no cause of its own | leave it out |

If one slow test makes the cost, put that test into `skip.tsv` first and
measure again. When several libraries are added at once, take the best one,
then measure the others against the set with it.

To measure the gain in statements, build minigo with coverage and subtract:

```sh
(cd ../../minigo && go build -cover -coverpkg=./... -o /tmp/minigo-cov ./cmd/minigo)
mkdir -p /tmp/cov/nightly /tmp/cov/new /tmp/cov/gain
GOCOVERDIR=/tmp/cov/nightly go run ./ run -minigo /tmp/minigo-cov > /dev/null
GOCOVERDIR=/tmp/cov/new go run ./ run -minigo /tmp/minigo-cov NAME > /dev/null   # prints the seconds
go tool covdata subtract -i=/tmp/cov/new,/tmp/cov/nightly -o=/tmp/cov/gain
(cd ../../minigo && go tool covdata textfmt -i=/tmp/cov/gain -o=/tmp/cov/gain.txt)
awk '$3 > 0 { n += $2 } END { print n+0 }' /tmp/cov/gain.txt
```

Take the seconds from a run of the plain binary; the one with coverage is
slower.

The set was first chosen this way on 2026-12-29, from 81 libraries. Causes came
from running them under three older versions of minigo (c0a6c892, 3f54d7b,
f53ba4c). The 40 nightly ones reach 96% of the statements that all 81 reach and
show 246 of the 277 causes, in a fifth of the time under `minigo test`. The
targets that were registered before the rule stay as `manual`, also those
without a cause of their own.

Later the same day 13 more joined the nightly set and 4 the manual one, out of
30 that were tried; 12 of the others added too little, and json-patch is left
out because its module does not build without `go mod tidy`.

Then 7 more joined the nightly set and 6 the manual one, out of another 30; 16
of the others added too little. roaring is left out although it showed two
causes of its own: several hundred of its tests do not start within the limit
for one package, so the results would change from run to run.

To follow up a difference, reduce it to a small program and pin it in
`testdata/difffuzz` of podhmo/minigo.
