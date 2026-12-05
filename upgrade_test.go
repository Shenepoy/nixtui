package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const nvidiaBlock = `{ config, ... }:

{
  services.xserver.videoDrivers = [ "nvidia" ];
  # hardware.nvidia.package = pkgs.old; (commented out)
  hardware.nvidia = {
    package = config.boot.kernelPackages.nvidiaPackages.mkDriver {
      version = "595.99.02";
      sha256_64bit = "sha256-6HR3lYv3YwcFSTJL1a1slI66btIQ5EAFs+/4SUD24ew=";
      openSha256 = "sha256-T36x/jx8yQ8l3LFp1rZIrTfcSwbGy8YSAvXOUSptpb4=";
      settingsSha256 = "sha256-GYCcnxfKPrTCrsmd25sMyzfC5cqJQJx0c31haooyTYM="; # ; in comment
      persistencedSha256 = "sha256-VyKtF/HdHPQrHHK6opSO69M72LmnGZtauuchj9uuje8=";
    };
    modesetting.enable = true;
    open = true;
  };
}
`

func writeTemp(t *testing.T, name, src string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNvidiaValueBlock(t *testing.T) {
	s, e, ok := nvidiaValue(nvidiaBlock)
	if !ok {
		t.Fatal("not found")
	}
	v := strings.TrimSpace(nvidiaBlock[s:e])
	if !strings.HasPrefix(v, "config.boot.kernelPackages.nvidiaPackages.mkDriver {") || !strings.HasSuffix(v, "}") {
		t.Fatalf("bad value: %q", v)
	}
	if got := describeNvidia(v); got != "pinned 595.99.02" {
		t.Fatalf("describe: %q", got)
	}
}

func TestNvidiaValueFlat(t *testing.T) {
	src := "{ config, pkgs, ... }:\n{\n  hardware.nvidia.package = config.boot.kernelPackages.nvidiaPackages.beta;\n  hardware.nvidia.open = true;\n}\n"
	s, e, ok := nvidiaValue(src)
	if !ok || strings.TrimSpace(src[s:e]) != "config.boot.kernelPackages.nvidiaPackages.beta" {
		t.Fatalf("flat: ok=%v %q", ok, src[s:e])
	}
	if got := describeNvidia(strings.TrimSpace(src[s:e])); got != "nixpkgs beta" {
		t.Fatalf("describe: %q", got)
	}
}

func TestSetNvidiaExpr(t *testing.T) {
	p := writeTemp(t, "nvidia.nix", nvidiaBlock)
	if err := SetNvidiaExpr(p, "config.boot.kernelPackages.nvidiaPackages.stable"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	got := string(b)
	if strings.Contains(got, "mkDriver") || !strings.Contains(got, "nvidiaPackages.stable;") {
		t.Fatalf("not replaced:\n%s", got)
	}
	for _, keep := range []string{"modesetting.enable = true;", "open = true;", "# hardware.nvidia.package = pkgs.old;"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("lost %q:\n%s", keep, got)
		}
	}
	if _, err := exec.LookPath("nix-instantiate"); err == nil {
		if msg := ValidateNix(p); msg != "" {
			t.Fatalf("invalid nix after edit: %s\n%s", msg, got)
		}
	}
}

func TestEnsureArg(t *testing.T) {
	got, err := ensureArg("# mod\n{ pkgs, ... }:\n{ }\n", "config")
	if err != nil || !strings.HasPrefix(got, "# mod\n{ config, pkgs, ... }:") {
		t.Fatalf("%v %q", err, got)
	}
	same, _ := ensureArg("{ config, ... }:\n{}", "config")
	if same != "{ config, ... }:\n{}" {
		t.Fatalf("changed: %q", same)
	}
	if _, err := ensureArg("_: {}", "config"); err == nil {
		t.Fatal("expected error")
	}
}

func TestKernel(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "boot.nix")
	src := "{ pkgs, ... }:\n{\n  # boot.kernelPackages = pkgs.linuxPackages_zen;\n  boot.kernelPackages = pkgs.linuxPackages_xanmod_latest;\n}\n"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	f, attr := findKernel(dir)
	if f != p || attr != "linuxPackages_xanmod_latest" {
		t.Fatalf("find: %q %q", f, attr)
	}
	if err := SetKernel(p, "linuxPackages_latest"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "boot.kernelPackages = pkgs.linuxPackages_latest;") ||
		!strings.Contains(string(b), "# boot.kernelPackages = pkgs.linuxPackages_zen;") {
		t.Fatalf("bad edit:\n%s", b)
	}
}

func TestRewriteChannel(t *testing.T) {
	src := `{
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.05";
  inputs.home-manager.url = "github:nix-community/home-manager/release-26.05";
  inputs.other.url = "github:foo/bar";
}`
	got, changed := rewriteChannel(src, "nixos-26.05", "nixos-26.11")
	if len(changed) != 2 || !strings.Contains(got, "nixpkgs/nixos-26.11\"") || !strings.Contains(got, "home-manager/release-26.11\"") {
		t.Fatalf("%v\n%s", changed, got)
	}
	got, _ = rewriteChannel(src, "nixos-26.05", "nixos-unstable")
	if !strings.Contains(got, "nixpkgs/nixos-unstable\"") || !strings.Contains(got, "home-manager/master\"") {
		t.Fatalf("unstable:\n%s", got)
	}
}

func TestReleaseEOL(t *testing.T) {
	if got := releaseEOL("nixos-26.05"); !got.Equal(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(got)
	}
	if got := releaseEOL("nixos-26.11"); !got.Equal(time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(got)
	}
	if !releaseEOL("nixos-unstable").IsZero() {
		t.Fatal("unstable has no EOL")
	}
}

func TestParseFlakeLock(t *testing.T) {
	lock := `{"root":"root","version":7,"nodes":{
  "root":{"inputs":{"nixpkgs":"nixpkgs","workmux":"workmux"}},
  "nixpkgs":{"locked":{"rev":"dd3cfca","lastModified":1764720000},"original":{"ref":"nixos-26.11"}},
  "workmux":{"inputs":{"nixpkgs":["nixpkgs"]},"locked":{"rev":"748997d","lastModified":1763600000},"original":{}}}}`
	ins, err := parseFlakeLock([]byte(lock))
	if err != nil || len(ins) != 2 {
		t.Fatalf("%v %v", err, ins)
	}
	if ins[0].Name != "nixpkgs" || ins[0].Ref != "nixos-26.11" || ins[0].Rev != "dd3cfca" || ins[0].Modified.Unix() != 1764720000 {
		t.Fatalf("%+v", ins[0])
	}
}

func TestSplitName(t *testing.T) {
	cases := map[string][2]string{
		"/nix/store/jjnslh49i7vaw41hny9zmw9qilg4c9v0-linux-xanmod-7.3.7":                {"linux-xanmod", "7.3.7"},
		"/nix/store/abcdabcdabcdabcdabcdabcdabcdabcd-gnome-shell-51.1.drv":              {"gnome-shell", "51.1"},
		"/nix/store/abcdabcdabcdabcdabcdabcdabcdabcd-curl-8.17.0-man":                   {"curl", "8.17.0"},
		"/nix/store/abcdabcdabcdabcdabcdabcdabcdabcd-etc":                               {"etc", ""},
		"/nix/store/abcdabcdabcdabcdabcdabcdabcdabcd-linux-xanmod-7.3.7-modules-shrunk": {"linux-xanmod", "7.3.7"},
		"/nix/store/abcdabcdabcdabcdabcdabcdabcdabcd-nvidia-x11-595.99.02-firmware":     {"nvidia-x11", "595.99.02"},
		"/nix/store/abcdabcdabcdabcdabcdabcdabcdabcd-nvidia-x11-620.73.04-7.3.7":        {"nvidia-x11", "620.73.04-7.3.7"},
	}
	for in, want := range cases {
		n, v := splitName(in)
		if n != want[0] || v != want[1] {
			t.Errorf("%s: got %q %q", in, n, v)
		}
	}
}

func TestSummarizeDryRun(t *testing.T) {
	h := "/nix/store/abcdabcdabcdabcdabcdabcdabcdabcd-"
	out := "these 2 derivations will be built:\n  " + h + "gnome-shell-51.1.drv\n  " + h + "etc.drv\n" +
		"these 4 paths will be fetched (7.1 GiB download, 26.0 GiB unpacked):\n  " + h + "NVIDIA-Linux-x86_64-620.73.04.run\n  " + h + "mesa-26.3.1\n  " + h + "newtool-1.0\n  " + h + "bash-5.3\n"
	old := []string{h + "gnome-shell-50.6", h + "mesa-26.1.8", h + "bash-5.3"}
	got := summarizeDryRun(out, old)
	for _, want := range []string{"Download: 7.1 GiB download, 26.0 GiB unpacked", "gnome-shell: 50.6 → 51.1", "mesa: 26.1.8 → 26.3.1", "+ newtool 1.0", "1 package(s) rebuilt"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "NVIDIA-Linux") {
		t.Errorf("source file listed as a package:\n%s", got)
	}
	if !strings.Contains(summarizeDryRun("", nil), "Nothing to build") {
		t.Error("empty dry run")
	}
}

func TestParseFlatpak(t *testing.T) {
	got := parseFlatpak("org.kde.kdenlive\t25.12.0\norg.gajim.Gajim\t2.4\norg.kde.kdenlive\t25.12.0\n\n")
	if len(got) != 2 || got[0].App != "org.kde.kdenlive" || got[1].Version != "2.4" {
		t.Fatalf("%+v", got)
	}
}
