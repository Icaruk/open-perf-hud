# How to make a release

Steps to cut a new release of Open Perf HUD. Commands run from the repo root
on Windows.

1. **Bump the version** — `const version` in `main.go`
   (semver: fix → patch, feature → minor).

2. **Prepare the build** — `task check`
   (gofmt + go vet + go test; all three must be clean).

3. **Build** — `task build`
   (produces `open-perf-hud.exe` and `oph-cli.exe` with the right flags —
   never build the release exe by hand: the GUI flag lives in the Taskfile).

4. **Capture the screenshot** — `task settings-shot`
   (refreshes `docs/settings.png`, the image the README links; it closes the
   running instance for a few seconds).

5. **Update README.md** — new features go into the Settings table and the
   relevant sections; new commands into the command-line table.

6. **Write the changelog** — `CHANGELOG.md`, latest first, for
   non-technical users: what changed from their point of view, no internals.
   Format: `## X.Y.Z - DATE` with `### Changed`, `### Added`, `### Removed`,
   `### Fixed` (in that order, only the ones that apply), one line per
   change, imperative mood ("Add…"), breaking changes first with a bold
   **Breaking:** prefix. Add the reference link to the GitHub release at the
   bottom.

7. **Commit and push** (Conventional Commits, English, imperative subject):

   ```
   git add -u
   git commit -m "feat(overlay): ..."
   git pull --rebase
   git push
   ```

8. **Release on GitHub with the binary attached** — write the notes to a
   file first (long notes or special chars break `--notes` in pwsh), mirroring
   the changelog entry:

   ```
   gh release create vX.Y.Z open-perf-hud.exe --title vX.Y.Z --notes-file <file>
   ```

   Replacing a broken asset without a new release:
   `gh release upload vX.Y.Z open-perf-hud.exe --clobber`.

9. **Sanity check** — the exe's PE subsystem must be 2 (GUI); read the
   uint16 at PE header offset +0x5C:

   ```powershell
   $b=[IO.File]::ReadAllBytes('.\open-perf-hud.exe'); $off=[BitConverter]::ToInt32($b,0x3C); [BitConverter]::ToUInt16($b,$off+0x5C)
   ```
