# Helm end-to-end tests

These tests exercise a real `helm` binary against real external systems: an OCI
registry, and optionally a Kubernetes cluster. They are guarded by the `e2e`
build tag, so they are never compiled or run by `make test`.

Unlike the unit tests, nothing here is faked. The registry is a real registry,
and the Kubernetes test installs into whatever cluster your current kubecontext
points at.

## Running

```console
$ export HELM_E2E_REGISTRY=ghcr.io/your-org
$ export HELM_E2E_USERNAME=your-user
$ export HELM_E2E_PASSWORD=your-token
$ make test-e2e
```

Any OCI registry works, not just GHCR. To run against a local registry:

```console
$ export HELM_E2E_REGISTRY=localhost:5000/charts
$ export HELM_E2E_PLAIN_HTTP=true
```

A default `registry` (distribution) deployment serves anonymous access and accepts any
credential. Against such a registry there is no authentication to exercise, so
the invalid-credential test detects this and skips itself. Run against an
auth-enabled registry to cover that path.

## Configuration

| Variable               | Required | Description                                                                                    |
| ---------------------- | -------- | ---------------------------------------------------------------------------------------------- |
| `HELM_E2E_REGISTRY`    | yes      | Registry namespace to push to, without a scheme (e.g. `ghcr.io/your-org`).                       |
| `HELM_E2E_USERNAME`    | yes      | Username for the registry.                                                                       |
| `HELM_E2E_PASSWORD`    | yes      | Password or token for the registry. Passed to helm on stdin and never logged.                    |
| `HELM_E2E_REPO`        | no       | Repository path under the registry. Defaults to `helm-e2e`.                                      |
| `HELM_E2E_ISOLATE`     | no       | Append a per-run suffix to the repository path. Off by default; see below.                       |
| `HELM_E2E_SINGLE_REPO` | no       | Push every fixture into this one repository instead. See below.                                  |
| `HELM_E2E_BIN`         | no       | Path to a prebuilt helm binary. Defaults to building one from the working tree.                  |
| `HELM_E2E_PLAIN_HTTP`  | no       | Set to use plain HTTP, for registries without TLS.                                               |
| `HELM_E2E_KUBERNETES`  | no       | Set to run the install test against the current kubecontext. Off by default because it mutates.  |
| `HELM_E2E_NAMESPACE`   | no       | Namespace for the Kubernetes test. Defaults to a unique `helm-e2e-<run id>` namespace.           |

Because the `e2e` build tag is already an explicit opt-in, a missing required
variable fails the test rather than silently skipping it.

## Repository layout

Helm appends the chart name to the push target, so a run touches one repository
per fixture:

```
<HELM_E2E_REGISTRY>/<HELM_E2E_REPO>/test
<HELM_E2E_REGISTRY>/<HELM_E2E_REPO>/compressedchart
<HELM_E2E_REGISTRY>/<HELM_E2E_REPO>/compressedchart-with-hyphens
<HELM_E2E_REGISTRY>/<HELM_E2E_REPO>/unicode-chart
<HELM_E2E_REGISTRY>/<HELM_E2E_REPO>/index
<HELM_E2E_REGISTRY>/<HELM_E2E_REPO>/abs-index
```

The last two hold the chart repository index artifact and are pushed by the
`TestOCIRepositoryIndexWorkflow` workflow. The whole set is stable by default.
The fixtures are immutable, so re-running overwrites each tag with
byte-identical content: concurrent runs do not interfere, a shared registry
does not accumulate repositories over time, and registries that require a
repository to exist before a push (ECR) can have these created ahead of time.
The index is generated over the same fixtures and its timestamps are
normalized, so it too is byte-identical on every run.

Set `HELM_E2E_ISOLATE` to append a per-run suffix instead, which is useful when
several people share one registry namespace and you want a run to stand alone.
Note that stable paths stay safe only while every test pushes identical content
under a given tag; a test that pushes mutated content under a fixed tag would
need isolation.

## Single-repository mode

Some registries cannot hold the layout above. Docker Hub does not nest
repository paths, so `<namespace>/helm-e2e/test` is not a valid repository, and
an access token scoped to one repository cannot write to the others anyway.

Set `HELM_E2E_SINGLE_REPO` to the name of a repository that already exists
directly under `HELM_E2E_REGISTRY`. Because helm always pushes a chart to a
repository named after the chart, each fixture is repackaged under that name,
and its original name is folded into a prerelease version to keep the fixtures
apart:

```
<HELM_E2E_REGISTRY>/<HELM_E2E_SINGLE_REPO>:0.1.0-test
<HELM_E2E_REGISTRY>/<HELM_E2E_SINGLE_REPO>:0.1.0-compressedchart
<HELM_E2E_REGISTRY>/<HELM_E2E_SINGLE_REPO>:0.1.0-compressedchart-with-hyphens
<HELM_E2E_REGISTRY>/<HELM_E2E_SINGLE_REPO>:0.1.0-unicode-chart
```

`HELM_E2E_REPO` is ignored in this mode, and `HELM_E2E_ISOLATE` appends the run
ID to each version rather than to the repository path. Coverage that depends
on the chart's own name, such as hyphens in the name, does not apply here.

```console
$ export HELM_E2E_REGISTRY=registry-1.docker.io/your-namespace
$ export HELM_E2E_SINGLE_REPO=helm-e2e
```

## Running against hosted registries

The suite has no registry-specific behavior — everything comes from the
environment — so covering a new registry is a matter of pointing the same tests
at it. `.github/workflows/e2e-registries.yml` runs it on a schedule against
each registry in its matrix, to catch changes that break a particular registry
implementation rather than OCI in general. The comments in that workflow say
which registries run in single-repository mode and what kind of token each one
needs.

Each registry is one entry in that workflow's matrix, configured by the same
settings named after its id: `vars.E2E_<ID>_REGISTRY`,
`vars.E2E_<ID>_NAMESPACE`, `vars.E2E_<ID>_REPOSITORY`,
`secrets.E2E_<ID>_USERNAME` and `secrets.E2E_<ID>_PASSWORD`. The username is
still read from `vars.E2E_<ID>_USERNAME` when no secret is set. Adding a
registry is a new matrix entry, saying whether it needs single-repository mode,
plus those settings.

To run the suite yourself against one of those registries, set
`HELM_E2E_USERNAME` and `HELM_E2E_PASSWORD` to the same credential, and
`HELM_E2E_REGISTRY` to `<registry>/<namespace>/<repository>`. For a
single-repository registry, set `HELM_E2E_REGISTRY` to `<registry>/<namespace>`
and `HELM_E2E_SINGLE_REPO` to `<repository>` instead.

A default `registry` serves anonymous access, so the invalid-credential test
skips itself there, as described above.

The Kubernetes test deletes the namespace it creates. If you supply
`HELM_E2E_NAMESPACE`, that namespace is left in place and only the releases are
uninstalled.
