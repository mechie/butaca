---
name: gremlins
description: Mutation-test a Go change with Gremlins, then write the tests that catch what the current tests miss, proving each one. Use after a change to Go code passes its tests, before committing it; or when asked to run Gremlins, mutation-test, or check whether the tests for a change would catch bugs.
---

# Gremlins on a change

Gremlins changes the code a little at a time (a `<` becomes `<=`, a `+`
becomes `-`) and runs the tests against each change, a mutant. A mutant
the tests catch is KILLED; one they don't LIVED, and no test pins that
behaviour. Find the LIVED mutants of the change, write the tests that kill
them, and prove each kill by running it. Report only what Gremlins printed
or wrote.

Run it once the change's tests pass. Skip it when the change touches no
non-test Go file of the app module (`e2e/` is its own module, outside the
run).

## Run

Gremlins is pinned in `tools/go.mod`; from the repo root:

```sh
cap="systemd-run --user --scope -q -p MemoryMax=4G -p MemorySwapMax=0 -p CPUQuota=300% nice"
G="$cap go tool -modfile=$PWD/tools/go.mod gremlins"
limits="--workers 2 --test-memory-limit 1G"
dir=$(mktemp -d "${TMPDIR:-/tmp}/gremlins.XXXXXX")
base=main # or the branch this pull request targets
$G unleash $limits --silent --test-selection --diff $base -o "$dir/report.json"
```

**Never run it without both caps.** A mutant that breaks a loop's end
(`i += n` to `i = n`) can append forever, over 1 GB in seconds, and a few
at once hang the machine. `--test-memory-limit` ends that mutant's test;
`MemoryMax` holds the whole run if it doesn't. Where `systemd-run` is
missing or can't reach a user manager, keep `$limits` and leave `$cap` empty. If a cap is too
small (an unmutated test goes over it, or the kernel kills the run),
raise it, leaving the machine 2 GB (`free -m`); don't drop it. Run one
Gremlins at a time.

`--diff` runs the mutants on the lines changed since the merge base with
`$base`, uncommitted and untracked files included. `--test-selection` runs only the tests that reach
each mutant. It first maps the whole module's tests to lines, about
8 minutes with no output, then runs the diff's mutants in seconds. An
`ERROR: cannot map <test>` is a test that failed while mapping: its
package runs its whole suite for each mutant, so mention it. Run it in
the background, and edit no file until it ends: Gremlins reads the source
as it goes.

Then read the report:

- **No report:** Gremlins failed. Show its error and stop.
- **`mutants_skipped` equals `mutants_total`:** nothing changed was in
  scope. Say so; it's not a pass.
- **`exit_code` 20:** the diff changed Go files the run didn't walk. List
  the `diff.files` with `walked: false` and stop.
- Otherwise go on, with the `reasons` if `verdict` isn't `pass`.

## Triage

Each `files[].mutations[]` entry has `id`, `status`, `type`, `line`,
`function`, `original`, `mutated`, `tests_run`, `killed_by`, and when the
status needs it `reason` and `reason_detail`.

| Status | What to do |
|---|---|
| `LIVED` | Write a test. |
| `NOT COVERED` | Write a test that reaches it, unless `coverage_reason` says only a code change would; then report it. |
| `TIMED OUT`, `RUN TIMED OUT` | Rerun it alone with `--mutant` before believing it. |
| `ERRORED` | Resources, not tests (`reason` says which). Over the memory limit in a loop the mutant made endless is as good as killed: say so. Report any other. |
| `FLAKY` | Report the test as flaky. |
| `KILLED`, `NOT VIABLE`, `SKIPPED` | Nothing. |

## Write the test

Read the mutated line and its function. Strengthen a test from
`tests_run` (they reached the mutant and still passed) or add one beside
them, in the package's style.

- Change only `_test.go` files. A new test that fails on the current code
  has found a bug: stop and report it.
- Ask what wrong implementation would still pass the test; if the mutated
  line would, it doesn't pin the behaviour. Assert exact values and
  boundaries.

## Prove it

```sh
$G unleash $limits --silent --test-selection --mutant <id> -o "$dir/mutant.json"
```

Exit 0 is KILLED, and `killed_by` should name your test. Mutant IDs
survive edits to test files. If one survives two honest tries and the
mutated code returns the same for every input (`>` to `>=` in a `max`),
it's equivalent: leave it and say why. A `//nomutant:<type> <reason>` at
the end of the line (the type spelled as its flag in `unleash --help`,
like `conditionals-boundary`) is for those alone, never for the score;
list each one added.

When every mutant is handled, run the diff once more.

## Report

From that last report: `test_efficacy`, `mutations_coverage` and the
non-zero `mutants_*` counts, as written. Then the mutants killed and the
test that kills each, the ones left and why, any `//nomutant` added, and
any bug a new test found.
