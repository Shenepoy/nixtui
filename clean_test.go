package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseRoots(t *testing.T) {
	out := `"{censored}" -> /nix/store/aaaa-alsa-lib-1.2.15
"/home/u/proj/result" -> /nix/store/bbbb-app-0.1
/nix/var/nix/profiles/system-120-link -> /nix/store/cccc-nixos-system
removing stale temporary roots file "/nix/var/nix/temproots/1"
`
	r := parseRoots(out)
	if len(r) != 3 || r[1].Link != "/home/u/proj/result" || r[1].Target != "/nix/store/bbbb-app-0.1" || r[0].Link != "{censored}" {
		t.Fatalf("%+v", r)
	}
	res := resultLinks(r)
	if len(res) != 1 || res[0].Link != "/home/u/proj/result" {
		t.Fatalf("results: %+v", res)
	}
}

func gens(profile string, n int, current int, start time.Time) []Generation {
	var out []Generation
	for i := 1; i <= n; i++ {
		out = append(out, Generation{Profile: profile, Num: i, Link: profile + "-" + string(rune('0'+i)) + "-link",
			Time: start.Add(time.Duration(i) * 24 * time.Hour), Current: i == current})
	}
	return out
}

func nums(gs []Generation) []int {
	var n []int
	for _, g := range gs {
		n = append(n, g.Num)
	}
	return n
}

func TestGenerationSelection(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	g := gens("/p/system", 8, 8, start) // generations on Nov 2..9

	if got := nums(keepLast(g, 5)); len(got) != 3 || got[0] != 1 || got[2] != 3 {
		t.Fatalf("keepLast: %v", got)
	}
	// Current is never deleted, even when it is old.
	g2 := gens("/p/system", 4, 1, start)
	if got := nums(keepLast(g2, 1)); len(got) != 2 || got[0] != 2 {
		t.Fatalf("keepLast with old current: %v", got)
	}
	// Cut-off Nov 5.5: gens 1-4 are older; 4 was active at the cut-off and stays.
	cut := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	if got := nums(olderThan(g, cut)); len(got) != 3 || got[2] != 3 {
		t.Fatalf("olderThan: %v", got)
	}
	if got := nums(allOld(g)); len(got) != 7 {
		t.Fatalf("allOld: %v", got)
	}
}

func TestProfileGenerations(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"profile-38-link", "profile-39-link", "profile-40-link"} {
		if err := os.Symlink("/nix/store/x-"+n, filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("profile-39-link", filepath.Join(dir, "profile")); err != nil {
		t.Fatal(err)
	}
	g := profileGenerations(dir)
	if len(g) != 3 || g[0].Num != 38 || !g[1].Current || g[2].Current || g[0].Profile != filepath.Join(dir, "profile") {
		t.Fatalf("%+v", g)
	}
	// 40 is newer than the current 39 (after a rollback) and is still old.
	if got := nums(allOld(g)); len(got) != 2 || got[1] != 40 {
		t.Fatalf("allOld: %v", got)
	}
}

func TestCleanScript(t *testing.T) {
	s := CleanScript(CleanOption{Script: "sudo nix-env -p /p --delete-generations +5\nsudo /p/bin/switch-to-configuration boot   # comment\nsudo nix-store --gc\n"})
	for _, want := range []string{"set -e", "echo '$ sudo nix-env -p /p --delete-generations +5'", "\nsudo nix-store --gc\n", "free space on /nix/store"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "# comment") {
		t.Errorf("comment kept:\n%s", s)
	}

	// The wrapper runs: commands echoed, executed in order, stops on failure.
	out, err := exec.Command("bash", "-c", CleanScript(CleanOption{Script: "echo one\nfalse\necho never\n"})).CombinedOutput()
	got := string(out)
	if err == nil || !strings.Contains(got, "$ echo one\none") || strings.Contains(got, "never") {
		t.Errorf("err=%v\n%s", err, got)
	}
}
