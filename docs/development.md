# Development

[← README](../README.md)

How the source is laid out, how to build, test and measure coverage, and how a release is
made. gtix is written in Go (1.24 or newer) and runs on Linux and macOS with git 2.42 or newer (it says so when git is older).

## Layout

```
gtix/main.go        entry point (the command is named after its directory)
internal/ticket     model, file format, workflow, analysis (ready, next, blocked, critical path, epics)
internal/store      the store: where it is (store.go, where.go), init (init.go), ticket files and
                    logs (tickets.go), changes, locking and recovery (mutate.go), loading
                    (loader.go), commits (commit.go), sync and conflict resolution (sync.go)
internal/coderepo   the code repository around the working directory: actor, branch, scopes
internal/digest     what a sync brought in, as changes and lines
internal/safepath   writes into a repository: never out of it through a link, always whole
internal/render     terminal text shared by the CLI and the monitor
internal/monitor    Bubble Tea dashboard and --once snapshot
internal/cli        cobra commands
internal/harness    agent harnesses for `gtix agents --install` and the init wizard, one file each
internal/mcp        the MCP server behind `gtix mcp`
internal/export     the formats of `gtix export`
site                gtix.dev pages (go-import tags), published by the pages workflow
release             the release key's allowed_signers and sign.sh (make sign-release)
docs                these pages, and demo.gif for the README (recorded with asciinema, rendered with agg)
```

Dependencies: cobra, yaml.v3, Charm's bubbletea and lipgloss (and their transitive modules).

## Build and test

`make build` builds `bin/gtix` (with the version from `git describe`); `make install` installs
it like `go install`.

`make test` runs the tests with the race detector, `make vet` checks vet and gofmt, and
`make cover` measures coverage across packages, including the runs of the program that the
terminal tests start (per package and in total; HTML report in `.cover/index.html`). CI runs
all three and puts the coverage in the run's summary. `make clean` removes `bin/` and `.cover/`.

## Adding a harness

A harness is a declarative `harness.Harness` in a file of its own under `internal/harness`,
registered from `init`; nothing else changes. For example (`internal/harness/kiro.go`):

```go
func init() {
	Register(Harness{
		Key: "kiro", Name: "Kiro",
		Bins: []string{"kiro-cli", "kiro"}, Dirs: []string{"~/.kiro"},
		ProjectMCP:    JSONFile{Path: ".kiro/settings/mcp.json", Keys: []string{"mcpServers"}},
		UserMCP:       JSONFile{Path: "~/.kiro/settings/mcp.json", Keys: []string{"mcpServers"}},
		ProjectSkills: []string{".kiro/skills"},
		UserSkills:    []string{"~/.kiro/skills"},
	})
}
```

- `Bins` and `Dirs` find it on the machine (`~/` is the home directory; other paths are in
  the project).
- `ProjectMCP` and `UserMCP` say how the server is added: `JSONFile` (merge into the object
  under `Keys`; `Entry` when the entry is not the usual `command`/`args`/`env`), `Block`
  (append text to a TOML or rc file, with `Has` recognising an existing entry), `YAMLFile`,
  or `Cmd(...)` to run the harness's own command (`{actor}` becomes its `GTIX_ACTOR`). Leave
  one out when the harness has no such configuration: it gets the skill instead.
- `ProjectSkills` and `UserSkills` are the skill directories it reads; prefer `.agents/skills`
  when it reads that, so one file serves many harnesses.
- `Note` is shown in the wizard: a step the user still has to take.

Name the documentation you followed in the file's comment, then run
`GTIX_UPDATE_DOCS=1 go test ./internal/harness` to update the table in
[agents.md](agents.md). `TestEveryHarnessIsComplete` checks the declaration, and
`TestProjectInstallWritesProjectFiles` / `TestUserInstallUsesTheHarnessCommands` install every
harness into a temporary directory.

## Releasing

Push a version tag (`git tag v1.2.3 && git push origin v1.2.3`): the release workflow
(`.github/workflows/release.yml`) runs the tests, then GoReleaser (`.goreleaser.yaml`) builds
the binaries for Linux and macOS and publishes them as a GitHub release with a changelog from
the git history. Tags with a pre-release suffix (`v1.2.3-rc1`) are marked as pre-releases.

Only the maintainer can push, move or delete `v*` tags (the ruleset "release tags" on the
repository; administrators bypass it), so nobody else can start a release.

When the release is published, sign it on the maintainer's machine:

```sh
make sign-release V=v1.2.3     # KEY=... for another key than ~/.ssh/id_ed25519_gtix_release
make check-release V=v1.2.3    # the same checks, without signing
```

`release/sign.sh` signs only what it can rebuild. It checks that the tag on
github.com/gtix-dev/gtix names the same commit as the tag here; that the release holds exactly
the archives `checksums.txt` lists, each matching its line, and `checksums.txt` nothing else;
it builds every archive's binary from this repository's tag (with the Go version in its
`go.mod`, the release's flags and none of this machine's Go settings: the builds are
reproducible) and requires each to match the release's byte for byte, and every other file
of an archive to be a regular file and the tag's own. Then it signs `checksums.txt` with the
release key (`ssh-keygen -Y sign`, namespace `gtix-release`), checks the signature against
[`release/allowed_signers`](../release/allowed_signers) and uploads `checksums.txt.sig`.

The key never leaves that machine, and what it signs was built here from the maintainer's own
tag: a compromised GitHub account or release workflow can publish a release, but not one that
gets signed, so not one that `gtix upgrade` installs (it checks this signature against the
public key built into gtix). What the key cannot catch is a malicious commit under the tag
itself. Anyone can check a release by hand:

```sh
gh release download v1.2.3 -R gtix-dev/gtix -p 'checksums.txt*' -p '*_linux_amd64.tar.gz'
ssh-keygen -Y verify -f release/allowed_signers -I gtix-release -n gtix-release \
  -s checksums.txt.sig < checksums.txt
grep _linux_amd64 checksums.txt | sha256sum -c     # macOS: shasum -a 256 -c
```

A new release key means a new `release/allowed_signers` and a gtix built with it: releases
signed with the new key verify only in gtix versions that carry it.

`make release-snapshot` builds the same archives locally into `dist/` without publishing
anything.
