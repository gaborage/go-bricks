package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

func main() {
	engine := flag.String("engine", "", "mutation engine command prefix, e.g. '.tools/gremlins-v0.8.0/gremlins'")
	base := flag.String("base", "origin/main", "ref to compute merge-base against")
	mergeDir := flag.String("merge", "", "merge mode: directory of per-package shard reports to aggregate (skips the diff gate)")
	mergeOut := flag.String("out", "gremlins-report.json", "merge mode: output path for the aggregated report")
	timeoutArgs := flag.Bool("timeout-args", false, "print the engine timeout flags both make targets pass, then exit")
	workers := flag.Int("workers", 0, "engine workers; each is a concurrent `go test`. 0 inherits .gremlins.yaml")
	cpu := flag.Int("cpu", 0, "whole-run core budget divided across workers; 0 leaves the machine default")
	cooldown := flag.Duration("cooldown", 0, "pause between packages so the machine sheds heat; 0 disables")
	noCache := flag.Bool("no-cache", false, "ignore and do not write the result cache; re-run every package in the diff")
	flag.Parse()

	// 0 is the documented opt-out for both guardrails, so a negative value is a
	// typo that would silently disable one rather than tighten it.
	if *cpu < 0 || *cooldown < 0 {
		fmt.Fprintln(os.Stderr, "mutatediff: -cpu and -cooldown must not be negative (0 disables the guardrail)")
		os.Exit(2)
	}

	// Signal-derived so Ctrl-C or a CI cancel reaches the long-running git,
	// go test, and gremlins subprocesses instead of leaving orphaned trees.
	// No defer: os.Exit below skips deferred calls, so stop is invoked
	// explicitly on every path instead.
	ctx, stop := signal.NotifyContext(context.Background(), stopSignals(signal.Ignored(syscall.SIGHUP))...)

	var code int
	switch {
	case *mergeDir != "":
		code = mergeShards(*mergeDir, *mergeOut, os.Stdout)
	case *timeoutArgs:
		// A bad floor prints nothing on stdout, so the Makefile's capture stops
		// the baseline instead of passing an empty or default flag set.
		if floor, err := ceilingFloor(); err != nil {
			code = fail("%v", err)
		} else {
			fmt.Println(strings.Join(gremlinsTimeoutArgs(floor), " "))
		}
	case *engine == "":
		fmt.Fprintln(os.Stderr, "mutatediff: -engine is required")
		code = 2
	default:
		code = run(ctx, *engine, *base, throttle{cpu: *cpu, workers: *workers, cooldown: *cooldown}, !*noCache, os.Stdout)
	}
	stop()
	os.Exit(code)
}

func run(ctx context.Context, engine, baseRef string, th throttle, useCache bool, out io.Writer) (code int) {
	engineArgs := strings.Fields(engine)
	if len(engineArgs) == 0 {
		return fail("engine command is blank")
	}
	// Read once, before any package is touched, so the banner, the engine flags
	// and the unjudged hint agree.
	floor, floorErr := ceilingFloor()
	if floorErr != nil {
		return fail("%v", floorErr)
	}
	head, err := gitOutput(ctx, "rev-parse", "HEAD")
	if err != nil {
		return fail("%v", err)
	}
	mergeBase, err := gitOutput(ctx, "merge-base", head, baseRef)
	if err != nil {
		return fail("%v", err)
	}
	diff, err := gitOutput(ctx, "diff", "-U0", "--no-color", mergeBase, head, "--", "*.go")
	if err != nil {
		return fail("%v", err)
	}
	parsed, perr := parseUnifiedDiff(diff)
	if perr != nil {
		return fail("%v", perr)
	}
	if atErr := requireTreeAtHead(ctx, head); atErr != nil {
		return fail("%v", atErr)
	}
	changed := mutationScope(parsed)
	if len(changed) == 0 {
		fmt.Fprintln(out, "mutatediff: no mutatable changes vs merge-base")
		return 0
	}
	// Snapshotted before apply rewrites it: the cache key covers the GOFLAGS the
	// caller chose (which can carry -tags), not the -p this process adds.
	callerGoflags := os.Getenv(goflagsEnv)
	// After the no-op return: a gate with nothing to do must not leave the
	// caller's GOFLAGS rewritten.
	b := computeBudget(th.cpu, th.workers)
	pinnedArgs, root, pinErr := pinEngineInvocation(ctx, b, engineArgs, out)
	if pinErr != nil {
		return fail("%v", pinErr)
	}
	fmt.Fprintln(out, describeBudget(th.cooldown, b))
	fmt.Fprintln(out, describeCeiling(floor))
	// After the sandbox env is pinned, every temp path below — the report dir,
	// the engine's temp dir (its coverage profile and per-worker overlay dirs),
	// go build scratch — lands inside the per-run root, and every child build
	// lands in the dedicated cache.
	sb, sbErr := setupSandbox(ctx, out)
	if sbErr != nil {
		return fail("%v", sbErr)
	}
	// A failed cleanup flips a clean verdict to failure — the gate's contract
	// includes leaving the machine tidy — but never masks a real failure code.
	defer func() {
		if cleanErr := sb.cleanup(); cleanErr != nil && code == 0 {
			code = fail("sandbox cleanup: %v", cleanErr)
		}
	}()
	// Explicitly inside the per-run root, so sb.cleanup owns its removal and
	// the containment survives reordering.
	reportDir := filepath.Join(sb.runTmp, "reports")
	if mkErr := os.MkdirAll(reportDir, 0o750); mkErr != nil {
		return fail("%v", mkErr)
	}
	fp := fingerprintOrWarn(ctx, root, engine, callerGoflags, out)
	gr := &gateRun{
		engineArgs: pinnedArgs,
		reportDir:  reportDir,
		changed:    changed,
		realArgs:   realPassArgs(floor, b.workers),
		th:         th,
		fp:         fp,
		head:       head,
		cache:      resolveCache(useCache, fp, out),
		out:        out,
	}
	v, gateErr := gr.mutateAll(ctx, packagesOf(changed))
	v.floor = floor
	if gateErr != nil {
		// What the packages before the failure already showed, then the reason
		// the run is void.
		v.incomplete = true
		reportVerdict(&v, out)
		return fail("%v", gateErr)
	}
	return reportVerdict(&v, out)
}

// fingerprintOrWarn returns nil, after one WARN, when the tree cannot be
// fingerprinted: the run goes on without the cache or mid-run edit detection.
func fingerprintOrWarn(ctx context.Context, root, engine, callerGoflags string, out io.Writer) *fingerprinter {
	fp, err := newFingerprinter(ctx, root, engine, callerGoflags)
	if err != nil {
		fmt.Fprintf(out, "WARN: cannot fingerprint the tree (%v) — result cache disabled, and edits made during the run cannot be detected\n", err)
	}
	return fp
}

// resolveCache keeps the disabled path visible in the transcript: a cached run
// and an uncached one must never be confused for each other, in either direction.
func resolveCache(useCache bool, fp *fingerprinter, out io.Writer) *resultCache {
	if !useCache {
		fmt.Fprintln(out, "mutatediff: result cache disabled (-no-cache) — every package in the diff will run")
		return nil
	}
	if fp == nil {
		return nil
	}
	return newResultCache(fp.root)
}

// verdictSet is one run's accumulated judgment, split the way reportVerdict
// consumes it.
type verdictSet struct {
	failures []mutantVerdict
	warnings []mutantVerdict
	unjudged []unjudgedPkg
	noViable int           // packages in which no mutant compiled
	floor    time.Duration // the run's ceiling floor, named in the timeout hint
	// incomplete marks a run that stopped early: its verdict never closes with
	// a summary line.
	incomplete bool
}

// unjudgedPkg is a vacuous package, with the counts that pick its remediation.
type unjudgedPkg struct {
	pkg      string
	timedOut int
	errored  int
}

// record adds one package's results and reports whether they are clean enough
// to cache: no failure or warning on changed lines and a judged package.
func (v *verdictSet) record(pkg string, failures, warnings []mutantVerdict, class pkgClass, t reportTally) bool {
	v.failures = append(v.failures, failures...)
	v.warnings = append(v.warnings, warnings...)
	switch class {
	case pkgJudged:
	case pkgVacuous:
		v.unjudged = append(v.unjudged, unjudgedPkg{pkg: pkg, timedOut: t.timedOut, errored: t.errored})
	case pkgNoViable:
		v.noViable++
	}
	return len(failures) == 0 && len(warnings) == 0 && class == pkgJudged
}

// gateRun is the per-run state the package loop threads through.
type gateRun struct {
	engineArgs []string
	reportDir  string
	changed    map[string][]lineRange
	realArgs   []string // engine flags of the pass that executes mutants
	th         throttle
	fp         *fingerprinter // nil when the tree could not be fingerprinted
	head       string         // the HEAD the scope came from; empty skips the at-HEAD checks
	cache      *resultCache
	out        io.Writer
}

// mutateAll walks the changed packages, consulting the result cache before each
// one and populating it only from a package whose changed lines came back
// entirely clean. "Entirely" is the load-bearing word: a survivor fails the
// gate, and so does an ERRORED mutant; a NOT COVERED or TIMED OUT mutant, a
// vacuous package or one in which no mutant compiled would have to be replayed
// for the report to stay honest — so none of them are stored, and a hit
// therefore contributes nothing at all to the verdict.
//
// The engine tests every mutant in the live module, so a package whose inputs
// moved while the engine ran voids the whole run. On any error the verdicts of
// the packages already judged are returned with it.
func (r *gateRun) mutateAll(ctx context.Context, pkgs []string) (verdictSet, error) {
	var v verdictSet
	for i, pkg := range pkgs {
		if err := r.checkAtHead(ctx, "before "+pkg+" was mutated"); err != nil {
			return v, err
		}
		before := r.fingerprint(pkg)
		if r.cache.hit(pkg, before.key, r.changed) {
			fmt.Fprintf(r.out, "mutatediff: %s cached PASS (skipped)\n", pkg)
			continue
		}
		f, w, ran, mErr := r.mutateUnmoved(ctx, pkg, before)
		if mErr != nil {
			return v, mErr
		}
		class, t := pkgVerdict(pkg, r.reportDir, r.out)
		if v.record(pkg, f, w, class, t) {
			r.cache.store(pkg, before.key, r.changed, r.out)
		}
		if shouldCool(ran, i, len(pkgs)) {
			// A cooldown cut short means the run was canceled, not that the next
			// package is ready: reporting a verdict over packages that never ran
			// would call an interrupted gate clean.
			if coolErr := r.th.coolDown(ctx, r.out); coolErr != nil {
				return v, fmt.Errorf("canceled during cooldown: %w", coolErr)
			}
		}
	}
	return v, r.checkAtHead(ctx, "after the last package was mutated")
}

// requireTreeAtHead fails when HEAD is no longer head or a gate input differs
// from it: the engine tests the tree, the gate judges head's changed lines.
func requireTreeAtHead(ctx context.Context, head string) error {
	dirty, err := treeAtHead(ctx, head)
	if err == nil && len(dirty) > 0 {
		err = fmt.Errorf("the working tree differs from HEAD (%s): the engine tests the tree while the gate judges HEAD's changed lines; commit, git stash -u or remove them, then re-run", listPaths(dirty))
	}
	return err
}

// checkAtHead is requireTreeAtHead during the run.
func (r *gateRun) checkAtHead(ctx context.Context, when string) error {
	if r.head == "" {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stopped %s: %w", when, err)
	}
	dirty, err := treeAtHead(ctx, r.head)
	if err == nil && len(dirty) > 0 {
		err = fmt.Errorf("the working tree stopped matching HEAD %s (%s); re-run", when, listPaths(dirty))
	}
	return err
}

// treeAtHead fails when HEAD has moved from head, and otherwise lists the gate
// inputs git reports as modified, staged, deleted, renamed or untracked.
func treeAtHead(ctx context.Context, head string) ([]string, error) {
	now, err := gitOutput(ctx, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	if now != head {
		return nil, fmt.Errorf("HEAD moved from %.7s to %.7s during the run; re-run", head, now)
	}
	// Not gitOutput: its trim would eat the status column of the first record.
	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "status", "--porcelain", "--untracked-files=all", "-z") // #nosec G204 -- literal arguments
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			detail = ": " + detail
		}
		return nil, fmt.Errorf("git status: %w%s", err, detail)
	}
	return gateInputsIn(raw), nil
}

// gateInputsIn reads `git status --porcelain -z` output.
func gateInputsIn(raw []byte) []string {
	var dirty []string
	records := strings.Split(string(raw), "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 4 {
			continue
		}
		names := []string{rec[3:]}
		if strings.ContainsAny(rec[:2], "RC") {
			// The source path follows as its own record.
			i++
			if i < len(records) {
				names = append(names, records[i])
			}
		}
		for _, name := range names {
			if isGateInput(name) {
				dirty = append(dirty, name)
			}
		}
	}
	return dirty
}

// isGateInput is the dirt that voids a run: any .go file the Go tool builds
// (none under a name starting with . or _, such as an editor's lock file),
// testdata/ entry, go.mod, go.sum, go.work or engine config anywhere in the
// repository (a nested module reaches the build through go.work).
func isGateInput(name string) bool {
	switch path.Base(name) {
	case "go.mod", "go.sum", "go.work", engineConfigName:
		return true
	}
	if strings.Contains("/"+name, "/testdata/") {
		return true
	}
	return strings.HasSuffix(name, ".go") && !strings.Contains("/"+name, "/.") && !strings.Contains("/"+name, "/_")
}

// listPaths names the first three paths and counts the rest.
func listPaths(paths []string) string {
	const shown = 3
	if len(paths) <= shown {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s, +%d more", strings.Join(paths[:shown], ", "), len(paths)-shown)
}

// fingerprint is pkg's snapshot before the engine runs. The zero snapshot's
// empty key never hits, is never stored and is never checked, so the package
// runs uncached and unchecked.
func (r *gateRun) fingerprint(pkg string) snapshot {
	if r.fp == nil {
		return snapshot{}
	}
	before, err := r.fp.keyFor(pkg)
	if err != nil {
		fmt.Fprintf(r.out, "WARN: could not fingerprint %s (%v) — running it uncached, and edits made while it runs cannot be detected\n", pkg, err)
		return snapshot{}
	}
	return before
}

// mutateUnmoved mutates pkg and then checks its inputs did not move. A moved
// tree is reported even when the engine failed, since the edit may be why; a
// cancel leads instead, since a stopped engine can leave the tree mid-state.
func (r *gateRun) mutateUnmoved(ctx context.Context, pkg string, before snapshot) (failures, warnings []mutantVerdict, ran bool, err error) {
	failures, warnings, ran, err = mutatePackage(ctx, r.engineArgs, pkg, r.reportDir, r.changed, r.realArgs, r.out)
	if err != nil && ctx.Err() != nil {
		if r.checkUnmoved(pkg, before) != nil {
			err = fmt.Errorf("%w; the tree may have been left changed (git status shows what moved)", err)
		}
		return nil, nil, false, err
	}
	if movedErr := r.checkUnmoved(pkg, before); movedErr != nil {
		if err != nil {
			return nil, nil, false, fmt.Errorf("%w; the engine also failed: %w", movedErr, err)
		}
		return nil, nil, false, movedErr
	}
	return failures, warnings, ran, err
}

// checkUnmoved fails when pkg's inputs, by content or by the size and
// modification time of its source, no longer match the snapshot taken before
// the engine ran.
func (r *gateRun) checkUnmoved(pkg string, before snapshot) error {
	if before.key == "" {
		return nil
	}
	after, err := r.fp.keyFor(pkg)
	if err != nil {
		return fmt.Errorf("could not re-fingerprint %s after its run: %w — its verdicts cannot be trusted; re-run", pkg, err)
	}
	if after != before {
		return fmt.Errorf("%s changed while it was being mutated — its verdicts mix two source states; re-run without editing the tree (git status shows what moved; a test killed mid-run can leave files behind)", pkg)
	}
	return nil
}

// erroredHint is the remediation for ERRORED mutants: the engine never judged
// them, and its own stderr carries the reason.
const erroredHint = "the engine's output above names the cause (a test binary killed by a signal or the memory limit, a go test that exited without a failed test, or one that could not start); fix it and re-run"

// reportVerdict prints every result and returns the process exit code. Vacuous
// packages are reported before failures: if the engine judged nothing, an empty
// failure list means nothing, and saying so is the point. Failures from other
// packages are still listed, so one re-run surfaces everything.
func reportVerdict(v *verdictSet, out io.Writer) int {
	timedOut := reportWarnings(v.warnings, out)
	if len(v.unjudged) > 0 {
		hinted := reportUnjudged(v.unjudged, v.floor, out)
		reportFailures(v.failures, hinted, out)
		return 1
	}
	if reportFailures(v.failures, false, out) {
		return 1
	}
	if v.incomplete {
		return 2
	}
	// Never claim a clean sweep while indeterminate mutants or untested packages
	// are outstanding.
	if timedOut == 0 && v.noViable == 0 {
		fmt.Fprintln(out, "mutatediff: all mutants on changed lines killed")
		return 0
	}
	if timedOut > 0 {
		fmt.Fprintf(out, "mutatediff: no surviving mutants on changed lines, but %d timed out without a verdict\n", timedOut)
	}
	if v.noViable > 0 {
		fmt.Fprintf(out, "mutatediff: no surviving mutants on changed lines, but %d package(s) produced no viable mutant\n", v.noViable)
	}
	return 0
}

// reportUnjudged names the vacuous packages and prints the remediation that
// matches their cause: the ceiling for timeouts, the engine's stderr for errors.
// It reports whether it printed the stderr hint.
func reportUnjudged(unjudged []unjudgedPkg, floor time.Duration, out io.Writer) (hinted bool) {
	fmt.Fprintln(out, "FAIL the engine returned no verdict for these packages — every mutant ended without a verdict (timed out or errored), so nothing was tested:")
	var timedOut, errored bool
	for _, p := range unjudged {
		fmt.Fprintf(out, "  %s\n", p.pkg)
		timedOut = timedOut || p.timedOut > 0
		errored = errored || p.errored > 0
	}
	if timedOut {
		fmt.Fprintf(out, "the ceiling is max(%d x suite, %s): raise %s above it, or re-run with MUTATE_CPU=0 to lift the CPU budget\n",
			engineTimeoutCoefficient, floor, ceilingFloorEnv)
	}
	if errored {
		fmt.Fprintln(out, erroredHint)
	}
	return errored
}

// reportFailures prints the blocking verdicts — survivors and ERRORED mutants in
// separate blocks — and reports whether there were any. hinted skips the stderr
// hint when reportUnjudged already printed it.
func reportFailures(failures []mutantVerdict, hinted bool, out io.Writer) bool {
	var lived, errored []mutantVerdict
	for _, f := range failures {
		if f.Status == statusErrored {
			errored = append(errored, f)
		} else {
			lived = append(lived, f)
		}
	}
	if len(lived) > 0 {
		fmt.Fprintln(out, "FAIL surviving mutants on changed lines:")
		for _, f := range lived {
			fmt.Fprintf(out, "  %s:%d %s\n", f.File, f.Line, f.Operator)
		}
	}
	if len(errored) > 0 {
		fmt.Fprintln(out, "FAIL mutants on changed lines the engine could not run to a verdict (ERRORED):")
		for _, f := range errored {
			fmt.Fprintf(out, "  %s:%d %s\n", f.File, f.Line, f.Operator)
		}
		if !hinted {
			fmt.Fprintln(out, erroredHint)
		}
	}
	return len(failures) > 0
}

// reportWarnings prints every non-blocking verdict and returns how many were
// indeterminate, which the caller needs in order not to claim a clean sweep.
func reportWarnings(warnings []mutantVerdict, out io.Writer) (timedOut int) {
	for _, w := range warnings {
		if w.Status == statusTimedOut {
			timedOut++
			fmt.Fprintf(out, "WARN timed out (indeterminate — the mutant may hang the code, or the ceiling was too tight): %s:%d %s\n",
				w.File, w.Line, w.Operator)
			continue
		}
		fmt.Fprintf(out, "WARN not covered: %s:%d %s\n", w.File, w.Line, w.Operator)
	}
	return timedOut
}

// pkgVerdict re-reads pkg's report and classifies the package over the whole
// report, logging a vacuous or no-viable-mutant package. A read or parse failure
// here is not fatal: mutatePackage has already judged the same file (or skipped
// the package), so this only ever adds a signal.
func pkgVerdict(pkg, reportDir string, out io.Writer) (pkgClass, reportTally) {
	reportJSON, err := os.ReadFile(reportPathFor(pkg, reportDir)) // #nosec G304 -- per-run os.MkdirTemp dir + package-derived name
	if err != nil {
		return pkgJudged, reportTally{}
	}
	t, err := tallyReport(reportJSON)
	if err != nil {
		return pkgJudged, reportTally{}
	}
	class := t.class()
	switch class {
	case pkgJudged:
	case pkgVacuous:
		fmt.Fprintf(out, "mutatediff: %s produced %d timed-out and %d errored mutants and zero verdicts\n", pkg, t.timedOut, t.errored)
	case pkgNoViable:
		fmt.Fprintf(out, "WARN %s: no mutant compiled (%d NOT VIABLE) — nothing in this package was tested; check the engine output if that is unexpected\n", pkg, t.notViable)
	}
	return class, t
}

// reportPathFor escapes the package path, so distinct packages never share a
// report and no name can leave reportDir.
func reportPathFor(pkg, reportDir string) string {
	name := "gremlins-" + url.PathEscape(strings.TrimPrefix(pkg, "./")) + ".json"
	return filepath.Join(reportDir, name)
}

// engineStopGrace is a variable so tests can shorten it.
var engineStopGrace = 10 * time.Second

// stopSignals cancel the run. A SIGHUP ignored at start (nohup) stays out:
// naming it to signal.Notify would re-arm it.
func stopSignals(hupIgnored bool) []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !hupIgnored {
		signals = append(signals, syscall.SIGHUP)
	}
	return signals
}

// errMissingReport marks a report file the engine exited zero without writing.
// It is deliberately distinct from fs.ErrNotExist: an unavailable engine binary
// also fails with a chain wrapping ENOENT, and that must stay fatal.
var errMissingReport = errors.New("engine exited zero without writing a report")

// runEngine invokes gremlins for pkg and returns the report it wrote. extra
// carries mode-specific flags (--dry-run, the timeout flags, the worker count).
// A non-zero exit whose report holds no KILLED or LIVED mutant but at least one
// TIMED OUT, ERRORED or NOT VIABLE one is gremlins' "no verdict" exit (19 from
// v0.8.0); the report is returned for judging. This keys on the report, not the
// exit status, which `go run` flattens to 1 when it wraps the engine. It cannot fire on
// a dry run, which produces no TIMED OUT, ERRORED or NOT VIABLE mutant. Only
// an engine that ran and exited counts: a failure to start stays fatal whatever
// file sits at reportPath.
func runEngine(ctx context.Context, engineArgs []string, pkg, reportPath string, extra []string, out io.Writer) ([]byte, error) {
	args := slices.Concat(engineArgs, []string{"unleash"}, extra, []string{"--output", reportPath, pkg})
	cmd := exec.CommandContext(ctx, args[0], args[1:]...) // #nosec G204 -- dev tool; engine comes from the Makefile pin, not user input
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	// gremlins traps SIGINT and kills each mutant's go test, which a bare kill
	// would orphan; Windows cannot deliver it, hence the fallback.
	cmd.Cancel = func() error {
		if cmd.Process.Signal(os.Interrupt) != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = engineStopGrace
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("engine for %s stopped: %w", pkg, ctx.Err())
	}
	reportJSON, readErr := os.ReadFile(reportPath) // #nosec G304 -- path built from a per-run os.MkdirTemp dir + package-derived name, not user input
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) && readErr == nil && noVerdict(reportJSON) {
			fmt.Fprintf(out, "mutatediff: %s engine exited non-zero with no verdict in its report — judging the report\n", pkg)
			return reportJSON, nil
		}
		return nil, fmt.Errorf("engine failed for %s: %w", pkg, runErr)
	}
	if readErr != nil {
		if errors.Is(readErr, fs.ErrNotExist) {
			return nil, fmt.Errorf("no report for %s: %w", pkg, errMissingReport)
		}
		return nil, fmt.Errorf("no report for %s: %w", pkg, readErr)
	}
	return reportJSON, nil
}

func mutatePackage(ctx context.Context, engineArgs []string, pkg, reportDir string, changed map[string][]lineRange, realArgs []string, out io.Writer) (failures, warnings []mutantVerdict, ran bool, err error) {
	// A dry run enumerates mutants without executing any, so it costs one coverage
	// pass (the package's real suite) instead of mutants x (build + suite). gremlins mutates the whole subtree
	// it is pointed at while the gate only judges changed lines, so most
	// invocations would otherwise pay for hundreds of mutants to rule on a handful
	// — a one-line edit in ./database enumerates 616 runnable mutants. Skipping
	// cannot change the verdict, since judge discards those mutants anyway.
	// One worker: a dry run executes no tests, so extra workers buy nothing.
	dryJSON, err := runEngine(ctx, engineArgs, pkg, reportPathFor(pkg, reportDir)+".dry",
		[]string{"--dry-run", workersFlag, "1"}, out)
	if err != nil {
		// A missing report after a zero exit is gremlins' shape for a package with
		// no mutatable statements (e.g. constants-only): it prints "No mutants in
		// scope: nothing was tested." and writes nothing. runEngine tags exactly that case with
		// errMissingReport; every other failure — including an engine binary whose
		// own error chain wraps ENOENT — stays fatal.
		if errors.Is(err, errMissingReport) {
			fmt.Fprintf(out, "mutatediff: %s produced no dry-run report (no mutatable statements), skipping\n", pkg)
			return nil, nil, false, nil
		}
		return nil, nil, false, err
	}
	onChanged, cErr := countOnChangedLines(dryJSON, pkg, changed)
	if cErr != nil {
		return nil, nil, false, fmt.Errorf("parse dry-run report for %s: %w", pkg, cErr)
	}
	if onChanged == 0 {
		fmt.Fprintf(out, "mutatediff: %s has no mutants on changed lines, skipping\n", pkg)
		return nil, nil, false, nil
	}

	fmt.Fprintf(out, "mutatediff: mutating %s (%d mutants on changed lines)\n", pkg, onChanged)
	reportJSON, err := runEngine(ctx, engineArgs, pkg, reportPathFor(pkg, reportDir),
		realArgs, out)
	if err != nil {
		return nil, nil, false, err
	}
	f, w, jerr := judge(reportJSON, pkg, changed)
	if jerr != nil {
		return nil, nil, false, fmt.Errorf("parse report for %s: %w", pkg, jerr)
	}
	return f, w, true, nil
}

// pinEngineInvocation fixes what every engine invocation reads beyond the
// wrapper's flags: the environment it inherits — the CPU budget and no
// GREMLINS_* variable, set on the wrapper's own environment — and the config
// file. It returns the engine argv and the repository root it resolved.
func pinEngineInvocation(ctx context.Context, b budget, engineArgs []string, out io.Writer) (pinned []string, root string, err error) {
	if budgetErr := b.apply(); budgetErr != nil {
		return nil, "", budgetErr
	}
	if envErr := unsetGremlinsEnv(out); envErr != nil {
		return nil, "", envErr
	}
	root, err = repoRoot(ctx)
	if err != nil {
		return nil, "", err
	}
	return withEngineConfig(engineArgs, root), root, nil
}

// unsetGremlinsEnv removes every GREMLINS_* variable from the wrapper's own
// environment, so no engine inherits one: the engine reads them as settings
// behind the wrapper's flags, and one named for a parent key blanks every
// setting under it.
func unsetGremlinsEnv(out io.Writer) error {
	var names []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		// The Makefile's own knobs, exported into its recipes: no engine setting.
		if slices.Contains([]string{"GREMLINS_VERSION", "GREMLINS_CMD", "GREMLINS_DIR", "GREMLINS_BIN"}, name) {
			continue
		}
		if isGremlinsEnvName(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if err := os.Unsetenv(name); err != nil {
			return fmt.Errorf("unset %s: %w", name, err)
		}
	}
	if len(names) > 0 {
		fmt.Fprintf(out, "mutatediff: ignoring GREMLINS_* environment variables: %s\n", strings.Join(names, ", "))
	}
	return nil
}

// isGremlinsEnvName reports whether the engine would read name as a setting.
// The match ignores case because Windows environment names do.
func isGremlinsEnvName(name string) bool {
	return strings.HasPrefix(strings.ToUpper(name), gremlinsEnvPrefix)
}

const (
	gremlinsEnvPrefix = "GREMLINS_"
	// engineConfigName is the engine's config file at the repository root.
	engineConfigName = ".gremlins.yaml"
)

// withEngineConfig pins the engine to the repository's .gremlins.yaml, which
// it then reads instead of searching /etc, the user's config and home
// directories and the module root, where the first file found wins. --config
// is a persistent root flag, placed before the subcommand.
func withEngineConfig(engineArgs []string, root string) []string {
	return append(slices.Clip(engineArgs), "--config="+filepath.Join(root, engineConfigName))
}

// realPassArgs is the engine flags of the pass that executes mutants: the
// ceiling rule, plus the worker count when one was asked for.
func realPassArgs(floor time.Duration, workers int) []string {
	return slices.Concat(gremlinsTimeoutArgs(floor), workerArgs(workers))
}

func fail(format string, a ...any) int {
	fmt.Fprintf(os.Stderr, "mutatediff: "+format+"\n", a...)
	return 2
}

func gitOutput(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", args...).Output() // #nosec G204 -- call-site literals plus the -base flag value, not user input
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}
