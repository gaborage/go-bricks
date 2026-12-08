package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// The result cache remembers packages whose mutants on changed lines were ALL
// judged clean, so amending a one-line fix on a 22-package branch re-mutates the
// package that moved instead of all 22. Every rule below exists because this is a
// gate: a false pass costs far more than a slow run, so the cache is built to be
// wrong only in the direction of doing work twice.
//
//  1. PASS only, and only a *fully* clean pass. A survivor or an ERRORED mutant
//     is never stored, and neither is a NOT COVERED or TIMED OUT mutant, a
//     vacuous package, or one in which no mutant compiled. A
//     timeout is indeterminate and load-dependent (timeout.go), so caching one
//     would let a laptop under thermal load mint a permanent pass for a mutant
//     that was never evaluated. Refusing every non-clean verdict also means a
//     hit contributes nothing to the report, so the verdict lines read as they
//     would have without the cache, except that the closing line claims only
//     the kills this run saw.
//  2. The key covers everything that can change a verdict: the package, the
//     content of every .go file (test files included — the package's own tests
//     are what kill its mutants; a dangling symlink is recorded by its target)
//     in the package subtree the engine mutates AND
//     in its transitive first-party dependency closure, testdata/ under those
//     dirs, the pinned engine command (which carries its version), the engine
//     config that selects the mutator set, the module pins, and the toolchain
//     and platform the verdict was produced on.
//  3. The judged line set is compared, not hashed. A cached pass proves only
//     that mutants on the lines judged *at cache time* died, so a run that would
//     judge a line the cached run did not is a MISS. See rangesCovered.
//  4. Every error, absence, or ambiguity is a miss. Nothing in this file can
//     turn a package that should run into one that does not.
//  5. Entries carry cacheSchema and are ignored when it differs, so a future
//     format change cannot be misread as a pass.
const (
	// cacheSchema is folded into the key AND stored in the entry. Bump it
	// whenever the entry format changes or a cached PASS starts meaning
	// something different.
	cacheSchema = 4
	// cacheDirName sits at the repo root. The repo's .gitignore is an allowlist
	// ("ignore everything, then un-ignore"), so this path is ignored without an
	// entry of its own — and must stay that way. cache_test.go pins it.
	cacheDirName = ".mutatediff-cache"
	// cacheTTL bounds how long an entry is trusted and how large the directory
	// grows. The key already covers every input that decides a verdict, so this
	// is hygiene rather than a correctness lever.
	cacheTTL = 30 * 24 * time.Hour
)

// cacheEntry is the on-disk record of one package's clean verdict. Key is stored
// inside the file that is named after it, so a truncated write, a stale filename,
// or a hand-edited file reads as a miss instead of as a pass for some other
// input set.
type cacheEntry struct {
	Schema  int                    `json:"schema"`
	Key     string                 `json:"key"`
	Package string                 `json:"package"`
	Ranges  map[string][]lineRange `json:"ranges"`
	Stored  time.Time              `json:"stored"`
}

// fingerprinter hashes the inputs that decide a package's verdict. The cache
// keys entries by it, and mutateAll compares it before and after each package
// to catch a working tree that moved under the engine.
type fingerprinter struct {
	root   string
	static string
	graph  *packageGraph
}

// newFingerprinter builds the fingerprinting machinery once per run.
func newFingerprinter(ctx context.Context, root, engine, callerGoflags string) (*fingerprinter, error) {
	graph, err := loadPackageGraph(ctx, root)
	if err != nil {
		return nil, err
	}
	return &fingerprinter{root: root, static: staticFingerprint(engine, callerGoflags), graph: graph}, nil
}

// resultCache is nil when caching is off or could not be initialized. Every
// method tolerates a nil receiver and an empty key, so the caller never
// branches on either: a disabled cache or an unkeyed package simply never hits
// and is never stored.
type resultCache struct {
	dir string
}

func newResultCache(root string) *resultCache {
	dir := filepath.Join(root, cacheDirName)
	pruneCache(dir)
	return &resultCache{dir: dir}
}

// repoRoot is the git top-level rather than the working directory, because the
// changed-line map this cache is keyed against comes from `git diff`, whose
// paths are repo-root relative. A root taken from the invocation directory would
// put package dirs and changed files in two different path spaces, and would
// also scatter one cache directory per directory the tool is run from.
//
// Symlinks are resolved because `go list` reports resolved directories: on macOS
// a /var/folders root would otherwise never be a prefix of the
// /private/var/folders paths it prints, and every package would look external.
func repoRoot(ctx context.Context) (string, error) {
	top, err := gitOutput(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", fmt.Errorf("resolve repository root: %w", err)
	}
	return resolved, nil
}

// hit reports whether pkg's mutants on the lines this run would judge have
// already been judged clean under identical inputs, which key fingerprints.
func (c *resultCache) hit(pkg, key string, changed map[string][]lineRange) bool {
	if c == nil || key == "" {
		return false
	}
	entry, err := readCacheEntry(filepath.Join(c.dir, key+".json"))
	if err != nil {
		return false
	}
	if entry.Schema != cacheSchema || entry.Key != key || entry.Package != pkg {
		return false
	}
	// A negative age is a clock that moved, which is exactly the ambiguity rule
	// 4 says to resolve by running the package.
	if age := time.Since(entry.Stored); age < 0 || age > cacheTTL {
		return false
	}
	return rangesCovered(scopedRanges(pkg, changed), entry.Ranges)
}

// store records a clean verdict under key. The caller decides what "clean"
// means, and that key still fingerprints the tree the verdict came from.
func (c *resultCache) store(pkg, key string, changed map[string][]lineRange, out io.Writer) {
	if c == nil || key == "" {
		return
	}
	entry := cacheEntry{
		Schema:  cacheSchema,
		Key:     key,
		Package: pkg,
		Ranges:  scopedRanges(pkg, changed),
		Stored:  time.Now().UTC(),
	}
	if writeErr := writeCacheEntry(c.dir, key, entry); writeErr != nil {
		fmt.Fprintf(out, "WARN: could not cache the result for %s: %v\n", displayPath(pkg), writeErr)
	}
}

// snapshot is one package's fingerprint. key hashes content and is the cache
// key; stamp adds the size and modification time of the same source files, so
// an edit put back before the engine exits still moves the snapshot. The zero
// snapshot marks a package that could not be fingerprinted.
type snapshot struct {
	key   string
	stamp string
}

// keyFor fingerprints every input that can change pkg's verdict. It deliberately
// does NOT include the worker count, the CPU budget, or the timeout ceiling:
// those move timings only, and a run with any timing-sensitive verdict (TIMED
// OUT, ERRORED, or a vacuous package) is never stored in the first place.
func (f *fingerprinter) keyFor(pkg string) (snapshot, error) {
	dirs, err := f.graph.closureDirs(pkgDirOf(pkg))
	if err != nil {
		return snapshot{}, err
	}
	h, stamp := sha256.New(), sha256.New()
	fmt.Fprintf(h, "mutatediff\x00schema=%d\x00pkg=%s\x00static=%s\n", cacheSchema, pkg, f.static)
	// Not go.work.sum: it holds checksums only, and the engine's own toolchain
	// resolution rewrites it during a run.
	for _, name := range []string{"go.mod", "go.sum", "go.work", engineConfigName} {
		if err := hashOptionalFile(h, stamp, filepath.Join(f.root, name), name); err != nil {
			return snapshot{}, err
		}
	}
	for _, d := range dirs {
		fmt.Fprintf(h, "dir=%s\n", d)
		if dirErr := hashPackageDir(h, stamp, f.root, d); dirErr != nil {
			return snapshot{}, dirErr
		}
	}
	return snapshot{key: hex.EncodeToString(h.Sum(nil)), stamp: hex.EncodeToString(stamp.Sum(nil))}, nil
}

// staticFingerprint folds in what is fixed for the run: the engine command
// (the Makefile's path carries the version; an overridden one may not), the
// toolchain and target platform that compiled the mutants, and the caller's
// GOFLAGS — which can carry -tags and so decide which files exist at all.
// keyFor reads the repo-level files on every call.
func staticFingerprint(engine, callerGoflags string) string {
	h := sha256.New()
	fmt.Fprintf(h, "schema=%d\n", cacheSchema)
	fmt.Fprintf(h, "engine=%s\n", engine)
	fmt.Fprintf(h, "toolchain=%s %s/%s\n", runtime.Version(), runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(h, "goflags=%s\n", callerGoflags)
	return hex.EncodeToString(h.Sum(nil))
}

// scopedRanges narrows the repo-wide changed-line map to the files this
// package's engine run judges. It mirrors changedMutants' own selector, which
// judges only the files in the package's own directory: a subpackage's files
// are its own run's to judge.
func scopedRanges(pkg string, changed map[string][]lineRange) map[string][]lineRange {
	dir := pkgDirOf(pkg)
	scoped := map[string][]lineRange{}
	for file, ranges := range changed {
		if path.Dir(file) == dir {
			scoped[file] = ranges
		}
	}
	return scoped
}

// rangesCovered is rule 3. A cached pass is evidence about the lines it judged
// and nothing else, so every line this run would judge must already be inside
// the cached run's ranges. An exact match or a narrower set hits; one extra line
// — a widened hunk, a file the cached run never saw — misses.
//
// The line-by-line walk is deliberate over interval arithmetic: hunks are small,
// and "is every line I am about to judge inside a line that was judged" is the
// property, stated as the property.
func rangesCovered(now, cached map[string][]lineRange) bool {
	for file, ranges := range now {
		judged, ok := cached[file]
		if !ok {
			return false
		}
		for _, r := range ranges {
			for line := r.Start; line < r.End; line++ {
				if !inRanges(line, judged) {
					return false
				}
			}
		}
	}
	return true
}

// pkgDirOf converts the engine's package argument ("." or "./config") into the
// repo-relative directory the rest of this file keys off.
func pkgDirOf(pkg string) string {
	dir := strings.TrimSuffix(strings.TrimPrefix(pkg, "./"), "/")
	if dir == "" {
		return "."
	}
	return dir
}

// ---- package graph ----

// listedPackage is the slice of `go list` output the cache reads.
type listedPackage struct {
	ImportPath string         `json:"ImportPath"`
	Dir        string         `json:"Dir"`
	Deps       []string       `json:"Deps"`
	Error      *listedError   `json:"Error"`
	DepsErrors []*listedError `json:"DepsErrors"`
}

type listedError struct {
	Err string `json:"Err"`
}

// loadError is the package's own load error, else its closure's first non-nil
// one, else "".
func (p *listedPackage) loadError() string {
	if p.Error != nil {
		return p.Error.Err
	}
	for _, e := range p.DepsErrors {
		if e != nil {
			return e.Err
		}
	}
	return ""
}

// packageGraph indexes one `go list -deps -test ./...` so every package's
// first-party dependency closure resolves without shelling out again per package.
type packageGraph struct {
	// dirOf maps an import path to its repo-relative directory, or "" for a
	// package outside the repo. Presence is what matters: an import path absent
	// from this map is an unresolvable dependency, which fails the key.
	dirOf map[string]string
	// depsOf is `go list`'s transitive dependency list, already flattened.
	depsOf map[string][]string
	// inDir groups import paths by directory; one directory holds the package
	// and the synthetic test packages `go list -test` emits for it.
	inDir map[string][]string
	// dirs is inDir's key set, sorted, for subtree prefix scans.
	dirs []string
	// loadErr maps an import path to the load error on it or its closure.
	loadErr map[string]string
}

// loadPackageGraph lists the module with test dependencies included. -test is
// what makes a test-only import (a fake, a fixture package) part of the closure:
// it changes what the package's own tests do, and the package's own tests are
// what decide whether a mutant lives.
//
// -e keeps one broken package from failing the whole listing: a package whose
// own entry or dependency closure carries a load error is recorded, and
// closureDirs refuses to fingerprint it, while every other package keeps its
// key. A dependency that vanishes from the listing altogether is rejected the
// same way. Only a module the command cannot resolve at all — no first-party
// package listed — disables the cache and mid-run edit detection for the run.
func loadPackageGraph(ctx context.Context, root string) (*packageGraph, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-e", "-deps", "-test", "-json=ImportPath,Dir,Deps,Error,DepsErrors", "./...")
	cmd.Dir = root
	// Without this, the WARN that reports fingerprinting turned off — the one
	// diagnostic a developer gets — reads only "exit status 1".
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			detail = ": " + detail
		}
		return nil, fmt.Errorf("go list for the package fingerprint: %w%s", err, detail)
	}
	g := &packageGraph{
		dirOf:   map[string]string{},
		depsOf:  map[string][]string{},
		inDir:   map[string][]string{},
		loadErr: map[string]string{},
	}
	var firstErr string
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var p listedPackage
		if decErr := dec.Decode(&p); errors.Is(decErr, io.EOF) {
			break
		} else if decErr != nil {
			return nil, fmt.Errorf("parse go list output: %w", decErr)
		}
		if msg := g.add(root, &p); msg != "" && firstErr == "" {
			firstErr = ": " + msg
		}
	}
	for d := range g.inDir {
		g.dirs = append(g.dirs, d)
	}
	sort.Strings(g.dirs)
	if len(g.dirs) == 0 {
		return nil, fmt.Errorf("go list for the package fingerprint produced no first-party packages%s", firstErr)
	}
	return g, nil
}

// add records one listed package and returns its load error, if any.
func (g *packageGraph) add(root string, p *listedPackage) string {
	msg := p.loadError()
	if msg != "" {
		g.loadErr[p.ImportPath] = msg
	}
	if p.Dir == "" {
		// Unresolvable: leave it out of dirOf so any dependent fails its key.
		return msg
	}
	rel := relativeDir(root, p.Dir)
	g.dirOf[p.ImportPath] = rel
	g.depsOf[p.ImportPath] = p.Deps
	if rel != "" {
		g.inDir[rel] = append(g.inDir[rel], p.ImportPath)
	}
	return msg
}

// relativeDir returns dir relative to root in slash form, or "" when dir is
// outside the repo (the standard library, the module cache).
func relativeDir(root, dir string) string {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		resolved = dir
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil {
		return ""
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return ""
	}
	return rel
}

// closureDirs returns every repo-relative directory whose contents can change
// pkgDir's verdict: the whole subtree the engine mutates (gremlins mutates
// recursively from the directory it is pointed at), plus the first-party
// transitive dependency closure of every package in that subtree. The closure
// matters because a mutant in X is killed by X's tests, but X's *behavior*
// changes when a package X imports changes.
func (g *packageGraph) closureDirs(pkgDir string) ([]string, error) {
	targets := g.subtree(pkgDir)
	if len(targets) == 0 {
		return nil, fmt.Errorf("no Go package listed under %q", pkgDir)
	}
	set := map[string]bool{}
	for _, importPath := range targets {
		if loadErr := g.loadFailure(importPath); loadErr != nil {
			return nil, loadErr
		}
		set[g.dirOf[importPath]] = true
		for _, dep := range g.depsOf[importPath] {
			dir, ok := g.dirOf[dep]
			if !ok {
				return nil, fmt.Errorf("dependency %q of %q is missing from the package listing", dep, importPath)
			}
			if dir != "" {
				set[dir] = true
			}
		}
	}
	delete(set, "")
	dirs := make([]string, 0, len(set))
	for d := range set {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return dirs, nil
}

// loadFailure reports a load error on importPath or on any of its dependencies.
func (g *packageGraph) loadFailure(importPath string) error {
	if msg, broken := g.loadErr[importPath]; broken {
		return fmt.Errorf("%s does not load: %s", importPath, msg)
	}
	for _, dep := range g.depsOf[importPath] {
		if msg, broken := g.loadErr[dep]; broken {
			return fmt.Errorf("dependency %s of %s does not load: %s", dep, importPath, msg)
		}
	}
	return nil
}

// subtree lists every import path declared at or below pkgDir. "." is the whole
// repo, which is what pointing the engine at the root directory would mutate.
func (g *packageGraph) subtree(pkgDir string) []string {
	var out []string
	for _, d := range g.dirs {
		if pkgDir == "." || d == pkgDir || strings.HasPrefix(d, pkgDir+"/") {
			out = append(out, g.inDir[d]...)
		}
	}
	return out
}

// ---- hashing ----

// hashPackageDir folds one directory's verdict-deciding inputs into h: every .go
// file in it, and everything under its testdata/. Test files are included
// because they are what kills mutants; testdata is included because a golden
// file decides an outcome exactly as source does. Every .go file in the
// directory is hashed, build-excluded ones too — over-invalidation costs a
// re-run, under-invalidation costs the gate — except a dangling symlink,
// recorded by its target, and a named pipe, socket or device, recorded by its
// type (see hashEntry).
//
// stamp, when not nil, receives the size and modification time of every .go
// file; testdata/ stays content-only, because a test may rewrite a fixture with
// identical bytes while the engine runs it.
func hashPackageDir(h, stamp io.Writer, root, relDir string) error {
	dir := filepath.Join(root, filepath.FromSlash(relDir))
	entries, err := os.ReadDir(dir) // sorted by name, so the digest is order-stable
	if err != nil {
		return fmt.Errorf("read %s: %w", displayPath(relDir), err)
	}
	for _, e := range entries {
		switch {
		// WalkDir would not descend into it, and its fixtures would leave the key.
		case e.Name() == "testdata" && e.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s: testdata is a symlink", displayPath(relDir))
		case e.IsDir():
			if e.Name() != "testdata" {
				continue
			}
			if walkErr := hashTree(h, filepath.Join(dir, e.Name()), path.Join(relDir, e.Name())); walkErr != nil {
				return walkErr
			}
		case strings.HasSuffix(e.Name(), ".go"):
			if fileErr := hashEntry(h, stamp, filepath.Join(dir, e.Name()), e.Type(), path.Join(relDir, e.Name())); fileErr != nil {
				return fileErr
			}
		}
	}
	return nil
}

// hashTree folds a whole directory tree in. WalkDir walks lexically, so the
// digest does not depend on filesystem ordering.
func hashTree(h io.Writer, absRoot, label string) error {
	return filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(absRoot, p)
		if relErr != nil {
			return relErr
		}
		return hashEntry(h, nil, p, d.Type(), path.Join(label, filepath.ToSlash(rel)))
	})
}

// hashEntry hashes the file at p, read through a live symlink. A dangling
// symlink, which cannot be opened (an editor's lock file often is one), is
// recorded by its target; a named pipe, socket or device, which an open could
// block on, by its type. Every record quotes its name, and a link its target,
// so a newline in either cannot pass for a second record.
func hashEntry(h, stamp io.Writer, p string, typ fs.FileMode, label string) error {
	if typ&fs.ModeSymlink != 0 {
		info, statErr := os.Stat(p)
		switch {
		case errors.Is(statErr, fs.ErrNotExist):
			target, linkErr := os.Readlink(p)
			if linkErr != nil {
				return linkErr
			}
			writeBothf(h, stamp, "%q -> %q\n", label, target)
			return nil
		case statErr == nil:
			typ = info.Mode().Type()
		}
	}
	if unopenable(typ) {
		writeBothf(h, stamp, "%q irregular %v\n", label, typ)
		return nil
	}
	return hashFile(h, stamp, p, label)
}

// unopenable reports the types hashEntry records instead of opening. Anything
// else, fs.ModeIrregular included (Windows sets it on reparse points), is read.
func unopenable(typ fs.FileMode) bool {
	return typ&(fs.ModeNamedPipe|fs.ModeSocket|fs.ModeDevice|fs.ModeCharDevice) != 0
}

// writeBothf records one line in h and, when it is not nil, in stamp.
func writeBothf(h, stamp io.Writer, format string, a ...any) {
	fmt.Fprintf(h, format, a...)
	if stamp != nil {
		fmt.Fprintf(stamp, format, a...)
	}
}

// hashOptionalFile folds a repo-level file in, recording its absence explicitly
// so "no go.work" and "an empty go.work" are different keys.
func hashOptionalFile(h, stamp io.Writer, abs, label string) error {
	err := hashFile(h, stamp, abs, label)
	if errors.Is(err, fs.ErrNotExist) {
		writeBothf(h, stamp, "%q absent\n", label)
		return nil
	}
	return err
}

// hashFile writes "<quoted label> <sha256>" into h, and "<quoted label> <size>
// <mtime>" into stamp when stamp is not nil. Digesting per file rather than
// streaming raw bytes keeps the path and the content unambiguously separated,
// so renaming a file cannot produce the same digest as editing it.
func hashFile(h, stamp io.Writer, abs, label string) error {
	f, err := os.Open(abs) // #nosec G304 -- paths come from `go list` output under the repo root, not user input
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if stamp != nil {
		info, statErr := f.Stat()
		if statErr != nil {
			return statErr
		}
		fmt.Fprintf(stamp, "%q %d %d\n", label, info.Size(), info.ModTime().UnixNano())
	}
	fileHash := sha256.New()
	if _, copyErr := io.Copy(fileHash, f); copyErr != nil {
		return copyErr
	}
	fmt.Fprintf(h, "%q %x\n", label, fileHash.Sum(nil))
	return nil
}

// ---- storage ----

func readCacheEntry(p string) (cacheEntry, error) {
	raw, err := os.ReadFile(p) // #nosec G304 -- <cache dir>/<hex key>.json, both derived in-process
	if err != nil {
		return cacheEntry{}, err
	}
	var e cacheEntry
	if unmarshalErr := json.Unmarshal(raw, &e); unmarshalErr != nil {
		return cacheEntry{}, unmarshalErr
	}
	return e, nil
}

// writeCacheEntry writes through a temp file and renames, so an interrupted run
// leaves either the previous entry or none — never a half-written one that a
// later run would have to parse.
func writeCacheEntry(dir, key string, e cacheEntry) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "entry-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, writeErr := tmp.Write(raw); writeErr != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return writeErr
	}
	if closeErr := tmp.Close(); closeErr != nil {
		_ = os.Remove(name)
		return closeErr
	}
	return os.Rename(name, filepath.Join(dir, key+".json"))
}

// pruneCache drops entries past the TTL. Best effort by design: a failure here
// costs disk, never correctness.
func pruneCache(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-cacheTTL)
	for _, e := range entries {
		info, infoErr := e.Info()
		if infoErr != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name())) // #nosec G703 -- dir is <repo root>/.mutatediff-cache and the name comes from its own listing
	}
}
