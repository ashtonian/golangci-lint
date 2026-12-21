# stmtlint

When a fix moves a short declaration out of a branch, it preserves independent variable storage. A variable referenced by a closure, a retained address or an array slice requires a separate declaration. If the fixer cannot give it an unambiguous name, it reports the statement for manual review.

## Overview

stmtlint checks Go statement readability and offers fixes that preserve evaluation order and types. It is a
`go/analysis` module with four analyzers:

| Analyzer | Reports | Fixed form |
|---|---|---|
| `headerinit` | An init clause in an `if` or `switch` header. A `for` loop's init clause and a type switch's binding (`switch v := x.(type)`) are exempt. | `n, err := strconv.Atoi(s)` on its own line, then `if err != nil` |
| `condcall` | A call or channel receive in an `if` condition or `switch` tag, other than a call to a predicate (a function returning `bool`), `len`, `cap`, a conversion, or a call the compiler evaluates (`min(3, 4)`, `unsafe.Sizeof(x)`). | `elapsed := time.Since(start)`, then `if elapsed > timeout`; under `&&` or `\|\|`, `matched := x != nil && x.Size() > 0`, then `if matched` |
| `returnexpr` | A returned operand other than a name (variable, constant, `nil`, function), a field read through names, the variable a name points to (`*p`, `*x.p`), a basic literal, an empty composite literal (`T{}`), a constant expression (`1 << 12`, `5 * time.Second`) or a value that holds a lock: the style guide returns existing values, constants among them, directly, and vet reports a lock returned through a variable. | `server := &Server{...}`, then `return server, nil` |
| `returnvar` | The converse of `returnexpr`: a variable declared alone (`v := x`, `var v = x`, `var v T = x`) from a value `returnexpr` returns directly, and read only by a return later in the same block, where returning the value returns the same thing (below). | `return nil, ErrNotFound` in place of `err := ErrNotFound`, then `return nil, err` |

It runs as one golangci-lint module plugin, `stmtlint`, or as a standalone vet-style
command. Each diagnostic either carries a fix or ends with `(no automatic fix: <reason>)`,
so whoever changes the code by hand knows what the automatic fix would have broken.

### When returnvar reports

`returnvar` reports a variable only when returning its value in its place can't return
something else, so a variable kept as a snapshot stays:

- A constant, `nil`, a literal, `T{}` or a function declared by name can't change, so other
  statements may sit between the declaration and the return. A value read from a variable
  or field needs the return right after the declaration, and the return's other operands
  must do no work (a call or a receive), which could change it before the return reads it:
  `v := total`, then `return v, bump(&total)`, stays.
- A value read through a pointer (`p.n`, `*p`) can panic, so no other operand of the return
  may compute a value, which Go may evaluate first.
- A return whose result is an interface or type parameter holds the dynamic type of what it
  is given, so the value's own type must be the variable's: `var n int64 = 5`, then
  `return n` as `any`, stays, and so does a typed nil pointer returned as an `error`.
- A name the value reads must mean the same at the return: `v := limit`, then
  `limit := 3`, stays. When only another fix's declaration or rename changes it, the
  finding says to run the fix again.
- A value that holds a lock stays, since vet's copylocks reports it however it is returned,
  and so does a return with a label, which a `goto` can run again.

A comment trailing the declaration moves to the end of the return's line. A lint directive
above the declaration or on its line, or a comment the return's line already ends with,
leaves the finding without a fix.

### How fixes are planned

A driver (golangci-lint, `stmtlint -fix`, gopls) applies each suggested fix as an
independent edit and merges them. It doesn't check that fixes which each compile alone
still compile together. Two fixes that each put `err := ...` in front of their statement in
one block would redeclare `err`. So all four analyzers read one shared planner, which
walks each file in source order and records the variables earlier fixes declare:

- A statement whose fix needs a name an earlier fix declares assigns that variable
  (`err = b()`), provided the two have identical types, belong to the same function, no
  closure holds the variable, and nothing reads its old value from here on.
- Such fixes form a group, and the group's combined fix is attached to every one of its
  diagnostics. Applying one of them, or all of them, applies the group once: both drivers
  coalesce identical edits.
- A file the package and its test variant both hold gets one plan. A driver analyses it in
  each and merges their edits, and only the variant sees what the package's test files
  declare, so in a file other than a test the planner passes over a package-level name a
  test file declares: `func status(...)` in a `_test.go` file would otherwise make the
  variant rename an `if status := ...` clause the package keeps, and the merge would hold
  both declarations.
- A hoisted name the block declares again later (`if err := a(); ...` followed by
  `n, err := b()`) is declared at the hoist. The later declaration becomes an assignment
  once it has nothing new left to declare. When `returnvar` deletes that declaration
  (`err := errClosed`, then `return 0, err`), it goes in the hoist's fix instead: each
  needs the other, since without the hoist the deletion is all there is, and without the
  deletion the declaration redeclares `err`.
- A hoisted name must not shadow an existing declaration. In the
  header the name's scope ended with the statement; in the block it runs to the block's
  end. An outer variable whose value is dead at the statement is assigned instead.
  Otherwise the name moves under a fresh one (below) when it would hide a declaration
  visible there, such as a named result or an import, or when a later statement in the
  block declares it again in a nested scope the wider scope now covers: `if err :=
  ctx.Err(); err != nil` ahead of `err := run(func() error { err := step(); ... })`
  becomes `ctxErr := ctx.Err()`. A nested header's own init clause doesn't count, since
  its fix assigns or renames it in turn.
- Assigning a variable declared before the statement never brings a shadow into view.
  vet's shadow reports a nested declaration of an outer variable's name and type only
  while the outer one is mentioned after it, so an `err` last read above a nested
  `g, err := readGrant(b)` isn't assigned by a later fix: `return n, checkCharge(n)`
  becomes `checkChargeErr := checkCharge(n)`, and a hoisted `if err := writeOut(path)`
  takes the same fresh name. A named result counts the same, though the return assigns
  it anyway: there the value takes a name of its own; so does a variable an earlier fix
  in the run declares, a moved clause's or a fresh one. Every declaration that stays
  nested counts: an else-if's clause, which moves into an else block of its own, a clause
  no fix moves, and one inside a closure in a clause's value. Nor does a fix assign a
  parameter nothing has read yet,
  which staticcheck reports as an argument overwritten before its first use (SA4009).
- A hoisted name that can't land in the block (the block's variable of that name is still
  read, a closure holds it, or a later statement refers to it) moves under a fresh name,
  and every use in the statement takes it: `if got := s.Bound(); got != 3` beside a live
  `got` becomes `bound := s.Bound()`, then `if bound != 3`. An error takes its call's
  name: `secondErr := second()`.
- `return append(v, x)` assigns the result back to `v`: `v = append(v, x)`, then
  `return v`, the idiom gocritic's appendAssign checks for, which reports an append
  assigned to any other name. `append(v[:n], x)` counts too. `v` must be a variable of the
  function that no closure holds, nothing takes the address of, and no other operand of
  the return reads; otherwise the result takes a fresh name like any call's.
- An error returned inside a closure, where the enclosing function's `err` isn't the
  closure's to assign and a new `err` would hide it, is named after its call:
  `removeErr := remove(path)`, then `return removeErr`.
- A tuple whose `err` is declared in an enclosing block, where `:=` would hide it, declares
  its new variables on their own and assigns both: `var first *Config`, then
  `first, err = load(p)`. The declaration spells the type as the file refers to it,
  pointers, slices, arrays, maps, channels and type arguments included; a struct,
  interface or func type literal is left to the author.
- An untyped value keeps the type it had in place. `return a == b` in a function returning
  a named bool type, or `return 1<<n - 1` in one returning `uint64`, would take its default
  type (`bool`, `int`) on a line of its own, so the fix declares it with the result type:
  `var mask uint64 = 1<<n - 1`. Where `:=` gives the same type, it uses `:=`.
- A value that holds a lock (a `sync.Mutex`, an `atomic.Int64`, anything with a `noCopy`
  marker) is exempt: vet's copylocks accepts `return T{...}`, `return f()` and `(<-ch).n`
  but reports `return v` and `v := <-ch`, so the rules ask for no variable there. A call
  the return evaluates after such a value stays too, so the order holds; in a condition,
  the whole condition moves instead.
- An else-if has no line of its own, so its lines go at the top of a new else block:
  `} else if n := f(); n > 0 {` becomes `} else {`, `n := f()`, then `if n > 0 {`, with the
  rest of the chain one level further in. What the chain holds is fixed by the next run,
  once it sits at its new indentation. A `/* */` comment spanning lines in the chain
  declines it; raw strings keep their text.
- A statement that shares a one-line block (`func() int { n := f(); return n + 1 }`) has
  the block split, each statement on a line of its own. A second fix on that line waits
  for the next run.
- A declaration never lands between a `goto` and its label: the spec forbids a jump that
  brings a variable into scope. Only a forward `goto` to a label at or after the statement,
  in the statement's own block, declines the fix; other gotos in the function don't.
- A statement inside text another fix moves (a function literal inside a returned operand
  or an init clause) is fixed by the next run.
- A lint directive (`//nolint`, `//lint:ignore`, `#nosec`) on a line the fix would spread
  over several declines the fix. A trailing directive suppresses what is reported on its
  line and one on its own line the statement after it; once the fix moves part of that
  code to another line, only the finding's own linter knows which line it lands on, so
  the directive is placed by hand. That covers a directive after a moved expression on the
  line it ends, one anywhere on a one-line block the fix would split
  (`func (T) MarshalJSON() ([]byte, error) { return ... } //nolint:unused`), and one on its
  own line right above a statement the fix would put several statements in front of. A
  single statement in front starts on the line the statement did, so a directive above it
  goes on covering the code it was written for: the fix leaves `// nolint:sqltenant: …`
  above `if _, err := tx.Exec(ctx, q); err != nil {` right above the `tx.Exec` call.
- A comment trailing the statement's line moves with the code it describes. On a header,
  it goes with moved code that does work (a call that runs a function, a receive, or a
  builtin such as `recover`) when the condition or tag the header keeps does none:
  `if err = users.Set(ctx, k, u, 0); err != nil { // 0: the default TTL` becomes
  `err = users.Set(ctx, k, u, 0) // 0: the default TTL`, then `if err != nil {`. It stays
  on the header beside work the header keeps (`// echo` after
  `if s := c.MustStream(); !s.Send(conn, data) {`) and beside a branch on a value the init
  only reads (`// max across cores` after `if v := counters[k]; v > peak {`). On a return
  it goes with the moved operand (`less := locLess(a, b) // deterministic tie-break`, then
  `return less`) unless the return keeps work (a call, a receive) or a package-level name
  such as a sentinel error, either of which the comment may describe: it stays on
  `return n, ErrTruncated // the scan stopped at its budget`. A local variable the return
  keeps only passes a value through, so `return svc, client.Start(ctx) // after every
  worker is registered` becomes `err := client.Start(ctx) // after every worker is
  registered`, then `return svc, err`. A comment moves only when the fix
  moves one piece of code ending on the comment's line, and never out of a block it
  splits or an else-if it nests; a lint directive there declines the fix instead.

The condition's calls move in evaluation order, as far as each can move: a call evaluated
after one that can't move stays too, so the order holds. Conversions and builtins such as
`len` only compute from their operands, like the variables a condition reads, so they don't
hold a call back: `if len(xs) != a()` moves `a()` alone. A call under the right operand of
`&&` or `||` runs only sometimes and can't move alone, and a call evaluated after a
function call that stays (a predicate, as in `ok() == (count() > 0)`, or a receive of a
value holding a lock) would run first if it moved, so in both cases the whole condition
moves instead: `matched := conn != nil && conn.Addr() == addr`, then `if matched`. A bool
condition is named after what it decides, when that shows: `unexpected` when the branch
only reports a test failure through package testing (`t.Fatalf`, `t.Errorf`, then perhaps
`return`, `break` or `continue`), `skip` when it only skips the test, `failed` for
`err != nil || ...`, and `ok` for errors that are all checked against nil
(`check() == nil && errors.Unwrap(err) == nil`). Then it takes `matched`, `ok` or `cond`.
It takes the first of these that is free, or the variable an earlier fix in the block
declared under that name once its value is dead; a name the source declares is never
reused, so it keeps one meaning. Any other switch tag is named from its call or type.

A new variable takes the first free name from, in order:

- the function's name when the value is its only non-error result, past a leading verb
  and the `to`, `as` or `into` of a conversion after it (`LoadConfig` gives `config`,
  `CloneValues` `values`, `CoerceToBool` nothing, for the bool's own names), and nothing
  when what is left starts with a preposition, which says how rather than what
  (`WrapWithCode`, `ByName`); words whose capitals the camel-case split would break apart
  stay whole (`SQLiteRepo` gives `sqliteRepo`, `OAuth2Config` `oauth2Config`); a function literal goes by what it is bound to (`less := func…`, `OnClose:
  func…`, the parameter it is passed as), unless that name says only that it is a function
  (`f`, `fn`, `cb`, `callback`: `strings.IndexFunc`'s `f`), when its result is named after
  the value alone;
- for a condition's call compared with `got`, `want`, and with `want`, `got`
  (`got.Equal(sched.Add(d))` gives `want`);
- what the expression reads: a field gives the field's name, an element of `matches`
  `match`, a map's element under a constant key the key (`m["data"]` gives `data`,
  `stats[StatWaiting]` `statWaiting`, also through a type assertion), a literal of
  constants the first word they share, plural (`[]string{RelSuccess, RelFailure}` gives
  `rels`);
- the function it calls, by the same rules as the function's own name: `time.Since` gives
  `elapsed`, `s.Bound()` `bound`, `reflect.ValueOf` `rv`; a context a `With` function
  derives is `ctx`, or after the derivation where `ctx` is taken
  (`context.WithValue(ctx, k, v)` gives `valueCtx`, `tenant.WithTenant` `tenantCtx`); a getter for a state, called with no argument, keeps its name
  (`sp.inUse()` gives `inUse`); a lookup (`Get`, `Lookup`, `Value`, `Load`, `Peek`) with a
  constant key is named after the key (`q.Get("code_challenge")` gives `codeChallenge`,
  `r.Header.Get("Content-Type")` `contentType`); a formatting call after what it formats
  (`fmt.Sprint(want)` gives `wantText`); and an integer from a plural name counts one of
  them (`refusals()` gives `refusalCount`);
- the receiver of a method whose own names are taken: a field or call receiver by its own
  name (`drv.closes.Load()` gives `closes`), a local with a plural name, for an integer, by
  its count (`calls.Load()` gives `callCount`), any receiver qualified by the method's noun
  (`second.Addr()` gives `secondAddr`);
- for an init clause's variable whose own name can't move out of the header, that name
  qualified by what the clause reads: `if got, want := FeatFlagMinTimeout, uint32(1<<15)`
  under an earlier `got` of another type gives `gotMinTimeout, wantMinTimeout`, `ok` for
  `m[KeyData]` gives `dataOK`, `count` for `calls.Load()` `callsCount`; a one-letter name
  isn't kept;
- its type or alias (`*Server` gives `server`, `fiber.Handler` gives `handler`);
- fallbacks by kind (`s`, `n`, `ok`, `values`, `entries`, `fn`, `f`, `p`, `v`, `ts` for a
  `time.Time`, `r` for `recover()`) and the type's initial.

An error is `err`; where `err` is taken, it is named after what makes it: its call
(`deleteErr`, `Cardinality[R](ctx)` giving `cardinalityErr`), with the receiver's name too
for a callee that names nothing of its own (`ctx.Err()` gives `ctxErr`); a value of an error
type after the type (`&ViewError{}` gives `viewErr`); `errors.Join` gives `joinedErr`; and
for `fmt.Errorf` and `errors.New`, the message:

- the operation before its first colon, then each later part before a colon
  (`"slot arena: grow: %w"` gives `slotArenaErr`, then `growErr`);
- a message without a colon, whole, less a parenthetical (`"db down"` gives `dbDownErr`,
  `"skipped (config not loaded)"` `skippedErr`);
- format verbs, numbers, articles, prepositions and the words that only say it failed
  (auxiliaries, negations, `failed`, `error`) left out, and initialisms in Go's case:
  `"replay child failed to stop"` gives `replayChildStopErr`, `"no field with db column"`
  `fieldDBColumnErr`;
- a phrase of more than three words named after its subject, the words before its first
  verb (an auxiliary, a negation, a failure word or a past form such as `released`):
  `"tenant %s moved during the reparent of its group"` gives `tenantErr`; a long phrase
  with no such verb names nothing;
- a message that starts with a format verb (`"%w: expected %s"`) names nothing itself, and
  then the sentinel it wraps does: a package-level `ErrX` or `errX` of any type with an
  `Error` method (`ErrDeliveryFailed` gives `deliveryFailedErr`, `errTruncated`
  `truncatedErr`);
- failing those, the error the message wraps: a local variable named for an operation's
  error (`createErr`), or the call that makes one (`ctx.Err()` gives `ctxErr`). A
  variable read only by the return takes the wrapped value in place, as `err` would:
  `return fmt.Errorf("rule chain %s: %w", name, createErr)` becomes `createErr =
  fmt.Errorf(…)`, then `return createErr`;
- last of all, a part that only names the package the error is made in, as Go error
  strings often begin: the package's name, or in a command the last element of its import
  path less a major version suffix. In package duckdb, `"duckdb: append row: %w"` gives
  `appendRowErr`, and `duckdbErr` only once every other name is taken.

A name is free when nothing resolves it at the statement and nothing later in the block
declares it. A candidate naming a variable that already holds a reading of the same thing
is taken as well, when its value is dead there: the fix assigns that variable instead of
declaring a lesser name, so a second check of a counter reads `putCount =
m.PutCount.Load()`, not `count := m.PutCount.Load()`. The same thing is the same expression,
for every value the variable has held (its declaration and each plain assignment, with no
increment, range clause, operator or multi-value assignment setting it, and no pointer to
it); for `got` and `want`, the side of a test's check, whatever it reads; and for an error
named after an operation, that operation's error: a second `if err := json.Unmarshal(…)`
under a live `err` assigns the `unmarshalErr` the first declared. An init clause of one
name and one value that can't keep its own name takes such a variable too. The value is
dead when the statement doesn't read it, nothing reads it after the statement before
assigning it, no loop around the statement that the variable outlives reads it, and no
closure holds it. When every candidate is taken the finding says so; when nothing yields a
candidate (an anonymous struct returned from `build()`) it says that instead.

Run `-fix` until nothing changes: a few findings are only fixable once another fix is in.

## Configuration

| Setting | Where | Type | Default | Description |
|---|---|---|---|---|
| `disable` | golangci-lint plugin settings (`linters.settings.custom.stmtlint.settings.disable`) | list of analyzer names | `[]` | Rules to switch off. A rule that is off is neither reported nor planned, so its rewrites never ride along with another rule's fix. An unknown name fails the golangci-lint run at startup. |
| `Rules` | Go API (`stmtlint.Analyzers(stmtlint.Rules{...})`) | struct of four `bool` | `AllRules()`: all on | The same selection for programmatic use. |
| `-headerinit`, `-condcall`, `-returnexpr`, `-returnvar` | `stmtlint` command flags (from `multichecker`) | bool | `true` | Hides a rule's findings only. The rule's fixes are still planned with the others, so use the golangci-lint setting to switch a rule off. |
| `-fix`, `-diff`, `-json` | `stmtlint` command flags | bool | `false` | Apply fixes; with `-fix`, print the diff instead of writing; JSON output. |

Enable the module plugin when using a binary that includes it.

```yaml
# .golangci.yml
linters:
  enable: [stmtlint]
  settings:
    custom:
      stmtlint:
        type: module
        description: statement rules of the Go style guide
        settings:
          disable: []
```

The diagnostic text starts with the analyzer's name (`headerinit: init clause in if
header: ...`). `//nolint:stmtlint` suppresses all four rules on a line; an
`issues.exclusions.rules` entry with `text: "^condcall:"` suppresses one.

## External dependencies

| Module | Version | Latest | Why this version |
|---|---|---|---|
| `golang.org/x/tools` | v0.54.0, replaced by `github.com/ashtonian/go-tools` v0.0.0-20261220221119-cf8ad4e2d037 | v0.54.0 | The analyzer API must match the host and standalone fixer. Build the standalone command from a checkout to apply its replacement. |
| `github.com/golangci/plugin-module-register` | v0.1.2 | v0.1.2 | golangci-lint's module plugin API. |
| `github.com/stretchr/testify` | v1.12.1 | v1.12.1 | Tests only. |

The module's `go` directive is 1.26.0, the pinned golangci-lint's own, so the custom build
doesn't raise the toolchain golangci-lint needs.

## API

- `stmtlint.Analyzers(rules Rules) []*analysis.Analyzer` returns one analyzer per selected
  rule, all requiring one planner analyzer (`stmtlintplan`) built for that selection. Run
  them together.
- `stmtlint.Rules{HeaderInit, CondCall, ReturnExpr, ReturnVar bool}`, `stmtlint.AllRules()`, and
  `(*Rules).Disable(name string) error`.
- Package `golangci` registers the golangci-lint plugin `stmtlint` from its `init`, which
  is how golangci-lint's module plugin API finds plugins.
- Command `cmd/stmtlint` is a `multichecker`: `stmtlint ./...`, `stmtlint -fix ./...`, or
  `go vet -vettool=$(command -v stmtlint) ./...`. Build tags go through `GOFLAGS`:
  `GOFLAGS=-tags=unit,integration stmtlint -fix ./...`, and `GOOS`/`CGO_ENABLED` through the
  environment. x/tools keeps `-tags` only as a vet compatibility flag that does nothing, so a
  standalone run given it would skip every `//go:build`-tagged file; stmtlint exits 2 instead.
  A repository whose files carry build tags runs the command once per tag set it builds with.

## Build, run and test

```sh
go build ./...
go test -race ./...             # analysistest goldens, plus a type-check of every golden
go run ./cmd/stmtlint ./...     # lint this module with itself; it must stay clean
go run ./cmd/stmtlint -fix ./...
```

CI runs the tests and the self-lint in the `stmtlint` job of `.github/workflows/toolchain-release.yml`
on every pull request that touches `toolchain/`, and a toolchain release publishes only
once that job passes.

`testdata/src/<rule>` holds one package per rule, run with only that rule selected:
`// want` comments mark the expected diagnostics and `<file>.go.golden` is the source after
every fix. `testdata/src/combined` runs all four rules together and covers the planner's
grouping: chained `err` reuse, later declarations taken over or deleted, nested reuse,
declines inside a statement whose variable is still read, moved text, renamed names, split
lines, and labeled statements.
`TestGoldenFilesTypeCheck` type-checks every golden, since a set of fixes that are each
right alone can still break the build together, and `TestGoldenFilesVetNoWorse` runs
`go vet` over each package before and after its fixes and fails on any finding the fixes
add. `TestSourcesAreGofmtClean` checks formatting including test fixtures.

## Operations

stmtlint holds no state and runs inside the lint process. Its costs per package:

- One index pass: every use and local declaration sorted by position, and the variables
  closures capture. O(n log n) in the package's identifiers.
- Per statement: binary searches in the index, a walk of the following siblings in its
  block to check that a reused variable is overwritten before it is read, and a check
  against the function's `goto` jumps, collected once per function.

Failure modes:

| Symptom | Check | Then |
|---|---|---|
| golangci-lint reports findings in `//go:build`-tagged files that `stmtlint ./...` passes | The tags the standalone run loaded | Pass them as `GOFLAGS=-tags=a,b`, one run per tag set the repository builds with. |
| `stmtlint: -tags has no effect here` | The command line | Move the tags to `GOFLAGS=-tags=a,b`. |
| Findings remain after `-fix` | The `(no automatic fix: ...)` reason on each | `run the fix again after that one`: rerun `-fix`. Any other reason: change it by hand. |
| `golangci-lint --fix` applies nothing to a file and warns `Changes related to "stmtlint" are skipped` | Another linter's fix overlaps a stmtlint edit in that file | Run `--fix` again; the other linter's change goes first. |
| golangci-lint fails at startup with `disabling rule "x": no such rule` | The plugin's `disable` setting | Use `headerinit`, `condcall`, `returnexpr` or `returnvar`. |
| `analysis skipped due to errors in package` | The package doesn't type-check (generated code or embedded files missing) | Generate first, as the repository's lint target does. |
| A fix produced code that doesn't compile, fails vet, or changed behaviour | Reproduce in `testdata/src/combined` | It is a bug: add the case with its golden (both golden tests then cover it) and fix the planner. |

## Security

stmtlint reads the source of the packages it analyzes and writes fixes only when asked
(`-fix`, `golangci-lint --fix`). It runs no code from the analyzed packages and makes no
network calls.

## Code map

| File | Holds |
|---|---|
| `rules.go` | `Rules`, `Analyzers`, the reporter analyzer per rule and the planner analyzer |
| `plan.go` | The planner: file walk, statement sites, planned variables, drafts and commits, fix groups, reporting, decline reasons |
| `index.go` | Per-package index of uses, local declarations and captured variables |
| `branch.go` | `if`/`switch` planning: init clause first, then the condition's work |
| `headerinit.go` | Hoisting an init clause: how each name it declares lands in the block |
| `condcall.go` | Finding a condition's work in evaluation order and naming it |
| `returnexpr.go` | Naming returned operands, tuple returns, `err` and named results |
| `returnvar.go` | Finding a variable declared only to return a value, and the conditions under which returning the value is the same |
| `names.go` | Fresh names from functions, expressions, types, callees and fallbacks |
| `source.go` | Source text, line placement, statement lists and the enclosing function |
| `golangci/` | The golangci-lint module plugin |
| `cmd/stmtlint/` | The standalone command |
