package main

import (
	"fmt"
	"os/exec"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Clean panel, opened with `c` in the Store tab: priced cleaning options,
// a confirmation that lists exactly what goes and the commands, then the
// commands run in the terminal (sudo prompts there).

type cleanScanMsg struct {
	rep *CleanReport
	err error
}

type cleanDoneMsg struct {
	title string
	err   error
}

func (m *model) startCleanScan() tea.Cmd {
	m.cleanBusy, m.cleanErr = true, ""
	return func() tea.Msg {
		r, err := ScanClean()
		return cleanScanMsg{r, err}
	}
}

func (m model) keyClean(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var opts []CleanOption
	if m.cleanRep != nil {
		opts = m.cleanRep.Options
	}
	if m.cleanConfirm {
		switch msg.String() {
		case "q":
			return m, tea.Quit
		case "esc", "n":
			m.cleanConfirm = false
		case "y":
			m.cleanConfirm = false
			o := opts[m.cleanCur]
			// Subshell: CleanScript uses set -e, and the prompt must still show
			// when a command fails (a wrong sudo password, say).
			cmd := exec.Command("bash", "-c", "(\n"+CleanScript(o)+")\n"+
				"status=$?\necho\nread -rp 'Press enter to return to nixtui… ' _\nexit $status")
			m.busy = "cleaning"
			title := o.Title
			return m, tea.ExecProcess(cmd, func(err error) tea.Msg { return cleanDoneMsg{title, err} })
		}
		return m, nil
	}
	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "esc", "c":
		m.cleanOpen = false
	case "up", "k":
		if m.cleanCur > 0 {
			m.cleanCur--
		}
	case "down", "j":
		if m.cleanCur < len(opts)-1 {
			m.cleanCur++
		}
	case "r":
		if !m.cleanBusy {
			return m, m.startCleanScan()
		}
	case "enter":
		if m.cleanBusy || m.busy != "" || len(opts) == 0 {
			return m, nil
		}
		m.cleanConfirm = true
	}
	return m, nil
}

func (m model) handleCleanDone(msg cleanDoneMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil {
		m.fail("cleaning stopped: " + msg.err.Error())
	} else {
		m.say("done: " + msg.title)
	}
	m.storeDirty = true
	m.cleanRep = nil
	return m, tea.Batch(m.startCleanScan(), m.startStoreScan())
}

func (m model) viewClean() string {
	w := m.w
	var lines []string
	r := m.cleanRep
	head := sTitle.Render("clean the store")
	if r != nil {
		head += sDim.Render(fmt.Sprintf(" · %s free · %d system and %d user-profile generations",
			humanBytes(r.DiskFree), len(r.SysGens), len(r.UserGens)))
	}
	lines = append(lines, truncate(head, w))
	switch {
	case m.cleanBusy:
		lines = append(lines, sDim.Render(m.spin.View()+" measuring what each option frees (reads GC roots and the whole store, ~30 s)…"))
	case m.cleanErr != "":
		lines = append(lines, sBad.Render(truncate(m.cleanErr, w)))
	default:
		lines = append(lines, sDim.Render(truncate("sizes are estimates from the store's NAR sizes; files already shared by optimise free less", w)))
	}
	lines = append(lines, "")
	if r == nil {
		return strings.Join(lines, "\n")
	}

	if m.cleanConfirm {
		o := r.Options[m.cleanCur]
		lines = append(lines, sSel.Render(truncate(o.Title, w)), sGood.Render("frees "+freedLabel(o.Freed)), "")
		if len(o.Removes) > 0 {
			lines = append(lines, sDim.Render(fmt.Sprintf("deletes these %d link(s):", len(o.Removes))))
			room := max(3, m.bodyHeight()-14-strings.Count(o.Script, "\n"))
			when := map[string]string{}
			for _, g := range append(append([]Generation{}, r.SysGens...), r.UserGens...) {
				when[g.Link] = g.Time.Format("2006-01-02")
			}
			for i, l := range o.Removes {
				if i == room {
					lines = append(lines, sDim.Render(fmt.Sprintf("  … and %d more", len(o.Removes)-room)))
					break
				}
				lines = append(lines, "  "+truncate(tildePath(l)+sDim.Render("  "+when[l]), w-2))
			}
			lines = append(lines, "")
		}
		lines = append(lines, sDim.Render("runs:"))
		for _, l := range strings.Split(strings.TrimSpace(o.Script), "\n") {
			lines = append(lines, "  "+sKey.Render(truncate(l, w-2)))
		}
		if o.Warn != "" {
			lines = append(lines, "", sBad.Render(truncate("! "+o.Warn, w)))
		}
		lines = append(lines, "", sWarn.Render("y")+sDim.Render(" run in the terminal (sudo asks for your password)  ·  ")+sWarn.Render("esc")+sDim.Render(" back"))
		return strings.Join(lines, "\n")
	}

	for i, o := range r.Options {
		freed := fmt.Sprintf("%10s", freedLabel(o.Freed))
		if o.Freed > 0 {
			freed = sGood.Render(freed)
		} else {
			freed = sDim.Render(freed)
		}
		prefix, title := "  ", sNameCol.Render(truncate(o.Title, w-14))
		if i == m.cleanCur {
			prefix, title = sWarn.Render("› "), sSel.Render(truncate(o.Title, w-14))
		}
		lines = append(lines, prefix+freed+"  "+title)
		lines = append(lines, strings.Repeat(" ", 14)+sDim.Render(truncate(o.Detail, w-14)))
		if o.Warn != "" {
			lines = append(lines, strings.Repeat(" ", 14)+sBad.Render(truncate("! "+o.Warn, w-14)))
		}
	}
	return strings.Join(lines, "\n")
}
