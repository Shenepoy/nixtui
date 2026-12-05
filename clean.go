package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Cleaning the store.
//
// Every option is priced before it runs: nixtui reads the GC roots, works out
// what would still be alive without the roots the option removes, and sums
// the sizes of everything else. "Alive" follows Nix's own rule with
// keep-derivations (the default): the closure of every root, plus the
// closure of the .drv that built each live path. The commands themselves
// are plain nix-env / nix-store calls, shown before they run.

const systemProfile = "/nix/var/nix/profiles/system"

const (
	cleanKeep = 5  // system generations kept by the recommended option
	cleanDays = 14 // age cut-off for the "older than" option
)

type GCRoot struct{ Link, Target string }

type Generation struct {
	Profile string // profile path (without -N-link)
	Num     int
	Link    string
	Target  string
	Time    time.Time
	Current bool
}

type CleanOption struct {
	Key     string
	Title   string
	Detail  string   // one line under the title
	Removes []string // root links the option deletes (shown before running)
	Freed   int64    // estimated bytes freed; -1 when it can't be estimated
	Script  string   // bash, run in the terminal
	Warn    string
}

type CleanReport struct {
	DeadPaths int
	DiskFree  int64
	SysGens   []Generation
	UserGens  []Generation
	Results   []GCRoot
	Options   []CleanOption
}

// ---- roots and generations ---------------------------------------------

func gcRoots() ([]GCRoot, error) {
	cmd := exec.Command("nix-store", "--gc", "--print-roots")
	b, err := cmd.Output() // stderr: temproot noise
	if err != nil {
		return nil, fmt.Errorf("nix-store --print-roots: %w", err)
	}
	return parseRoots(string(b)), nil
}

func parseRoots(out string) []GCRoot {
	var roots []GCRoot
	for _, l := range strings.Split(out, "\n") {
		link, target, ok := strings.Cut(l, " -> ")
		if !ok {
			continue
		}
		link = strings.Trim(strings.TrimSpace(link), `"`)
		target = strings.Trim(strings.TrimSpace(target), `"`)
		if strings.HasPrefix(target, storeDir+"/") {
			roots = append(roots, GCRoot{link, target})
		}
	}
	return roots
}

var reGenLink = regexp.MustCompile(`^(.+)-([0-9]+)-link$`)

// profileGenerations lists generation links in dir, grouped by profile.
func profileGenerations(dir string) []Generation {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	current := map[string]string{} // profile name -> its current link name
	var gens []Generation
	for _, e := range ents {
		m := reGenLink.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		link := filepath.Join(dir, e.Name())
		target, _ := os.Readlink(link)
		g := Generation{Profile: filepath.Join(dir, m[1]), Num: n, Link: link, Target: target}
		if fi, err := os.Lstat(link); err == nil {
			g.Time = fi.ModTime()
		}
		if _, ok := current[m[1]]; !ok {
			cur, _ := os.Readlink(filepath.Join(dir, m[1]))
			current[m[1]] = filepath.Base(cur)
		}
		g.Current = current[m[1]] == e.Name()
		gens = append(gens, g)
	}
	sort.Slice(gens, func(i, j int) bool {
		if gens[i].Profile != gens[j].Profile {
			return gens[i].Profile < gens[j].Profile
		}
		return gens[i].Num < gens[j].Num
	})
	return gens
}

func userProfileDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "nix", "profiles")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "nix", "profiles")
}

// keepLast returns the generations deleted by `--delete-generations +n`:
// all but the newest n of each profile, never the current one.
func keepLast(gens []Generation, n int) []Generation {
	byProfile := map[string][]Generation{}
	for _, g := range gens {
		byProfile[g.Profile] = append(byProfile[g.Profile], g)
	}
	var out []Generation
	for _, gs := range byProfile {
		for i, g := range gs { // gs is sorted by number
			if i < len(gs)-n && !g.Current {
				out = append(out, g)
			}
		}
	}
	return out
}

// olderThan returns the generations deleted by `--delete-generations Nd`:
// those older than the cut-off, except the one that was active at the
// cut-off (the newest older one) and the current one.
func olderThan(gens []Generation, cut time.Time) []Generation {
	byProfile := map[string][]Generation{}
	for _, g := range gens {
		byProfile[g.Profile] = append(byProfile[g.Profile], g)
	}
	var out []Generation
	for _, gs := range byProfile {
		activeAtCut := -1
		for i, g := range gs {
			if g.Time.Before(cut) {
				activeAtCut = i
			}
		}
		for i, g := range gs {
			if i < activeAtCut && !g.Current {
				out = append(out, g)
			}
		}
	}
	return out
}

func allOld(gens []Generation) []Generation {
	var out []Generation
	for _, g := range gens {
		if !g.Current {
			out = append(out, g)
		}
	}
	return out
}

var reResultLink = regexp.MustCompile(`^result(-[^/]*)?$`)

// resultLinks are `nix build` output links left in working directories.
func resultLinks(roots []GCRoot) []GCRoot {
	var out []GCRoot
	for _, r := range roots {
		if !strings.HasPrefix(r.Link, "/") || strings.HasPrefix(r.Link, "/nix/var/") ||
			strings.HasPrefix(r.Link, "/proc/") || strings.HasPrefix(r.Link, "/run/") {
			continue
		}
		if reResultLink.MatchString(filepath.Base(r.Link)) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Link < out[j].Link })
	return out
}

// ---- liveness model ----------------------------------------------------

// liveSet is what the GC keeps for these root targets: their closure plus,
// with keep-derivations, the closure of each live path's deriver.
func liveSet(targets []string) (map[string]bool, error) {
	live := map[string]bool{}
	if len(targets) == 0 {
		return live, nil
	}
	outs, err := nixStoreLines(append([]string{"-qR"}, targets...)...)
	if err != nil {
		return nil, err
	}
	for _, p := range outs {
		live[p] = true
	}
	derivers, _ := nixStoreLines(append([]string{"-q", "--deriver"}, outs...)...)
	var drvs []string
	seen := map[string]bool{}
	for _, d := range derivers {
		if strings.HasSuffix(d, ".drv") && !seen[d] {
			seen[d] = true
			if _, err := os.Stat(d); err == nil {
				drvs = append(drvs, d)
			}
		}
	}
	if len(drvs) > 0 {
		dc, err := nixStoreLines(append([]string{"-qR"}, drvs...)...)
		if err != nil {
			return nil, err
		}
		for _, p := range dc {
			live[p] = true
		}
	}
	return live, nil
}

// nixStoreLines runs nix-store in batches (argument lists can be long)
// and returns the store paths it prints.
func nixStoreLines(args ...string) ([]string, error) {
	var flags, paths []string
	for _, a := range args {
		if strings.HasPrefix(a, "/") {
			paths = append(paths, a)
		} else {
			flags = append(flags, a)
		}
	}
	var out []string
	for start := 0; start < len(paths); start += 2000 {
		end := min(start+2000, len(paths))
		cmd := exec.Command("nix-store", append(append([]string{}, flags...), paths[start:end]...)...)
		b, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("nix-store %s: %w", strings.Join(flags, " "), err)
		}
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, storeDir+"/") {
				out = append(out, strings.TrimSpace(l))
			}
		}
	}
	return out, nil
}

// freedWithout estimates the bytes a GC frees once the given root links are
// gone.
func freedWithout(roots []GCRoot, removed map[string]bool, sizes map[string]int64) (int64, int, error) {
	var targets []string
	seen := map[string]bool{}
	for _, r := range roots {
		// Only valid paths: nix-store -qR rejects the whole call otherwise.
		if _, ok := sizes[r.Target]; ok && !removed[r.Link] && !seen[r.Target] {
			seen[r.Target] = true
			targets = append(targets, r.Target)
		}
	}
	live, err := liveSet(targets)
	if err != nil {
		return 0, 0, err
	}
	var bytes int64
	n := 0
	for p, s := range sizes {
		if !live[p] {
			bytes += s
			n++
		}
	}
	return bytes, n, nil
}

func diskFree(path string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

// ---- report ------------------------------------------------------------

// ScanClean prices every cleaning option.
func ScanClean() (*CleanReport, error) {
	var (
		roots    []GCRoot
		rootsErr error
		sizes    map[string]int64
		sizesErr error
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() { defer wg.Done(); roots, rootsErr = gcRoots() }()
	go func() { defer wg.Done(); sizes, sizesErr = listSizes("--all") }()
	wg.Wait()
	if rootsErr != nil {
		return nil, rootsErr
	}
	if sizesErr != nil {
		return nil, fmt.Errorf("nix path-info --all: %w", sizesErr)
	}

	r := &CleanReport{DiskFree: diskFree(storeDir)}
	r.SysGens = profileGenerations(filepath.Dir(systemProfile))
	{ // only the system profile from that directory
		var sys []Generation
		for _, g := range r.SysGens {
			if g.Profile == systemProfile {
				sys = append(sys, g)
			}
		}
		r.SysGens = sys
	}
	r.UserGens = profileGenerations(userProfileDir())
	r.Results = resultLinks(roots)

	links := func(gs []Generation) []string {
		var l []string
		for _, g := range gs {
			l = append(l, g.Link)
		}
		return l
	}
	q := shellQuote
	userOld := allOld(r.UserGens)
	userCmds := func() string {
		seen := map[string]bool{}
		var b strings.Builder
		for _, g := range userOld {
			if !seen[g.Profile] {
				seen[g.Profile] = true
				fmt.Fprintf(&b, "nix-env -p %s --delete-generations old\n", q(g.Profile))
			}
		}
		return b.String()
	}()
	const boot = "sudo " + systemProfile + "/bin/switch-to-configuration boot   # drop deleted generations from the boot menu\n"
	const gc = "sudo nix-store --gc\n"

	keep := keepLast(r.SysGens, cleanKeep)
	cut := time.Now().Add(-cleanDays * 24 * time.Hour)
	older := olderThan(r.SysGens, cut)
	oldSys := allOld(r.SysGens)

	resultCmd := ""
	var resultL []string
	for _, l := range r.Results {
		resultL = append(resultL, l.Link)
		resultCmd += "rm -- " + q(l.Link) + "\n"
	}

	r.Options = []CleanOption{
		{Key: "gc", Title: "Collect garbage",
			Detail: "delete store paths nothing uses any more; every generation stays",
			Script: gc},
		{Key: "recommended", Title: fmt.Sprintf("Keep the last %d system generations, clear old user-profile generations, collect", cleanKeep),
			Detail:  fmt.Sprintf("removes %d system and %d user-profile generations; rollback to the last %d stays", len(keep), len(userOld), cleanKeep),
			Removes: append(links(keep), links(userOld)...),
			Script: fmt.Sprintf("sudo nix-env -p %s --delete-generations +%d\n", systemProfile, cleanKeep) +
				userCmds + boot + gc},
		{Key: "older", Title: fmt.Sprintf("System generations older than %d days, then collect", cleanDays),
			Detail:  fmt.Sprintf("removes %d system generations; keeps the one active %d days ago and everything since", len(older), cleanDays),
			Removes: links(older),
			Script:  fmt.Sprintf("sudo nix-env -p %s --delete-generations %dd\n", systemProfile, cleanDays) + boot + gc},
		{Key: "all", Title: "All old generations, then collect",
			Detail:  fmt.Sprintf("removes %d system and %d user-profile generations; frees the most", len(oldSys), len(userOld)),
			Warn:    "no rollback afterwards: only the current system remains in the boot menu",
			Removes: append(links(oldSys), links(userOld)...),
			Script:  fmt.Sprintf("sudo nix-env -p %s --delete-generations old\n", systemProfile) + userCmds + boot + gc},
		{Key: "results", Title: fmt.Sprintf("Remove %d build result link(s), then collect", len(r.Results)),
			Detail:  "`result` symlinks left by nix build keep their outputs alive",
			Removes: resultL,
			Script:  resultCmd + gc},
		{Key: "optimise", Title: "Optimise the store",
			Detail: "hard-link identical files; frees space without deleting anything, can take a while",
			Freed:  -1,
			Script: "sudo nix-store --optimise\n"},
	}

	// Price the options in parallel; each is one liveness computation.
	errs := make([]error, len(r.Options))
	var wg2 sync.WaitGroup
	for i := range r.Options {
		o := &r.Options[i]
		if o.Freed < 0 {
			continue
		}
		if o.Key == "results" && len(r.Results) == 0 {
			continue
		}
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			removed := map[string]bool{}
			for _, l := range o.Removes {
				removed[l] = true
			}
			var n int
			o.Freed, n, errs[i] = freedWithout(roots, removed, sizes)
			if o.Key == "gc" {
				r.DeadPaths = n
			}
		}()
	}
	wg2.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	// Drop options that would remove nothing beyond a plain GC.
	kept := r.Options[:0]
	for _, o := range r.Options {
		if o.Key == "gc" || o.Key == "optimise" || len(o.Removes) > 0 {
			kept = append(kept, o)
		}
	}
	r.Options = kept
	return r, nil
}

// CleanScript wraps an option's commands: echo each, stop on error, and
// show free space before and after.
func CleanScript(o CleanOption) string {
	var b strings.Builder
	b.WriteString("set -e\navail() { df -h --output=avail /nix/store | tail -1 | tr -d ' '; }\n")
	b.WriteString("before=$(avail)\n")
	for _, l := range strings.Split(strings.TrimSpace(o.Script), "\n") {
		cmd, _, _ := strings.Cut(l, "   #")
		fmt.Fprintf(&b, "echo %s\n%s\n", shellQuote("$ "+strings.TrimSpace(cmd)), cmd)
	}
	b.WriteString(`echo; echo "free space on /nix/store: $before → $(avail)"` + "\n")
	return b.String()
}

// cliClean prints the priced options, or runs one with --run KEY.
func cliClean(args []string) error {
	run, yes := "", false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--run":
			if i+1 >= len(args) {
				return fmt.Errorf("--run needs an option key")
			}
			i++
			run = args[i]
		case "--yes", "-y":
			yes = true
		default:
			return fmt.Errorf("unknown argument %q", args[i])
		}
	}
	fmt.Fprintln(os.Stderr, "measuring what can be freed…")
	r, err := ScanClean()
	if err != nil {
		return err
	}
	if run == "" {
		fmt.Printf("free on /nix/store: %s · %d system and %d user-profile generations\n\n",
			humanBytes(r.DiskFree), len(r.SysGens), len(r.UserGens))
		for _, o := range r.Options {
			fmt.Printf("%-12s %10s  %s\n%-12s %10s  %s\n", o.Key, freedLabel(o.Freed), o.Title, "", "", o.Detail)
			if o.Warn != "" {
				fmt.Printf("%-12s %10s  ! %s\n", "", "", o.Warn)
			}
		}
		fmt.Println("\nrun one with: nixtui clean --run <key>   (or Store tab → c)")
		return nil
	}
	for _, o := range r.Options {
		if o.Key != run {
			continue
		}
		fmt.Printf("%s — frees %s\n\n%s\n", o.Title, freedLabel(o.Freed), strings.TrimSpace(o.Script))
		if o.Warn != "" {
			fmt.Println("\n! " + o.Warn)
		}
		if !yes {
			fmt.Print("\nrun these commands? [y/N] ")
			var ans string
			fmt.Scanln(&ans)
			if !strings.EqualFold(strings.TrimSpace(ans), "y") {
				return fmt.Errorf("cancelled")
			}
		}
		cmd := exec.Command("bash", "-c", CleanScript(o))
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	}
	return fmt.Errorf("no option %q (see nixtui clean)", run)
}

func freedLabel(n int64) string {
	if n < 0 {
		return "varies"
	}
	return "~" + humanBytes(n)
}
