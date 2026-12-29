# libtests

Runs the tests of **pinned public libraries** under `go test` (the oracle) and
`minigo test`, and lists the tests that end differently. The expected results
come with the libraries, so every row is a difference between minigo and Go.

podhmo/minigo runs this every night
([libtests.yml](https://github.com/podhmo/minigo/blob/main/.github/workflows/libtests.yml))
and keeps the list on its
[`libtests-data`](https://github.com/podhmo/minigo/tree/libtests-data) branch.

## Running it

```sh
(cd ../../minigo && go build -o /tmp/minigo ./cmd/minigo)
go run ./ run -minigo /tmp/minigo > out/results.json          # all targets, about seven minutes
go run ./ run -minigo /tmp/minigo pflag toml > out/results.json
go run ./ report -results out/results.json -dir out/report
```

`run` checks the targets out into `.src` and writes the raw `minigo test -v`
output of each package to `out/logs`. It fails when `go test` itself fails,
because there is nothing to compare with then.

`report` compares the run with `differences.tsv` in `-dir`, rewrites that file
and a `README.md` for people, and prints what changed. It exits 2 when a
difference is new or a verdict changed; the first run only records. The state
of targets that the run left out is kept.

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

- `targets.tsv` — name, repository, commit, version. Prefer pure Go libraries
  with few dependencies. The tests of a new target count as new differences
  once.
- `skip.tsv` — target, test, reason. Tests that need the network, are flaky
  under `go test` too, depend on the speed of the machine, or take half a
  minute or more when interpreted.

To follow up a difference, reduce it to a small program and pin it in
`testdata/difffuzz` of podhmo/minigo.
