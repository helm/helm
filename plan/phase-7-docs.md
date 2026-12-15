# Phase 7: documentation

Status: **Done** (2026-12-15). Results and deviations are under "Results" at the end of this file.

This phase covers in-repo docs (help text and Go doc comments) and the `helm-www` pages. Doc work has no red/green tests, but every command the docs show must also run in a phase 4–6 or phase 8 test, so the docs can't drift from the code.

Commits: the in-repo part is one `helm/helm` commit, `docs: document oci:// chart repositories (HIP-9999)`. The `helm-www` part is one commit in a local clone, in a new appropriate branch. Nothing is pushed and no PR is opened.

**Prerequisite:** a local clone of `helm/helm-www` at `../helm-www`.

## 7.1 In `helm/helm`

Phases 1–6 already add a doc comment to each exported identifier when they introduce it. This phase checks they are complete and adds the CLI help and package docs.

| Where | Change |
|---|---|
| `pkg/registry/constants.go`, `repository_index.go` | Doc comments for every exported identifier, citing HIP-9999: D3 reference rules, D4 size semantics (0 = unlimited; no option = 100 MiB), D5 layer rules |
| `pkg/registry/doc.go` | One paragraph: the client also pushes and pulls Helm repository index artifacts |
| `pkg/getter/getter.go` | The `WithArtifactType` doc lists `"repository-index"` |
| `pkg/repo/v1/doc.go` | "A chart repository is an HTTP server…" becomes "…an HTTP server, or an OCI registry holding an index artifact (HIP-9999)…". Add one sentence on relative `./name:tag` URLs |
| `pkg/repo/v1/chartrepo.go` | Docs for `Entry.PlainHTTP` (same-host scope), `WithPlainHTTP` and `FindChartVersionInRepoURL`. `ResolveReferenceURL` gains an "oci:// bases" paragraph (D7: parent namespace, `./` required, trailing `/` ignored) |
| `pkg/repo/v1/index.go` | `MustAdd` and `IndexDirectory` docs describe the `oci://` base behaviour (D8) |
| `pkg/cmd/repo_add.go` | Long help gets an OCI example and `--plain-http` (text below) |
| `pkg/cmd/repo_index.go` | `repoIndexDesc` gets the OCI paragraph (text below) |
| `pkg/cmd/repo_push.go` | Review `repoPushDesc` from phase 4 |
| `pkg/cmd/repo.go` | `repoHelm` lists `push` |

`repo add` help addition:

```text
An OCI registry can host a chart repository index artifact (see 'helm repo push').
Add it by its full OCI reference; the tag defaults to "latest":

    $ helm repo add platform oci://registry.example.com/platform/index
    $ helm repo add platform oci://localhost:5000/platform/index:v2 --plain-http

'--plain-http' is stored with the repository and only applies to its registry host.
```

`repo index` help addition:

```text
When '--url' is an oci:// reference, chart URLs are written as OCI references
'<url>/<name>:<version>' ('+' in versions becomes '_'). Use '--url oci://' to
write relative references './<name>:<version>', which resolve next to the index
artifact and keep working when the registry project is mirrored.
```

## 7.2 In the local `helm-www` clone

The paths below were checked with `gh api repos/helm/helm-www/contents/docs/...`.

| File | Change |
|---|---|
| `docs/topics/registries.mdx` | **Terminology fix** at line 17: today it says "An OCI-based registry can contain zero or more Helm repositories", using "repository" for an OCI namespace. Reword it to keep "OCI repository" (a path) separate from "chart repository" (an index). |
| same | **New section, "Chart repository indexes in OCI registries"**, after "Commands for working with registries". It covers: the artifact (the HIP §1 manifest, shown with a real digest and size from a phase 8 run); publishing (`helm package` → `helm push` → `helm repo index . --url oci://` → `helm repo push`); consuming (`repo add`, `search repo` offline, `install platform/x`, `--repo oci://…`); references (tag default `latest`, the digest wins over the tag, digest pinning); relative vs absolute URLs and mirroring (`oras cp`, Harbor replication); credentials (`helm registry login`, `repo add --username`, scoping to the index host, and `--pass-credentials-all`, which offers the credentials everywhere and also **stops** `helm registry login` credentials being used for other registries); `--plain-http` and its same-host scope; digest verification of every chart download from an OCI-hosted index. |
| same, **"Caveats" subsection** | `repo push` is last-writer-wins; immutable-tag policies block updates to `latest`; registry GC can break digest pins to old indexes; re-packaging a chart changes its digest, so `helm repo index` must run on the exact `.tgz` that was pushed; how to add charts to an existing index (fetch it with `helm repo add` then copy `$HELM_REPOSITORY_CACHE/<name>-index.yaml`, or `oras pull` and `gunzip`, then `helm repo index --merge`); registries that reject OCI 1.1 artifacts can take an index pushed with `oras push --image-spec v1.0`, which Helm reads. |
| same, **"Using Helm v3 and v4 side by side" note** | The HIP's Backwards compatibility caveats. Both versions share `repositories.yaml` and the cache by default. After v4 adds an `oci://` repository, v3's `helm repo update` (no arguments) exits non-zero. Any v3 `repo add` or `remove` drops `plain_http`. v3 can't resolve relative OCI chart URLs from a cache written by v4. Workaround: separate `HELM_CONFIG_HOME`/`HELM_CACHE_HOME` per major version. |
| same, "Specifying dependencies" | The HIP §3 table. Recommend `@alias` for index-backed dependencies, and say that a literal `oci://` dependency means "index" only on machines where that URL is a configured repository. |
| same, "Migrating from chart repos" | Add: you can now also publish the index itself to the registry. |
| `docs/topics/chart_repository.md` | "Hosting Chart Repositories" gains an "OCI registry" subsection that links to the registries section; "The index file" gains a note on OCI URLs in `urls`. |
| `docs/helm/helm_repo_push.md` (new), `helm_repo_add.md`, `helm_repo_index.md`, `helm_repo.md` | Regenerate from the phase 6 binary with `helm docs --type markdown`, and copy only these four files. |

## Done when

- [x] Checked by hand: every identifier from phases 1–6 has one; this commit adds what the phase file asks (see Results).
- [x] Verified on the built binary.
- [x] Run 18 of `plan/baseline.md` is green; the commit is `a384b1cb7`.
- [x] The commit is `a86bdda7` on branch `hip-9999-oci-index`. The site build did not run: `node_modules` is not installed (see Results). Commands shown are covered by phase 3–6 tests; the e2e run is phase 8.

## Results (2026-12-15)

### Outcome

- The docs of `helm/helm` are one commit, `a384b1cb7`, `docs: document oci:// chart repositories (HIP-9999)`, comments and help text only, signed off.
- The docs of `helm-www` are one commit, `a86bdda7`, `docs: OCI chart repository indexes (HIP-9999)`, on the branch `hip-9999-oci-index` of `../helm-www`, signed off. Nothing is pushed.
- The `crit` review took 3 rounds on `helm-www` and 1 on `helm/helm`. `helm/helm` was approved with no comments in round 1. `helm-www` had 7 comments in round 1, 3 of them carried to round 2, and was approved in round 3.

### 7.1 In `helm/helm`

- Every new exported identifier of phases 1–6 was checked by hand: all had doc comments already. What this commit adds is what the phase file asks and what the review found:
  - `PullRepositoryIndex` documents the pre-OCI-1.1 `config.mediaType` fallback, and a `// //` typo in an unexported comment is fixed.
  - `pkg/repo/v1/doc.go` says a repository is an HTTP server or an OCI registry holding an index artifact, explains relative `./name:tag` URLs, and says an `oci://` URL in `repositories.yaml` names the artifact directly.
  - `Entry.PlainHTTP` and `WithPlainHTTP` document the host scope; `FindChartVersionInRepoURL` documents the digest and metadata of the entry.
  - `ResolveReferenceURL` documents parent-namespace resolution, the ignored trailing `/`, and why a bare `name:tag` is rejected.
  - `MustAdd` and `IndexDirectory` document the exact D8 forms, including the `+` to `_` conversion.
  - `repo add` help gains the stored `--plain-http` line, `repo index` gains the OCI `--url` paragraph, and `repo push` gains a usage example.
- The identifiers listed in the phase file's 7.1 table were already documented by the phases that introduced them. `pkg/getter/getter.go` already lists `"repository-index"` on `WithArtifactType`, and `repoHelm` already lists `push`.

### 7.2 In `helm-www`

- The terminology fix keeps "OCI repository" (a path) and "Helm chart repository" (an index.yaml catalog) apart.
- The new section "Chart repository indexes in OCI registries" covers the artifact, publishing, consuming, references and digest pinning, relative versus absolute URLs and mirroring, credentials with their scoping and `--pass-credentials-all`, `--plain-http` and its host scope, and digest verification.
- The "Caveats" subsection has all seven items of the phase file: last-writer-wins, immutable tags, GC against digest pins, re-packaged charts, adding charts to an existing index through the update cache or `oras pull` and `--merge`, and pre-OCI-1.1 registries with the `oras push --image-spec v1.0` command.
- "Using Helm v3 and v4 side by side" has the three caveats of the HIP's backwards-compatibility section and the separate `HELM_CONFIG_HOME`/`HELM_CACHE_HOME` workaround.
- "Specifying dependencies" has the HIP section 3 table, the `@alias` recommendation, and the reason: a literal `oci://` dependency means "index" only on machines where that URL is configured.
- "Migrating from chart repos" says publishing the index to the registry keeps `repo add`, `search repo` and `@alias` dependencies without an HTTP server.
- `chart_repository.md` mentions OCI-hosted indexes in the definition, notes `oci://` and relative `./` URLs under "The index file", and gains an "OCI registry" subsection under "Hosting Chart Repositories".
- The four CLI pages were generated by `bin/helm docs --type markdown --generate-headers` built from `a384b1cb7`, with the frontmatter, H2-title and `/helm/` link post-processing of `scripts/regenerate-cli-docs.mjs` applied.

### Differences from the phase file

- The manifest digest and size come from running the artifact-packing code of phase 1 (`gzip.BestCompression`, `oras.PackManifest`) on a real `helm repo index --url oci://` output, not from a phase 8 run. Phase 8 has not run. The `data: "e30="` field on the empty config descriptor, which the HIP example does not show, is in the real manifest and is kept.
- The CLI prose uses `URL/NAME:VERSION` and `oci://HOST/PATH[:TAG]` instead of angle brackets, because Docusaurus parses `.md` as CommonMark and swallows un-escaped `<...>` as HTML. `helm repo index --help` shows `<host>` in its flag usage, which cobra emits inside backticks.
- The regenerated CLI pages keep the boolean-flag formatting of the previous release (`--help` without `[=true|false]`) on unchanged flags, for a minimal diff. Current `helm/helm main` has `spf13/pflag` v1.1.0, which renders that suffix; it arrives with the next full regeneration of `docs/helm/`.
- The phase file says `docs/helm/helm_repo.md` and friends, and the commands it shows must run in a phase 4–6 or 8 test. The `repo push` example in the help and the pages is covered by `TestRepoPushCmd*` (phase 4), the `repo add` examples by `TestRepoAdd_OCI*` (phase 4), and the `repo index` paragraph by `TestIndexDirectory_OCI` and `TestRepoIndexCmd_OCI` (phases 3–4).
- The site build did not run: `node_modules` is not installed, and installing it needs an npm download that the sandbox has not done before. The pages pass the static checks that ran: no angle brackets or braces outside code fences and backticks, no whitespace errors, American spelling.

### For the record

- `helm/helm` was reviewed in one round, approved with no comments (`/tmp/crit-phase7-helm.log`). `helm-www` was reviewed in three rounds (`/tmp/crit-phase7-www-round{1,2,3}.log`), approved in round 3 with `approved: true` in the log.
- Gates for the `helm/helm` part, run 18 of `plan/baseline.md`: `make format` clean, `make test-style` 0 issues, `make test` green with no failure and no race report, 257 s.
