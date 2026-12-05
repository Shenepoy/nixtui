<!-- markdownlint-disable MD033 MD060 -->

<p align="center">
  <img src="assets/logo.svg" alt="nixtui" width="160" />
</p>

<h1 align="center">nixtui</h1>

<p align="center">
  <strong>Search nixpkgs. Add a package in one keypress. See what it costs.</strong><br/>
  A terminal UI that edits your NixOS flake for you — then rebuilds it.<br/>
  Go · Bubble Tea · Nix flakes · nixfmt bundled.
</p>

<p align="center">
  <a href="https://github.com/Shenepoy/nixtui/releases/latest"><img alt="release" src="https://img.shields.io/github/v/release/Shenepoy/nixtui?style=flat-square&color=22C55E" /></a>
  <a href="https://github.com/Shenepoy/nixtui/actions/workflows/ci.yml"><img alt="ci" src="https://img.shields.io/github/actions/workflow/status/Shenepoy/nixtui/ci.yml?branch=main&style=flat-square&label=ci&color=22C55E" /></a>
  <img alt="go" src="https://img.shields.io/badge/Go-1.26-14B8A6?style=flat-square&logo=go&logoColor=white" />
  <img alt="nixos" src="https://img.shields.io/badge/NixOS-flakes-14B8A6?style=flat-square&logo=nixos&logoColor=white" />
  <img alt="platform" src="https://img.shields.io/badge/Linux-x86__64%20%2B%20aarch64-14B8A6?style=flat-square" />
  <a href="LICENSE"><img alt="license" src="https://img.shields.io/badge/license-AGPL--3.0-F97316?style=flat-square" /></a>
</p>

<p align="center">
  <a href="#install">Install</a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="#what-you-get">What you get</a> ·
  <a href="#usage">Usage</a> ·
  <a href="#the-store-tab">Store tab</a> ·
  <a href="#the-upgrade-tab">Upgrade tab</a> ·
  <a href="#how-it-edits-your-config">How it edits</a> ·
  <a href="#develop">Develop</a>
  <br/>
  <a href="README.ar.md">العربية</a>
</p>

<p align="center">
  <code>curl -fsSL https://raw.githubusercontent.com/Shenepoy/nixtui/main/install.sh | sh</code>
</p>

---

## Install

### One line

```bash
curl -fsSL https://raw.githubusercontent.com/Shenepoy/nixtui/main/install.sh | sh
```

Downloads the right binary for your machine (x86_64 or aarch64), **verifies its
SHA-256** against the release's `sha256sums.txt`, and puts it in
`~/.local/bin`. It touches nothing else.

| Variable | Meaning |
|---|---|
| `NIXTUI_VERSION` | Pin a version, e.g. `26.11.0` (default: latest release) |
| `NIXTUI_INSTALL_DIR` | Install somewhere other than `~/.local/bin` |

```bash
curl -fsSL https://raw.githubusercontent.com/Shenepoy/nixtui/main/install.sh | NIXTUI_VERSION=26.11.0 sh
```

### With Nix

```bash
nix run github:Shenepoy/nixtui                 # try it without installing
nix profile install github:Shenepoy/nixtui     # install for your user
```

The Nix package bundles `nixfmt`, so the formatter works out of the box.

As an input of your own NixOS flake:

```nix
inputs.nixtui.url = "github:Shenepoy/nixtui";
inputs.nixtui.inputs.nixpkgs.follows = "nixpkgs";

# in a module
environment.systemPackages = [ inputs.nixtui.packages.${pkgs.stdenv.hostPlatform.system}.default ];
```

### GitHub Releases

Tagged builds publish static Linux binaries:

- [Latest release](https://github.com/Shenepoy/nixtui/releases/latest)
- `nixtui-linux-x86_64`, `nixtui-linux-aarch64` — single static binaries, no dependencies
- `sha256sums.txt` — checksums for both

Versions are calendar versions like Lamha: `YY.0M.MICRO` (the first November
2026 release is `26.11.0`). The tag is `v` followed by the value in `VERSION`.

The standalone binaries expect `nix`, `git` and (for **apply**) `sudo` on
`PATH`. For the formatter they use a `nixfmt` on `PATH`; the Nix package ships
its own.

---

## Updates

nixtui tells you when a newer release exists. Once a day it asks GitHub for the
latest release tag (a plain unauthenticated request that carries nothing but a
generic User-Agent) and caches the answer. When there is something newer, the
TUI header shows:

```text
↑ update 26.12.0 available · run: nixtui update
```

`nixtui --version` prints the same note on stderr, from the cache only, so it
never waits on the network.

```bash
nixtui update --check     # is there a newer release?
nixtui update             # download it, verify its SHA-256, replace this binary
```

If your copy came from Nix (`nix profile` or your flake), `nixtui update` doesn't
touch it; it tells you to run `nix profile upgrade nixtui` or
`nix flake update nixtui` instead.

| Setting | Effect |
|---|---|
| `--no-update-check` or `NIXTUI_NO_UPDATE_CHECK=1` | Never look for releases. |
| `NIXTUI_UPDATE_URL`, `NIXTUI_BASE_URL` | Point the check and the download at a mirror. |

Development builds (`nixtui --version` says `dev`) never check.

---

## Screenshots

<p align="center">
  <img src="assets/screenshots/search.png" alt="Search — nixpkgs results, with size and download lookup" width="720" />
</p>

<p align="center">
  <img src="assets/screenshots/store.png" alt="Store — size, closure, copies and stale versions for every package" width="720" />
</p>

<p align="center">
  <sub>Search with a size lookup · Store tab with stale copies in red</sub>
</p>

<details>
<summary>More screens</summary>
<p align="center">
  <img src="assets/screenshots/picker.png" alt="Choosing which list a package goes into" width="640" />
</p>
<p align="center">
  <img src="assets/screenshots/changes.png" alt="Changes — the git diff before you apply" width="640" />
</p>
<p align="center">
  <img src="assets/screenshots/detail.png" alt="Store detail — every copy of a package and what keeps it alive" width="640" />
</p>
<p align="center">
  <img src="assets/screenshots/editor.png" alt="Built-in editor with line numbers and a syntax check" width="640" />
</p>
<p align="center">
  <sub>Picker · Changes · Store detail · Editor</sub>
</p>
</details>

---

## What you get

| | |
|---|---|
| **Search** | About 130k packages from your channel's index. It downloads once (~9 MB), caches a slim copy, refreshes weekly, and searches as you type. |
| **Add in one key** | `enter` on a result, pick a list, done. The package is written into `modules/packages.nix`; nothing is installed behind your back. |
| **Size first** | `ctrl+g` on a result asks cache.nixos.org for its size, its size with dependencies, and the **real download** — minus what you already have. |
| **Installed** | Every entry in your package lists. `x` removes one, `e` jumps to it in the editor. |
| **Store** | Per package: size, closure, copies and versions kept in the store, stale bytes, and what keeps old copies alive. `c` cleans: garbage collection, old generations, stray `result` links, each priced before it runs. |
| **Edit anything** | A built-in editor for the whole flake repo, with a `nix` syntax check on save. |
| **Format** | `nixfmt` is bundled. Format the buffer, a file, or the whole repo. |
| **Changes** | The git diff, a dry build, commit, `nix flake update`, rollback. |
| **Upgrade** | NixOS release, flake inputs, kernel series, NVIDIA driver and Flatpak apps in one place, with a preview of every version that will change. |
| **Apply** | `ctrl+a` from any screen syncs to `/etc/nixos` and runs `nixos-rebuild switch --flake`. |
| **One-liners** | `nixtui add ripgrep -c cliAndCore --apply` — add and rebuild from a script. |

---

## Usage

```text
nixtui                                  open the TUI
nixtui search video editor              search packages
nixtui add ripgrep -c cliAndCore        add to a list
nixtui add ripgrep -c cliAndCore --apply   …and rebuild
nixtui remove ripgrep                   remove a package
nixtui list                             show the lists and their entries
nixtui store                            sizes, copies and stale versions
nixtui info firefox                     size before installing
nixtui clean [--run KEY]                what a GC and old generations would free; run one
nixtui fmt [--check] [files…]           format .nix files
nixtui apply                            sync to the live flake and switch
nixtui upgrade [--preview]              what can be upgraded (and what applying would change)
nixtui update [--check]                 look for a newer release and update
nixtui --version
```

**Flags** (or environment): `--repo` / `NIXTUI_REPO` (default `~/nixos-config`),
`--live` (default `/etc/nixos`), `--host` / `NIXTUI_HOST` (default `nixos`),
`--file` (default `<repo>/modules/packages.nix`), `--channel` (read from your
`flake.nix` by default), `--no-update-check`.

### Keys

| Key | Action |
|---|---|
| `tab` / `shift+tab` | next / previous tab |
| `↑ ↓` `pgup` `pgdn` | move |
| `enter` (Search) | add the selected package to a list |
| `ctrl+g` (Search) | size and download from the binary cache |
| `x` · `e` (Installed) | remove entry · open in the editor at that line |
| `enter` · `f` (Files) | edit · format the file |
| `ctrl+s` · `ctrl+f` · `esc` (editor) | save · format · close |
| `b` `c` `F` `u` `R` `r` (Changes) | dry build · commit · format all · flake update · rollback · refresh |
| `s` · `enter` · `r` (Store) | sort · every copy and its GC roots · rescan |
| `c` (Store) | clean: choose an option, `enter` to review, `y` to run |
| `enter` `U` `p` `r` (Upgrade) | upgrade the row · update all inputs · preview · recheck |
| `ctrl+a` | apply (rebuild) |

---

## The Store tab

For every package in your config it shows:

| Column | Meaning |
|---|---|
| **SIZE** | The package's own store path, on its own. Wrapper packages (Android Studio, bottles…) can be tiny here. |
| **CLOSURE** | The package plus every dependency it pulls in. This is its real disk cost. |
| **COPIES** | Realised store paths of this package, any version. |
| **VERS** | Distinct versions among those copies. |
| **STALE** | Bytes in copies the **running system no longer uses** — red when there is something to reclaim. |

The header adds the whole store, the running system's closure, and how many
system generations exist. Press `enter` on a package to see each copy, whether
it is current or old, and for old ones **what keeps them alive** (a generation, a
profile, a `result` link) or that nothing does and a garbage collection will
free it.

Auxiliary derivations that share a name (`bottles-63.2-init`,
`ripgrep-15.2.0-vendor-staging`) are not counted as versions of the package.

### Cleaning

`c` opens the cleaning options, each with how much it frees:

| Option | Runs |
|---|---|
| **Collect garbage** | `nix-store --gc` — store paths nothing uses; every generation stays. |
| **Keep the last 5 system generations** | deletes older system generations and old user-profile generations, refreshes the boot menu, collects. |
| **System generations older than 14 days** | `--delete-generations 14d` (keeps the one active at the cut-off), boot menu, collect. Shown only when it removes something. |
| **All old generations** | everything but the current generation — no rollback afterwards. |
| **Build result links** | removes `result` symlinks left by `nix build` that keep outputs alive, then collects. |
| **Optimise** | `nix-store --optimise` — hard-links identical files. |

The estimate follows the garbage collector's own rule: nixtui reads the GC
roots, takes the closure of what would remain (plus the `.drv` closures that
`keep-derivations` keeps) and sums the size of everything else. `enter` shows the
links that will be deleted and the exact commands; `y` runs them in your
terminal, where `sudo` asks for your password, and prints the free space before
and after. `nixtui clean` prints the same table; `nixtui clean --run recommended`
runs one option after a confirmation.

---

## The Upgrade tab

One row per thing that can be upgraded, checked when you open the tab:

| Row | What it shows | `enter` |
|---|---|---|
| **NixOS release** | Your channel, its end of support, and whether a newer stable release exists (asked of channels.nixos.org). | Pick a release or `nixos-unstable`. `flake.nix` is rewritten (inputs on the matching `release-YY.MM` branch, like home-manager, move with it) and `nix flake lock` re-locks only those inputs. |
| **Flake inputs** | Each input's locked revision and age; older than 30 days is highlighted. Apps and everything else from nixpkgs move forward here. | `nix flake update <input>`. `U` updates all. |
| **Kernel** | `boot.kernelPackages` and its version, with the version of every common series. | Rewrite `boot.kernelPackages = pkgs.<series>;`. |
| **NVIDIA driver** | The configured driver, every `nvidiaPackages` variant for your kernel, and the newest release on download.nvidia.com. | Switch `hardware.nvidia.package` to a nixpkgs variant, or **pin** a release nixpkgs doesn't have yet: nixtui fetches the installers and NVIDIA's GitHub sources and writes a `mkDriver { … }` block with their hashes. |
| **Flatpak apps** | Pending `flatpak` updates (only if Flatpak is installed). | Runs `flatpak update` in your terminal. |

Versions come from `nix eval` of your configuration, so nothing is built to
show them. `p` previews what applying would change against the running system:
an exact `nix store diff-closures` when the new system is already built,
otherwise the version changes found in a dry run, with the download size.

Every change edits only the working copy. Review it in Changes, then apply
with `ctrl+a`. `system.stateVersion` is never touched; after a release or
kernel change, reboot.

---

## How it edits your config

nixtui expects `modules/packages.nix` to contain named lists:

```nix
let
  cliAndCore = with pkgs; [
    vim
    git
    ripgrep
  ];
in
{
  environment.systemPackages = cliAndCore ++ [ ];
}
```

It edits those lists **line by line** and leaves everything else — comments,
formatting, other options — byte for byte. It works with compact lines
(`vim wget curl`) and with one-package-per-line nixfmt style. Lists that don't
start with `with pkgs;` are handled by adding `pkgs.`.

Parenthesised entries such as `(microsoft-edge.override { … })` show as
`(complex)`. nixtui never rewrites them; open them in the editor.

**Safety.** Nothing is deleted or rebuilt without you asking. Adding a package
only changes a text file you can see in the Changes tab. `apply` copies your
working repo to `/etc/nixos` (leaving `secrets/` alone) and runs
`nixos-rebuild`; `sudo` prompts in your own terminal. Rollback is
`sudo nixos-rebuild switch --rollback`, also under `R`.

---

## Develop

**Requirements:** Go `1.26.10` or newer. No cgo, no system libraries.

```bash
nix develop        # Go + gopls, or just have Go installed
make run
make check         # vet + test + gofmt, what CI runs
make build         # bin/nixtui
make dist          # release binaries and checksums in dist/
```

Try it safely against a throwaway copy of your config:

```bash
cp -r ~/nixos-config /tmp/try && go run . --repo /tmp/try
```

Cut a release by bumping `VERSION`, committing, then:

```bash
git tag "v$(tr -d '[:space:]' < VERSION)"
git push origin main --follow-tags
```

Actions tests, builds the binaries, and attaches them (with `sha256sums.txt`) to
the GitHub Release. The tag must match `VERSION`, or the release fails.

---

## Architecture (short)

- **Index** — streams the channel's `packages.json.br` once into a slim local cache
- **Nix file** — a line-oriented parser/editor for the package lists (`nixfile.go`)
- **Store** — `nix eval` resolves attributes in your flake's own nixpkgs, then `nix path-info` sizes them
- **UI** — Bubble Tea, five tabs plus the picker and the editor
- **Format** — `nixfmt` over stdin, bundled by the Nix package

```text
search / add / remove ─▶ modules/packages.nix ─▶ git diff ─▶ apply
                                                              │
                  ~/nixos-config ──rsync──▶ /etc/nixos ──▶ nixos-rebuild switch --flake
```

---

## License

[AGPL-3.0](LICENSE) — use, study, modify and redistribute freely; if you run a
modified version as a network service, its users are entitled to your source.

The name **nixtui** and the logo are not covered by that licence. Fork the code,
but please ship a fork under a different name and icon.

---

<p align="center">
  Made by <a href="https://shenepoy.com"><strong>shenepoy</strong></a>
  ·
  <a href="https://github.com/Shenepoy">GitHub</a>
</p>
