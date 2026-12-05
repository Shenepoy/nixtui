package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Upgrades: NixOS release, flake inputs, kernel, NVIDIA driver, Flatpak apps.
//
// Everything that changes the system edits the working copy only (flake.nix,
// flake.lock, or the module that sets the option). Nothing is switched until
// the user applies, so every step shows up in the Changes tab and can be
// reverted with git.

// ---- report -----------------------------------------------------------

type FlakeInput struct {
	Name     string
	Ref      string // branch/tag the input follows, if any
	Rev      string
	Modified time.Time
}

type FlatpakUpdate struct{ App, Version string }

// UpgradeReport is one scan of everything that can be upgraded.
type UpgradeReport struct {
	Channel  string    // current nixpkgs channel, e.g. nixos-26.11
	EOL      time.Time // end of support for Channel (zero for unstable)
	Releases []string  // stable releases that exist, newest last
	ChanErr  string

	Inputs   []FlakeInput
	InputErr string

	StateVersion string

	Kernel     string            // running config's kernel version
	KernelAttr string            // pkgs.<attr> set in boot.kernelPackages, "" if not set
	KernelFile string            // module that sets it
	Kernels    map[string]string // candidate attr -> kernel version ("" = unavailable)

	NvidiaOn      bool
	Nvidia        string // configured driver version
	NvidiaExpr    string // the hardware.nvidia.package expression
	NvidiaFile    string
	NvidiaOpen    bool
	NvidiaVariant map[string]string // nvidiaPackages.<v> -> version
	NvidiaLatest  string            // newest release on download.nvidia.com

	EvalErr string

	Flatpak    []FlatpakUpdate
	FlatpakOK  bool // flatpak is installed
	FlatpakErr string
}

var kernelChoices = []string{
	"linuxPackages", "linuxPackages_latest", "linuxPackages_zen",
	"linuxPackages_xanmod", "linuxPackages_xanmod_latest", "linuxPackages_lqx",
	"linuxPackages_hardened",
}

var nvidiaChoices = []string{"stable", "production", "latest", "new_feature", "beta"}

// ScanUpgrades gathers the report. The slow parts run in parallel and each
// records its own error, so one failure doesn't hide the rest.
func ScanUpgrades(cfg Config) *UpgradeReport {
	r := &UpgradeReport{}
	if b, err := os.ReadFile(filepath.Join(cfg.Repo, "flake.nix")); err == nil {
		if m := reChannel.FindSubmatch(b); m != nil {
			r.Channel = string(m[1])
			r.EOL = releaseEOL(r.Channel)
		}
	}
	r.Inputs, _ = readFlakeInputs(cfg.Repo)
	if r.Inputs == nil {
		r.InputErr = "no flake.lock in " + tildePath(cfg.Repo)
	}
	r.KernelFile, r.KernelAttr = findKernel(cfg.Repo)
	if f, expr, ok := findNvidia(cfg.Repo); ok {
		r.NvidiaFile, r.NvidiaExpr = f, expr
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		r.Releases, r.ChanErr = stableReleases(time.Now())
	}()
	go func() {
		defer wg.Done()
		r.evalSystem(cfg)
		if r.NvidiaOn {
			r.NvidiaLatest, _ = nvidiaLatest()
		}
	}()
	go func() {
		defer wg.Done()
		r.Flatpak, r.FlatpakOK, r.FlatpakErr = flatpakUpdates()
	}()
	wg.Wait()
	return r
}

// evalSystem asks Nix for versions in the configured system without building.
func (r *UpgradeReport) evalSystem(cfg Config) {
	quote := func(xs []string) string {
		var q []string
		for _, x := range xs {
			q = append(q, strconv.Quote(x))
		}
		return strings.Join(q, " ")
	}
	expr := `sys: let
  c = sys.config; p = sys.pkgs;
  try = e: let r = builtins.tryEval e; in if r.success then r.value else null;
  nv = c.boot.kernelPackages.nvidiaPackages or {};
  on = builtins.elem "nvidia" (c.services.xserver.videoDrivers or []);
in {
  stateVersion = c.system.stateVersion;
  kernel = try c.boot.kernelPackages.kernel.version;
  nvidiaOn = on;
  nvidia = if on then try c.hardware.nvidia.package.version else null;
  nvidiaOpen = try c.hardware.nvidia.open;
  variants = builtins.listToAttrs (map (v: { name = v; value = if nv ? ${v} then try nv.${v}.version else null; }) [ ` + quote(nvidiaChoices) + ` ]);
  kernels = builtins.listToAttrs (map (k: { name = k; value = if p ? ${k} then try p.${k}.kernel.version else null; }) [ ` + quote(kernelChoices) + ` ]);
}`
	if out, err := run(cfg.Repo, "git", "add", "-A"); err != nil {
		r.EvalErr = "git add failed: " + firstLines(out, 3)
		return
	}
	out, err := runSplit(cfg.Repo, "nix", "eval", "--json",
		".#nixosConfigurations."+cfg.Host, "--apply", expr)
	if err != nil {
		r.EvalErr = firstLines(lastLines(out, 8), 8)
		return
	}
	var v struct {
		StateVersion string             `json:"stateVersion"`
		Kernel       *string            `json:"kernel"`
		NvidiaOn     bool               `json:"nvidiaOn"`
		Nvidia       *string            `json:"nvidia"`
		NvidiaOpen   *bool              `json:"nvidiaOpen"`
		Variants     map[string]*string `json:"variants"`
		Kernels      map[string]*string `json:"kernels"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		r.EvalErr = "unexpected nix eval output: " + err.Error()
		return
	}
	deref := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	r.StateVersion = v.StateVersion
	r.Kernel = deref(v.Kernel)
	r.NvidiaOn = v.NvidiaOn
	r.Nvidia = deref(v.Nvidia)
	r.NvidiaOpen = v.NvidiaOpen != nil && *v.NvidiaOpen
	r.NvidiaVariant = map[string]string{}
	for k, s := range v.Variants {
		r.NvidiaVariant[k] = deref(s)
	}
	r.Kernels = map[string]string{}
	for k, s := range v.Kernels {
		r.Kernels[k] = deref(s)
	}
}

// runSplit runs a command and returns stdout, or stderr when it fails, so
// JSON output isn't mixed with Nix's warnings.
func runSplit(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return strings.TrimSpace(stderr.String()), err
	}
	return strings.TrimSpace(string(out)), nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// ---- releases ---------------------------------------------------------

var reRelease = regexp.MustCompile(`^nixos-([0-9]{2})\.(05|11)$`)

// releaseEOL: YY.05 is supported until 31 Dec of that year, YY.11 until
// 30 Jun of the next.
func releaseEOL(ch string) time.Time {
	m := reRelease.FindStringSubmatch(ch)
	if m == nil {
		return time.Time{}
	}
	y, _ := strconv.Atoi(m[1])
	if m[2] == "05" {
		return time.Date(2000+y, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	return time.Date(2001+y, 6, 30, 0, 0, 0, 0, time.UTC)
}

var channelURL = "https://channels.nixos.org/"

// stableReleases returns the stable channels that exist around now (the
// channels server answers 404 for ones that don't).
func stableReleases(now time.Time) ([]string, string) {
	yy := now.Year() % 100
	var cands []string
	for y := yy - 1; y <= yy+1; y++ {
		cands = append(cands, fmt.Sprintf("nixos-%02d.05", y), fmt.Sprintf("nixos-%02d.11", y))
	}
	ok := make([]bool, len(cands))
	fails := 0
	var mu sync.Mutex
	var wg sync.WaitGroup
	client := &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for i, c := range cands {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodHead, channelURL+c, nil)
			req.Header.Set("User-Agent", "nixtui")
			resp, err := client.Do(req)
			if err != nil {
				mu.Lock()
				fails++
				mu.Unlock()
				return
			}
			resp.Body.Close()
			ok[i] = resp.StatusCode < 400
		}()
	}
	wg.Wait()
	var out []string
	for i, c := range cands {
		if ok[i] {
			out = append(out, c)
		}
	}
	if fails == len(cands) {
		return nil, "can't reach channels.nixos.org"
	}
	return out, ""
}

// SetChannel moves flake.nix to another nixpkgs channel and re-locks.
// Inputs that track the matching release branch (home-manager's
// release-YY.MM and the like) move with it. Returns the lines changed.
func SetChannel(repo, from, to string) ([]string, error) {
	p := filepath.Join(repo, "flake.nix")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	src, changed := rewriteChannel(string(b), from, to)
	if len(changed) == 0 {
		return nil, fmt.Errorf("no input in flake.nix follows %s", from)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		return nil, err
	}
	// `nix flake lock` re-locks exactly the inputs whose URL changed.
	if out, err := run(repo, "nix", "flake", "lock"); err != nil {
		_ = os.WriteFile(p, b, 0o644)
		return nil, fmt.Errorf("nix flake lock failed (flake.nix restored):\n%s", lastLines(out, 6))
	}
	return changed, nil
}

func rewriteChannel(src, from, to string) (string, []string) {
	ver := func(ch string) string { return strings.TrimPrefix(ch, "nixos-") }
	relFrom := "release-" + ver(from)
	relTo := "release-" + ver(to)
	if to == "nixos-unstable" {
		relTo = "master"
	}
	lines := strings.Split(src, "\n")
	var changed []string
	for i, l := range lines {
		n := l
		if strings.Contains(n, "/"+from) {
			n = strings.ReplaceAll(n, "/"+from, "/"+to)
		}
		if reRelease.MatchString(from) && strings.Contains(n, "/"+relFrom) {
			n = strings.ReplaceAll(n, "/"+relFrom, "/"+relTo)
		}
		if n != l {
			lines[i] = n
			changed = append(changed, strings.TrimSpace(n))
		}
	}
	return strings.Join(lines, "\n"), changed
}

// ---- flake inputs -----------------------------------------------------

func readFlakeInputs(repo string) ([]FlakeInput, error) {
	b, err := os.ReadFile(filepath.Join(repo, "flake.lock"))
	if err != nil {
		return nil, err
	}
	return parseFlakeLock(b)
}

func parseFlakeLock(b []byte) ([]FlakeInput, error) {
	var lock struct {
		Root  string `json:"root"`
		Nodes map[string]struct {
			Inputs map[string]json.RawMessage `json:"inputs"`
			Locked struct {
				Rev          string `json:"rev"`
				LastModified int64  `json:"lastModified"`
			} `json:"locked"`
			Original struct {
				Ref string `json:"ref"`
			} `json:"original"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(b, &lock); err != nil {
		return nil, err
	}
	root, ok := lock.Nodes[lock.Root]
	if !ok {
		return nil, errors.New("flake.lock has no root node")
	}
	var out []FlakeInput
	for name, raw := range root.Inputs {
		var key string
		if json.Unmarshal(raw, &key) != nil {
			continue // a `follows` path, not an input of its own
		}
		n := lock.Nodes[key]
		in := FlakeInput{Name: name, Ref: n.Original.Ref, Rev: n.Locked.Rev}
		if n.Locked.LastModified > 0 {
			in.Modified = time.Unix(n.Locked.LastModified, 0)
		}
		out = append(out, in)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// UpdateInputs runs `nix flake update` for the named inputs (all when none).
func UpdateInputs(repo string, names ...string) (string, error) {
	return run(repo, "nix", append([]string{"flake", "update"}, names...)...)
}

func age(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "?"
	}
	d := now.Sub(t)
	switch {
	case d < time.Hour:
		return "just now"
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return fmt.Sprintf("%dmo ago", int(d.Hours()/24/30))
	}
}

// ---- finding and editing options in Nix source ------------------------

var reKernel = regexp.MustCompile(`boot\.kernelPackages\s*=\s*pkgs\.([A-Za-z0-9_]+)\s*;`)

func findKernel(repo string) (file, attr string) {
	for _, f := range NixFiles(repo) {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if m := reKernel.FindSubmatch(stripComments(b)); m != nil {
			return f, string(m[1])
		}
	}
	return "", ""
}

// SetKernel rewrites `boot.kernelPackages = pkgs.<attr>;` in file.
func SetKernel(file, attr string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	loc := reKernel.FindSubmatchIndex(stripComments(b))
	if loc == nil {
		return errors.New("boot.kernelPackages = pkgs.…; not found in " + file)
	}
	out := string(b[:loc[2]]) + attr + string(b[loc[3]:])
	return os.WriteFile(file, []byte(out), 0o644)
}

// stripComments blanks out # and /* */ comments (keeping offsets) so
// regexes don't match commented-out settings.
func stripComments(b []byte) []byte {
	out := append([]byte(nil), b...)
	scanNix(string(b), 0, func(int, int) bool { return true }, func(i int) { out[i] = ' ' })
	return out
}

// scanNix walks src from start, calling code(i, depth) for every byte that
// is code (not string or comment) until it returns false. depth counts
// open { [ ( relative to start. comment(i) is called for comment bytes.
// Strings are skipped, including ”indented” ones; interpolations inside
// strings aren't tracked (rare in the options edited here).
func scanNix(src string, start int, code func(i, depth int) bool, comment func(i int)) {
	depth := 0
	for i := start; i < len(src); i++ {
		c := src[i]
		switch {
		case c == '#':
			for ; i < len(src) && src[i] != '\n'; i++ {
				if comment != nil {
					comment(i)
				}
			}
			continue
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			stop := len(src)
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			for ; i < stop; i++ {
				if comment != nil {
					comment(i)
				}
			}
			i--
			continue
		case c == '"':
			for i++; i < len(src) && src[i] != '"'; i++ {
				if src[i] == '\\' {
					i++
				}
			}
			continue
		case c == '\'' && i+1 < len(src) && src[i+1] == '\'':
			for i += 2; i+1 < len(src); i++ {
				if src[i] == '\'' && src[i+1] == '\'' {
					if i+2 < len(src) && strings.ContainsRune("'$\\", rune(src[i+2])) {
						i += 2 // escaped: ''' ''$ ''\
						continue
					}
					i++
					break
				}
			}
			continue
		}
		if c == '{' || c == '[' || c == '(' {
			depth++
		}
		if !code(i, depth) {
			return
		}
		if c == '}' || c == ']' || c == ')' {
			depth--
		}
	}
}

// valueEnd returns the index of the `;` ending the value that starts at i.
func valueEnd(src string, i int) int {
	end := -1
	scanNix(src, i, func(j, depth int) bool {
		if src[j] == ';' && depth == 0 {
			end = j
			return false
		}
		return depth >= 0
	}, nil)
	return end
}

var (
	reNvidiaFlat  = regexp.MustCompile(`\bhardware\.nvidia\.package\s*=`)
	reNvidiaBlock = regexp.MustCompile(`\bhardware\.nvidia\s*=\s*\{`)
	rePackageAttr = regexp.MustCompile(`^package\s*=`)
)

// nvidiaValue locates the hardware.nvidia.package value in src: either
// `hardware.nvidia.package = …;` or `package = …;` inside a
// `hardware.nvidia = { … };` block. Returns the value's byte range.
func nvidiaValue(src string) (int, int, bool) {
	clean := string(stripComments([]byte(src)))
	if loc := reNvidiaFlat.FindStringIndex(clean); loc != nil {
		if end := valueEnd(src, loc[1]); end > 0 {
			return loc[1], end, true
		}
	}
	loc := reNvidiaBlock.FindStringIndex(clean)
	if loc == nil {
		return 0, 0, false
	}
	open := loc[1] - 1
	start := -1
	scanNix(src, open+1, func(j, depth int) bool {
		if depth < 0 {
			return false
		}
		if depth == 0 && (j == open+1 || !isIdent(src[j-1])) {
			if m := rePackageAttr.FindStringIndex(src[j:]); m != nil {
				start = j + m[1]
				return false
			}
		}
		return true
	}, nil)
	if start < 0 {
		return 0, 0, false
	}
	end := valueEnd(src, start)
	if end < 0 {
		return 0, 0, false
	}
	return start, end, true
}

func isIdent(c byte) bool {
	return c == '_' || c == '-' || c == '.' || c == '\'' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func findNvidia(repo string) (file, expr string, ok bool) {
	for _, f := range NixFiles(repo) {
		b, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(b), "nvidia") {
			continue
		}
		if s, e, found := nvidiaValue(string(b)); found {
			return f, strings.TrimSpace(string(b)[s:e]), true
		}
	}
	return "", "", false
}

var reModuleArgs = regexp.MustCompile(`^((?:\s*#[^\n]*\n)*\s*)\{([^}]*)\}(\s*:)`)

// ensureArg makes sure a module's argument set includes name.
func ensureArg(src, name string) (string, error) {
	m := reModuleArgs.FindStringSubmatchIndex(src)
	if m == nil {
		return "", errors.New("can't find the module's { … }: argument set")
	}
	args := src[m[4]:m[5]]
	if regexp.MustCompile(`\b` + name + `\b`).MatchString(args) {
		return src, nil
	}
	return src[:m[4]] + " " + name + "," + args + src[m[5]:], nil
}

// SetNvidiaExpr replaces the hardware.nvidia.package value in file.
func SetNvidiaExpr(file, expr string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	src := string(b)
	s, e, ok := nvidiaValue(src)
	if !ok {
		return errors.New("hardware.nvidia.package not found in " + file)
	}
	src = src[:s] + " " + expr + src[e:]
	if strings.Contains(expr, "config.") {
		if src, err = ensureArg(src, "config"); err != nil {
			return err
		}
	}
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		return err
	}
	if FormatterAvailable() {
		_, _ = FormatFile(file)
	}
	return nil
}

var reVariant = regexp.MustCompile(`nvidiaPackages\.([A-Za-z0-9_]+)\s*$`)
var rePinVersion = regexp.MustCompile(`version\s*=\s*"([^"]+)"`)

// describeNvidia names the current expression for display: "stable",
// "pinned 595.99.02", or "custom".
func describeNvidia(expr string) string {
	switch {
	case expr == "":
		return "nixpkgs default"
	case strings.Contains(expr, "mkDriver"):
		if m := rePinVersion.FindStringSubmatch(expr); m != nil {
			return "pinned " + m[1]
		}
		return "pinned"
	default:
		if m := reVariant.FindStringSubmatch(expr); m != nil {
			return "nixpkgs " + m[1]
		}
		return "custom"
	}
}

// ---- NVIDIA upstream --------------------------------------------------

var nvidiaLatestURL = "https://download.nvidia.com/XFree86/Linux-x86_64/latest.txt"

func nvidiaLatest() (string, error) {
	client := &http.Client{Timeout: 8 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, nvidiaLatestURL, nil)
	req.Header.Set("User-Agent", "nixtui")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var buf [256]byte
	n, _ := resp.Body.Read(buf[:])
	f := strings.Fields(string(buf[:n]))
	if resp.StatusCode != 200 || len(f) == 0 {
		return "", fmt.Errorf("download.nvidia.com: %s", resp.Status)
	}
	return f[0], nil
}

// NvidiaPinExpr builds a mkDriver expression for version, fetching the
// source hashes the way nixpkgs does (the .run installers and the NVIDIA
// GitHub repos at that tag). It keeps the hash fields the old expression
// had; for a fresh pin it adds the ones the config needs.
func NvidiaPinExpr(version, oldExpr string, open bool) (string, error) {
	type field struct{ name, kind, target string }
	runURL := func(arch string) string {
		return fmt.Sprintf("https://download.nvidia.com/XFree86/Linux-%s/%s/NVIDIA-Linux-%s-%s.run", arch, version, arch, version)
	}
	all := []field{
		{"sha256_64bit", "file", runURL("x86_64")},
		{"sha256_aarch64", "file", runURL("aarch64")},
		{"openSha256", "github", "open-gpu-kernel-modules"},
		{"settingsSha256", "github", "nvidia-settings"},
		{"persistencedSha256", "github", "nvidia-persistenced"},
	}
	pinned := strings.Contains(oldExpr, "mkDriver")
	var want []field
	for _, f := range all {
		keep := pinned && strings.Contains(oldExpr, f.name)
		fresh := !pinned && (f.name != "sha256_aarch64") && (f.name != "openSha256" || open)
		if keep || fresh || f.name == "sha256_64bit" {
			want = append(want, f)
		}
	}
	hashes := make([]string, len(want))
	errs := make([]error, len(want))
	var wg sync.WaitGroup
	for i, f := range want {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out string
			var err error
			if f.kind == "file" {
				out, err = runSplit("", "nix", "store", "prefetch-file", "--json", "--hash-type", "sha256", f.target)
			} else {
				out, err = runSplit("", "nix", "flake", "prefetch", "--json", "github:NVIDIA/"+f.target+"/"+version)
			}
			if err != nil {
				errs[i] = fmt.Errorf("%s: %s", f.name, lastLines(out, 3))
				return
			}
			var v struct {
				Hash string `json:"hash"`
			}
			if json.Unmarshal([]byte(out), &v) != nil || v.Hash == "" {
				errs[i] = fmt.Errorf("%s: no hash in prefetch output", f.name)
				return
			}
			hashes[i] = v.Hash
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("config.boot.kernelPackages.nvidiaPackages.mkDriver {\n")
	fmt.Fprintf(&b, "  version = %q;\n", version)
	for i, f := range want {
		fmt.Fprintf(&b, "  %s = %q;\n", f.name, hashes[i])
	}
	b.WriteString("}")
	return b.String(), nil
}

// ---- Flatpak ----------------------------------------------------------

func flatpakUpdates() ([]FlatpakUpdate, bool, string) {
	if _, err := exec.LookPath("flatpak"); err != nil {
		return nil, false, ""
	}
	out, err := runSplit("", "flatpak", "remote-ls", "--updates", "--columns=application,version")
	if err != nil {
		return nil, true, firstLines(out, 3)
	}
	return parseFlatpak(out), true, ""
}

func parseFlatpak(out string) []FlatpakUpdate {
	var ups []FlatpakUpdate
	seen := map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(l, "\t")
		app := strings.TrimSpace(f[0])
		if app == "" || app == "Application ID" || seen[app] {
			continue
		}
		seen[app] = true
		u := FlatpakUpdate{App: app}
		if len(f) > 1 {
			u.Version = strings.TrimSpace(f[1])
		}
		ups = append(ups, u)
	}
	return ups
}

// ---- preview ----------------------------------------------------------

var reANSI = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// PreviewUpgrade shows what applying the working copy would change versus
// the running system. If the new system is already in the store (built
// before), the diff is exact; otherwise it comes from a dry run, which
// lists only what still has to be built or downloaded.
func PreviewUpgrade(cfg Config) (string, error) {
	if out, err := run(cfg.Repo, "git", "add", "-A"); err != nil {
		return "git add failed:\n" + out, err
	}
	attr := fmt.Sprintf(".#nixosConfigurations.%s.config.system.build.toplevel", cfg.Host)
	outPath, err := runSplit(cfg.Repo, "nix", "eval", "--raw", attr+".outPath")
	if err != nil {
		return "evaluation failed:\n" + lastLines(outPath, 10), err
	}
	cur, _ := filepath.EvalSymlinks("/run/current-system")
	if outPath == cur {
		return "The working copy builds exactly the running system — nothing to apply.", nil
	}
	if _, err := os.Stat(outPath); err == nil {
		out, err := run(cfg.Repo, "nix", "store", "diff-closures", "/run/current-system", outPath)
		out = reANSI.ReplaceAllString(out, "")
		if strings.TrimSpace(out) == "" {
			out = "(no package version changes; only configuration differs)"
		}
		return "Exact diff (the new system is already built):\n\n" + out, err
	}
	out, err := run(cfg.Repo, "nix", "build", "--dry-run", "--no-link", attr)
	if err != nil {
		return "dry run failed:\n" + lastLines(out, 10), err
	}
	old, _ := run("", "nix-store", "-qR", "/run/current-system")
	return summarizeDryRun(out, strings.Split(old, "\n")), nil
}

// splitName parses a store path or name into pname and version, like
// builtins.parseDrvName: the version starts at the first "-" followed by
// a digit. Trailing non-version parts (-man, -modules-shrunk, …) and .drv
// are dropped.
func splitName(p string) (string, string) {
	base := filepath.Base(p)
	if len(base) > 33 && base[32] == '-' {
		base = base[33:]
	}
	base = strings.TrimSuffix(base, ".drv")
	for i := 0; i+1 < len(base); i++ {
		if base[i] == '-' && base[i+1] >= '0' && base[i+1] <= '9' {
			// Keep the version-like tokens: 7.3.7-modules-shrunk is 7.3.7,
			// 620.73.04-7.3.7 (driver-kernel) stays whole.
			toks := strings.Split(base[i+1:], "-")
			n := 1
			for n < len(toks) && versionish(toks[n]) {
				n++
			}
			return base[:i], strings.Join(toks[:n], "-")
		}
	}
	return base, ""
}

var reSource = regexp.MustCompile(`\.(run|tar|tgz|zip|patch|diff|gz|xz|bz2|zst|deb|rpm|AppImage)(\.drv)?$`)

// isSource reports whether a path is a downloaded source file (an installer,
// tarball or patch) rather than a package.
func isSource(p string) bool { return reSource.MatchString(p) }

func summarizeDryRun(out string, oldPaths []string) string {
	var paths []string
	download := ""
	for _, l := range strings.Split(out, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "/nix/store/"):
			paths = append(paths, t)
		case strings.Contains(t, "will be fetched ("):
			download = t[strings.Index(t, "(")+1 : strings.LastIndex(t, ")")]
		}
	}
	if len(paths) == 0 {
		return "Nothing to build or download: applying only switches configuration."
	}
	old := map[string]map[string]bool{}
	for _, p := range oldPaths {
		n, v := splitName(p)
		if v == "" {
			continue
		}
		if old[n] == nil {
			old[n] = map[string]bool{}
		}
		old[n][v] = true
	}
	seen := map[string]bool{}
	var changes, added []string
	rebuilt := 0
	for _, p := range paths {
		if isSource(p) {
			continue
		}
		n, v := splitName(p)
		if v == "" || seen[n+" "+v] {
			continue
		}
		seen[n+" "+v] = true
		vs := old[n]
		switch {
		case vs == nil:
			added = append(added, fmt.Sprintf("  + %s %s", n, v))
		case vs[v]:
			rebuilt++
		default:
			var olds []string
			for o := range vs {
				olds = append(olds, o)
			}
			sort.Strings(olds)
			changes = append(changes, fmt.Sprintf("  %s: %s → %s", n, strings.Join(olds, ", "), v))
		}
	}
	sort.Strings(changes)
	sort.Strings(added)
	var b strings.Builder
	b.WriteString("Preview from a dry run (only what still has to be built or downloaded).\n")
	if download != "" {
		b.WriteString("Download: " + download + "\n")
	}
	fmt.Fprintf(&b, "\n%d version change(s):\n", len(changes))
	b.WriteString(strings.Join(changes, "\n"))
	if len(added) > 0 {
		fmt.Fprintf(&b, "\n\n%d new package(s):\n%s", len(added), strings.Join(added, "\n"))
	}
	if rebuilt > 0 {
		fmt.Fprintf(&b, "\n\n%d package(s) rebuilt with the same version.", rebuilt)
	}
	return b.String()
}
