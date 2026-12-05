package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Upgrade tab: one row per thing that can be upgraded. Enter acts on the
// row (update an input, or open a list of targets); every edit lands in
// the working copy and is applied with ctrl+a like any other change.

type upgScanMsg struct{ rep *UpgradeReport }

type upgDoneMsg struct {
	title string
	out   string
	err   error
}

type upgRow struct {
	kind  string // os, input, kernel, nvidia, flatpak
	key   string // input name
	label string
	cur   string
	note  string
	level int // 0 dim, 1 good, 2 warn, 3 bad
}

type upgChoice struct {
	label string
	value string
	off   bool // not selectable (unavailable)
}

func (m *model) startUpgScan() tea.Cmd {
	m.upgBusy = true
	cfg := m.cfg
	return func() tea.Msg { return upgScanMsg{ScanUpgrades(cfg)} }
}

// versionLess compares dotted versions numerically ("595.99.02" < "620.73.04").
func versionLess(a, b string) bool {
	as, bs := strings.FieldsFunc(a, isVerSep), strings.FieldsFunc(b, isVerSep)
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, ex := strconv.Atoi(as[i])
		y, ey := strconv.Atoi(bs[i])
		if ex != nil || ey != nil {
			if as[i] != bs[i] {
				return as[i] < bs[i]
			}
			continue
		}
		if x != y {
			return x < y
		}
	}
	return len(as) < len(bs)
}

func isVerSep(r rune) bool { return r == '.' || r == '-' }

// newestNvidia is the highest version among nixpkgs variants and nvidia.com.
func (r *UpgradeReport) newestNvidia() string {
	best := r.NvidiaLatest
	for _, v := range r.NvidiaVariant {
		if v != "" && (best == "" || versionLess(best, v)) {
			best = v
		}
	}
	return best
}

func (m model) upgRows() []upgRow { return upgradeRows(m.upg) }

// upgradeRows turns a report into display rows (shared by the TUI and CLI).
func upgradeRows(r *UpgradeReport) []upgRow {
	if r == nil {
		return nil
	}
	now := time.Now()
	var rows []upgRow

	rel := upgRow{kind: "os", label: "NixOS release", cur: r.Channel}
	newest := ""
	if n := len(r.Releases); n > 0 {
		newest = r.Releases[n-1]
	}
	switch {
	case r.Channel == "":
		rel.cur, rel.note, rel.level = "?", "no nixpkgs/nixos-… URL found in flake.nix", 3
	case r.Channel == "nixos-unstable":
		rel.note, rel.level = "rolling release · update the nixpkgs input to move forward", 1
	case newest != "" && newest > r.Channel:
		rel.note, rel.level = "↑ "+newest+" available · enter to upgrade", 2
		if !r.EOL.IsZero() && now.After(r.EOL) {
			rel.note, rel.level = "support ended "+r.EOL.Format("2006-01-02")+" · ↑ "+newest+" available", 3
		}
	case r.ChanErr != "":
		rel.note, rel.level = r.ChanErr, 3
	default:
		rel.note, rel.level = "✓ newest stable · supported until "+r.EOL.Format("2006-01-02"), 1
	}
	if r.StateVersion != "" {
		rel.cur += sDim.Render(" (stateVersion " + r.StateVersion + ")")
	}
	rows = append(rows, rel)

	for _, in := range r.Inputs {
		row := upgRow{kind: "input", key: in.Name, label: "  " + in.Name}
		rev := in.Rev
		if len(rev) > 7 {
			rev = rev[:7]
		}
		row.cur = strings.TrimSpace(rev + " " + in.Ref)
		row.note, row.level = "locked "+age(in.Modified, now)+" · enter to update", 0
		if !in.Modified.IsZero() && now.Sub(in.Modified) > 30*24*time.Hour {
			row.level = 2
		}
		rows = append(rows, row)
	}
	if r.InputErr != "" {
		rows = append(rows, upgRow{kind: "none", label: "  inputs", note: r.InputErr, level: 3})
	}

	k := upgRow{kind: "kernel", label: "Kernel", cur: r.Kernel}
	switch {
	case r.EvalErr != "":
		k.note, k.level = "evaluation failed: "+firstLines(r.EvalErr, 1), 3
	case r.KernelAttr == "":
		k.note = "nixpkgs default · set boot.kernelPackages = pkgs.…; to choose a series"
	default:
		k.cur = r.KernelAttr + " " + r.Kernel
		k.note = "enter to choose a kernel series"
	}
	rows = append(rows, k)

	if r.NvidiaOn {
		n := upgRow{kind: "nvidia", label: "NVIDIA driver", cur: r.Nvidia + " " + sDim.Render("("+describeNvidia(r.NvidiaExpr)+")")}
		best := r.newestNvidia()
		switch {
		case r.NvidiaFile == "":
			n.note = "hardware.nvidia.package not set · nixpkgs default"
		case best != "" && versionLess(r.Nvidia, best):
			n.note, n.level = "↑ "+best+" available · enter to choose", 2
		default:
			n.note, n.level = "✓ newest", 1
			if r.NvidiaLatest != "" {
				n.note += " (nvidia.com: " + r.NvidiaLatest + ")"
			}
		}
		rows = append(rows, n)
	}

	if r.FlatpakOK {
		f := upgRow{kind: "flatpak", label: "Flatpak apps"}
		switch {
		case r.FlatpakErr != "":
			f.note, f.level = r.FlatpakErr, 3
		case len(r.Flatpak) == 0:
			f.cur, f.note, f.level = "up to date", "✓", 1
		default:
			var names []string
			for _, u := range r.Flatpak {
				names = append(names, u.App)
			}
			f.cur = fmt.Sprintf("%d update(s)", len(r.Flatpak))
			f.note, f.level = strings.Join(names, ", "), 2
		}
		rows = append(rows, f)
	}
	return rows
}

func (m model) upgChoicesFor(kind string) (title string, cs []upgChoice, err string) {
	r := m.upg
	switch kind {
	case "os":
		if r.Channel == "" {
			return "", nil, "no nixpkgs channel found in flake.nix"
		}
		for _, rel := range r.Releases {
			if rel == r.Channel || (r.Channel != "nixos-unstable" && rel < r.Channel) {
				continue
			}
			cs = append(cs, upgChoice{label: fmt.Sprintf("%-16s supported until %s", rel, releaseEOL(rel).Format("2006-01-02")), value: rel})
		}
		if r.Channel != "nixos-unstable" {
			cs = append(cs, upgChoice{label: fmt.Sprintf("%-16s rolling, newest packages, less tested", "nixos-unstable"), value: "nixos-unstable"})
		}
		return "move to another NixOS release (current " + r.Channel + ")", cs, ""
	case "kernel":
		if r.KernelAttr == "" {
			return "", nil, "boot.kernelPackages = pkgs.…; isn't set in your config; add it to choose a kernel"
		}
		for _, k := range kernelChoices {
			v := r.Kernels[k]
			c := upgChoice{label: fmt.Sprintf("%-30s %s", k, v), value: k}
			if v == "" {
				c.label, c.off = fmt.Sprintf("%-30s unavailable", k), true
			}
			if k == r.KernelAttr {
				c.label += "  ← current"
			}
			cs = append(cs, c)
		}
		return "kernel series (the NVIDIA driver is rebuilt for it)", cs, ""
	case "nvidia":
		if r.NvidiaFile == "" {
			return "", nil, "hardware.nvidia.package isn't set in your config"
		}
		for _, v := range nvidiaChoices {
			ver := r.NvidiaVariant[v]
			c := upgChoice{label: fmt.Sprintf("nixpkgs %-14s %s", v, ver), value: "variant:" + v}
			if ver == "" {
				c.label, c.off = fmt.Sprintf("nixpkgs %-14s unavailable for this kernel", v), true
			}
			cs = append(cs, c)
		}
		if r.NvidiaLatest != "" {
			cs = append(cs, upgChoice{
				label: fmt.Sprintf("pin %s from nvidia.com (downloads the sources to hash them, ~700 MB)", r.NvidiaLatest),
				value: "pin:" + r.NvidiaLatest,
			})
		}
		return "NVIDIA driver (current " + r.Nvidia + ", " + describeNvidia(r.NvidiaExpr) + ")", cs, ""
	}
	return "", nil, ""
}

func (m model) keyUpgrade(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.upgChoose != nil {
		return m.keyUpgChoose(msg)
	}
	rows := m.upgRows()
	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "up", "k":
		if m.upgCur > 0 {
			m.upgCur--
		}
	case "down", "j":
		if m.upgCur < len(rows)-1 {
			m.upgCur++
		}
	case "r":
		if !m.upgBusy {
			return m, m.startUpgScan()
		}
	case "p":
		if m.busy != "" {
			return m, nil
		}
		m.busy = "previewing upgrade"
		cfg := m.cfg
		return m, func() tea.Msg {
			out, err := PreviewUpgrade(cfg)
			return cmdMsg{"upgrade preview", out, err}
		}
	case "U":
		if m.upgBusy || m.busy != "" {
			return m, nil
		}
		return m.upgRun("updating all flake inputs", "flake update", func(cfg Config) (string, error) {
			return UpdateInputs(cfg.Repo)
		})
	case "enter":
		if m.upgBusy || m.busy != "" || m.upgCur >= len(rows) {
			return m, nil
		}
		row := rows[m.upgCur]
		switch row.kind {
		case "input":
			name := row.key
			return m.upgRun("updating "+name, "update "+name, func(cfg Config) (string, error) {
				return UpdateInputs(cfg.Repo, name)
			})
		case "flatpak":
			if len(m.upg.Flatpak) == 0 {
				m.say("Flatpak apps are up to date")
				return m, nil
			}
			cmd := exec.Command("bash", "-c", "flatpak update\nstatus=$?\necho\nread -rp 'Press enter to return to nixtui… ' _\nexit $status")
			m.busy = "flatpak update"
			return m, tea.ExecProcess(cmd, func(err error) tea.Msg { return upgDoneMsg{"flatpak update", "", err} })
		case "os", "kernel", "nvidia":
			title, cs, err := m.upgChoicesFor(row.kind)
			if err != "" {
				m.fail(err)
				return m, nil
			}
			if len(cs) == 0 {
				m.say("nothing newer to move to")
				return m, nil
			}
			m.upgChoose, m.upgChKind, m.upgChTitle, m.upgChCur = cs, row.kind, title, 0
			// Start on the current entry if listed, else the first available.
			for i, c := range cs {
				if strings.HasSuffix(c.label, "← current") {
					m.upgChCur = i
					break
				}
			}
			for m.upgChCur < len(cs)-1 && cs[m.upgChCur].off {
				m.upgChCur++
			}
		}
	}
	return m, nil
}

func (m model) keyUpgChoose(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := len(m.upgChoose)
	switch msg.String() {
	case "esc", "q":
		m.upgChoose = nil
	case "up", "k":
		m.upgChCur = (m.upgChCur + n - 1) % n
	case "down", "j":
		m.upgChCur = (m.upgChCur + 1) % n
	case "enter":
		c := m.upgChoose[m.upgChCur]
		if c.off {
			m.fail("not available")
			return m, nil
		}
		kind := m.upgChKind
		m.upgChoose = nil
		r := m.upg
		switch kind {
		case "os":
			from, to := r.Channel, c.value
			return m.upgRun("moving to "+to, "switch to "+to, func(cfg Config) (string, error) {
				changed, err := SetChannel(cfg.Repo, from, to)
				if err != nil {
					return "", err
				}
				out := "flake.nix now follows " + to + ":\n  " + strings.Join(changed, "\n  ") +
					"\n\nflake.lock re-locked. Check for renamed or removed options with p (preview) or b (dry build)" +
					" before applying, and reboot afterwards for the new kernel."
				if r.StateVersion != "" {
					out += "\nLeave system.stateVersion at " + r.StateVersion + ": it records when the system was installed, not its release."
				}
				return out, nil
			})
		case "kernel":
			file, attr := r.KernelFile, c.value
			return m.upgRun("setting kernel "+attr, "kernel → "+attr, func(Config) (string, error) {
				return "", SetKernel(file, attr)
			})
		case "nvidia":
			file, old, open := r.NvidiaFile, r.NvidiaExpr, r.NvidiaOpen
			if v, ok := strings.CutPrefix(c.value, "variant:"); ok {
				return m.upgRun("switching NVIDIA driver to "+v, "NVIDIA → nixpkgs "+v, func(Config) (string, error) {
					return "", SetNvidiaExpr(file, "config.boot.kernelPackages.nvidiaPackages."+v)
				})
			}
			ver := strings.TrimPrefix(c.value, "pin:")
			return m.upgRun("fetching NVIDIA "+ver+" sources to hash them", "NVIDIA → pinned "+ver, func(Config) (string, error) {
				expr, err := NvidiaPinExpr(ver, old, open)
				if err != nil {
					return "", err
				}
				return "", SetNvidiaExpr(file, expr)
			})
		}
	}
	return m, nil
}

// upgRun runs an edit in the background, then refreshes changes and rescans.
func (m model) upgRun(busy, title string, f func(Config) (string, error)) (tea.Model, tea.Cmd) {
	m.busy = busy
	cfg := m.cfg
	return m, func() tea.Msg {
		out, err := f(cfg)
		return upgDoneMsg{title, out, err}
	}
}

func (m model) handleUpgDone(msg upgDoneMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil {
		m.fail(msg.title + " failed: " + firstLines(msg.err.Error(), 1))
		if msg.out == "" {
			msg.out = msg.err.Error()
		}
	} else if strings.HasPrefix(msg.title, "flatpak") {
		m.say("flatpak update finished")
	} else {
		m.say(msg.title + " — p to preview, ctrl+a to apply")
	}
	if msg.out != "" {
		m.upgNote = msg.title + "\n" + msg.out
	}
	m.reloadPkgFile()
	m.reloadFiles()
	return m, tea.Batch(m.refreshChangesCmd(), m.startUpgScan())
}

func (m model) viewUpgrade() string {
	w := m.w
	head := "upgrades for " + tildePath(m.cfg.Repo)
	if m.upgBusy {
		head = m.spin.View() + " checking releases, versions and Flatpak…"
	}
	lines := []string{sDim.Render(truncate(head, w)), ""}

	if m.upgChoose != nil {
		lines = append(lines, sTitle.Render(truncate(m.upgChTitle, w)), "")
		for i, c := range m.upgChoose {
			style := sNameCol
			if c.off {
				style = sDim
			}
			prefix := "  "
			if i == m.upgChCur {
				prefix, style = sWarn.Render("› "), sSel
			}
			lines = append(lines, prefix+style.Render(truncate(c.label, w-2)))
		}
		return strings.Join(lines, "\n")
	}

	rows := m.upgRows()
	if rows == nil {
		return strings.Join(lines, "\n")
	}
	labelW, curW := 15, 0
	for _, r := range rows {
		curW = max(curW, lenVisible(r.cur))
	}
	curW = min(curW, max(10, w/3))
	for i, r := range rows {
		if r.kind == "input" && (i == 0 || rows[i-1].kind != "input") {
			lines = append(lines, sDim.Render("flake inputs (apps and everything else from nixpkgs)"))
		}
		prefix := "  "
		lab := sNameCol.Render(padRight(truncate(r.label, labelW), labelW))
		if i == m.upgCur {
			prefix, lab = sWarn.Render("› "), sSel.Render(padRight(truncate(r.label, labelW), labelW))
		}
		note := r.note
		noteStyle := [...]func(...string) string{sDim.Render, sGood.Render, sWarn.Render, sBad.Render}[r.level]
		cur := r.cur + strings.Repeat(" ", max(0, curW-lenVisible(r.cur)))
		line := prefix + lab + " " + cur + "  "
		lines = append(lines, line+noteStyle(truncate(note, max(0, w-lenVisible(line)))))
	}
	if m.upgNote != "" {
		lines = append(lines, "", sDim.Render(strings.Repeat("─", min(w, 60))))
		lines = append(lines, lipgloss.NewStyle().Width(max(20, w)).Render(m.upgNote))
	}
	return strings.Join(lines, "\n")
}

func lenVisible(s string) int { return len([]rune(reANSI.ReplaceAllString(s, ""))) }

func padRight(s string, n int) string {
	return s + strings.Repeat(" ", max(0, n-lenVisible(s)))
}

// cliUpgrade prints the upgrade report; --preview also shows what applying
// the working copy would change.
func cliUpgrade(cfg Config, args []string) error {
	preview := false
	for _, a := range args {
		switch a {
		case "--preview", "-p":
			preview = true
		default:
			return fmt.Errorf("unknown argument %q (use --preview)", a)
		}
	}
	fmt.Fprintln(os.Stderr, "checking releases, versions and Flatpak…")
	for _, r := range upgradeRows(ScanUpgrades(cfg)) {
		cur := reANSI.ReplaceAllString(r.cur, "")
		note, _, _ := strings.Cut(r.note, " · enter")
		if strings.HasPrefix(note, "enter ") {
			note = ""
		}
		fmt.Printf("%-16s %-40s %s\n", strings.TrimSpace(r.label), cur, note)
	}
	if preview {
		out, err := PreviewUpgrade(cfg)
		fmt.Println("\n" + out)
		return err
	}
	return nil
}
