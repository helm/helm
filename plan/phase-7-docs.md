# Phase 7: documentation

This phase covers in-repo docs (help text and Go doc comments) and the `helm-www` pages. Doc work has no red/green tests, but every command the docs show must also run in a phase 4–6 or phase 8 test, so the docs can't drift from the code.

Commits: the in-repo part is one `helm/helm` commit, `docs: document oci:// chart repositories (HIP-9999)`. The `helm-www` part is one commit in a local clone. Nothing is pushed and no PR is opened.

**Prerequisite:** a local clone of `helm/helm-www`, for example at `../helm-www`, that the sandbox may write to. At planning time the sandbox could not list `..`, so before this phase the user must clone it and grant access (for example `nono run --profile pi --allow ../helm-www -- pi`). If it isn't available, stop and ask; don't work around it.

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

- [ ] Every new exported identifier has a Go doc comment. Lint won't catch a missing one, because `.golangci.yml` excludes the `comments` preset, so check by hand.
- [ ] `helm repo add --help`, `helm repo index --help` and `helm repo push --help` show the new text.
- [ ] `make test` is green, and the `helm/helm` docs commit is made.
- [ ] The `helm-www` commit is made locally (its site build runs if available). Every command it shows appears in a test.
