# Helm Security Model and Threat Model

| Field | Value |
|---|---|
| **Status** | Draft for maintainer and security-team review. Not yet ratified. |
| **Model version** | `0.3-draft` |
| **Applies to** | Helm v4: the `helm` CLI and documented Go SDK APIs on the `main` branch. |
| **First normative Helm release** | To be recorded when this document is ratified and merged. |
| **Owners** | Helm project maintainers, with review by members of the Helm security team. |
| **Last reviewed** | 2026-12-20 |
| **Maintenance** | Living document. Changes follow the normal pull-request process and the change-control rules in section 16. |

---

## 1. Purpose and interpretation

Helm downloads, resolves, verifies, parses, renders, stores, and applies content that Helm did not create. It also acts with authority supplied by an operator: filesystem access, repository and registry credentials, signing keys, and Kubernetes credentials. Helm therefore has security boundaries even though Kubernetes, rather than Helm, performs authentication and authorization for cluster operations.

This document serves three related purposes:

1. **Security model and security contract.** It states what users may and may not expect Helm to protect.
2. **Threat model.** It identifies the relevant principals, assets, capabilities, trust boundaries, threats, controls, accepted risks, and residual risks.
3. **Vulnerability-classification policy.** It gives reporters and maintainers a repeatable way to classify reported behavior.

The document is intended for:

- Helm users, chart authors, plugin authors, cluster operators, and SDK embedders;
- security researchers and vulnerability reporters; and
- Helm maintainers and members of the Helm security team.

The structure follows the four questions commonly used in threat modeling:

1. What are we working on?
2. What can go wrong?
3. What will we do about it?
4. Did we do a good enough job?

### 1.1 Normative and informative text

The security properties in section 7 are **normative** once this document is ratified. The words **MUST**, **MUST NOT**, **SHOULD**, **SHOULD NOT**, and **MAY**, when capitalized, are to be interpreted as requirements on supported Helm behavior.

The architecture, examples, rationale, threat register, source-code references, and user guidance are informative unless they explicitly restate a normative security property.

While this document remains a draft, its normative statements are proposed commitments. Ratification should be accompanied by implementation review and tests showing that supported Helm behavior satisfies those commitments. A mismatch should be fixed, or the proposed commitment should be changed explicitly before ratification; it should not be left ambiguous.

Unresolved decisions are marked inline as `{{ Q-###: ...? }}`. Each question must be answered, converted into an explicit accepted risk or non-guarantee, or removed before the affected text becomes normative. A resolution that changes a triage outcome must update the corresponding security properties, capability profiles, threat entries, scenarios, documentation, and tests.

### 1.2 What this document is not

- **Not a risk backlog.** It does not track every open bug, owner, deadline, or remediation plan.
- **Not proof that Helm has no security defects.** A defect may show that the implementation fails to meet this document.
- **Not a replacement for the Kubernetes security model.** Helm operates within the authentication, authorization, admission, and storage controls of the selected cluster.
- **Not a substitute for command documentation.** Security-sensitive command effects should also be documented next to the relevant command and option.
- **Not the disclosure process.** Suspected vulnerabilities must be reported as described in [SECURITY.md](SECURITY.md) and the [Helm security policy](https://github.com/helm/community/blob/main/SECURITY.md).

---

## 2. Scope, applicability, and versioning

### 2.1 In scope

This model covers supported behavior in:

- the `helm` CLI;
- documented exported APIs under `pkg/` that are used as the Helm Go SDK;
- code under `internal/` that implements those APIs;
- chart loading, dependency resolution, values processing, JSON Schema validation, and template rendering;
- HTTP chart repositories and OCI registry clients;
- chart download, upload, cache, digest, provenance, and signature handling;
- plugin acquisition, verification, installation, discovery, and invocation;
- post-renderers;
- release storage and release-record decoding;
- Helm's Kubernetes client behavior, including resource ownership checks, hooks, tests, `lookup`, install, upgrade, rollback, and uninstall; and
- filesystem output produced by Helm, including caches, downloaded charts, packages, rendered output, lock files, repository configuration, and installed plugins.

### 2.2 Out of scope

| Excluded area | Rationale |
|---|---|
| Kubernetes API server, RBAC, admission, etcd, and node security | Helm cannot strengthen a cluster after it submits a request. Helm's use of the authority it is given remains in scope. |
| The security of workloads and container images described by rendered manifests | Helm submits manifests; it does not fetch or execute the referenced workload images. |
| Whether a chart intentionally deploys a privileged or otherwise dangerous workload | Manifest policy belongs to the operator, pipeline, admission system, and cluster. Helm's parsing, rendering, ownership, and submission behavior remain in scope. |
| Chart repository and OCI registry server implementations | They are external systems and are treated as potentially malicious inputs. |
| Behavior of an installed or explicitly invoked plugin | Installed plugins are trusted code under section 12. Plugin acquisition and the code-execution gate remain in scope. |
| The security of the operator's host OS, user account, home directory, credential helper, or process supervisor | Those systems protect Helm's local process and files. Helm must still avoid granting untrusted content undeclared access to them. |
| Helm's source-control, build, signing, and release infrastructure | This is a separate project supply-chain model. Compromise of the Helm binary or toolchain is not modeled here. |
| Test fixtures and example programs that are not shipped as supported behavior | They are not part of the user-facing product contract. |

### 2.3 Helm versions

This version of the model applies to Helm v4 `main` and becomes normative for the first Helm release recorded in the metadata above after ratification.

{{ Q-001: Which Helm release should be the first governed by this model, and should Helm v3 receive a separate versioned model, an explicit compatibility appendix, or no normative model? }}

Helm v3 is not governed by this document. Helm v3 has different behavior in several areas and must be assessed against its released implementation, documentation, advisories, and security policy. Principles in this document may be useful when assessing Helm v3, but a later Helm v4 security guarantee must not be applied retroactively to narrow the guarantees of an earlier release.

For a released Helm version, the model associated with that release is authoritative. Material changes to a security property or accepted risk require:

- a new model version;
- an entry in the change history;
- review by Helm maintainers and at least one member of the Helm security team; and
- user-facing release notes when the change affects expected security behavior.

### 2.4 SDK contracts and low-level APIs

The normative properties apply to the CLI and to documented high-level SDK behavior.

A low-level SDK API MAY expose a primitive that requires the caller to provide a security control, such as a resource budget, cache-key validation, credential scope, custom resolver, or template function. This is acceptable only when the precondition and consequence are explicit in the public API contract. Failure by an embedder to satisfy an explicit caller precondition is an embedder defect; failure by Helm to honor its documented contract remains a Helm defect.

{{ Q-002: Which exported Go APIs are documented high-level Helm operations, which are intentionally low-level primitives, and where will every low-level security precondition be recorded and tested so that triage does not depend on an implicit distinction? }}

### 2.5 Dependencies

Root-cause ownership and product vulnerability classification are separate questions.

If Helm violates a ratified security property because of behavior in Go's standard library, `client-go`, `oras-go`, a JSON Schema implementation, a compression library, or another dependency, the supported Helm product still violates its security contract. The remediation may be a dependency update or coordinated upstream disclosure, but dependency ownership alone does not make the Helm impact out of scope.

---

## 3. Core security model

The model follows this rule:

> **Helm trusts the operator's explicit security-relevant choices. Helm does not trust chart, repository, registry, network, plugin-source, cluster-stored, or tenant-controlled content. Untrusted content may exercise only the capabilities documented for the command or API and options the operator selected.**

The **operator** is the principal that invokes Helm or configures an SDK operation. It may be a person, CI job, GitOps controller, platform service, or another program.

An SDK host may itself be the operator while accepting requests from untrusted tenants. Those tenants are not operators for this model; they are untrusted principals whose input must remain within the capabilities that the SDK host grants them.

### 3.1 Trust is not one binary decision

The statement that an operator "trusts a chart" is too broad to decide security behavior. At least three independent forms of trust are relevant:

1. **Authenticity trust.** The operator believes the chart bytes were produced by a particular publisher. Provenance verification can provide evidence for this claim.
2. **Deployment authority.** The operator permits the chart to produce manifests and, for commands such as install and upgrade, to have those manifests submitted using the operator's Kubernetes credentials.
3. **Host capability authority.** The operator permits content to use the Helm process's filesystem, network position, environment, credentials, or code-execution facilities.

Selecting a chart may grant deployment authority. It does not by itself grant arbitrary host capability authority. Host capabilities are granted only by documented command behavior, options, or SDK configuration.

A signed chart is still treated as untrusted input for memory safety, path handling, parsing, and host capability confinement. A signature identifies content; it does not prove that the content is benign or authorize every capability of the Helm process.

### 3.2 Principals and attacker capabilities

| Principal | Assumed capability | Trust decision |
|---|---|---|
| **Operator** | Selects command/API, chart reference, destination, values, credentials, cluster, flags, plugins, post-renderers, and trust roots. | Trusted for those explicit choices. An attacker who can already act as the operator is generally outside Helm's boundary. |
| **Chart author or distributor** | Controls chart archives, templates, `Chart.yaml`, values, schemas, dependencies, hooks, CRDs, and files packaged in the chart. | Untrusted input. May use only the capabilities granted to chart content by the selected operation. |
| **Repository operator** | Controls `index.yaml`, chart and provenance responses, URLs, redirects, status codes, sizes, ordering, and timing. | Untrusted. A repository may delegate a chart download URL where the command profile permits it, but does not automatically receive credentials. |
| **OCI registry operator** | Controls registry responses, manifests, blobs, redirects, authentication challenges, sizes, and timing. | Untrusted except for the protocol role explicitly selected by the operator. |
| **Network attacker** | Can observe or modify plaintext traffic and traffic for which the operator disabled certificate verification. | Untrusted. Properly validated TLS and cryptography are assumed not to be broken. |
| **Plugin author or plugin source** | Controls plugin metadata, archives, modules, binaries, installer content, and runtime behavior. | Untrusted before the installation/execution gate; trusted as arbitrary operator-level code after explicit installation or invocation. |
| **Kubernetes API server and cluster operator** | Enforces authentication, authorization, and admission; returns cluster data; stores release records through the selected storage driver. | Authoritative for Kubernetes policy. A malicious selected cluster is outside scope, except that attacker-influenced release records remain subject to parsing bounds. |
| **Release-namespace reader** | Can read release Secrets or ConfigMaps. | Can read release history by design. Kubernetes RBAC is the confidentiality boundary. |
| **Release-namespace writer** | Can create or modify release records. | Treated as controlling that release's stored state. Parsing safety remains in scope. |
| **SDK tenant** | Supplies charts, values, references, or operation requests to an embedding service. | Untrusted unless the embedder explicitly grants a capability. |
| **Local user with access to the operator's files or process** | Can edit config, cache, keyrings, plugins, chart directories, environment, or kubeconfig. | Operator-equivalent for affected operations. Local account isolation belongs to the OS and deployment environment. |

### 3.3 Assumptions

This model assumes:

- the Helm binary, Go runtime, operating system, and build toolchain are not compromised;
- standard cryptographic primitives are not broken;
- the operator's selected trust roots and verification keyrings express the operator's intended trust policy;
- the selected Kubernetes API server enforces its own authentication, authorization, and admission policy;
- the operator protects local credentials and configuration with OS access controls;
- DNS and network routing may be attacker-influenced, but correctly configured TLS authenticates the intended server; and
- input controlled by a chart, repository, registry, plugin source, namespace writer, or SDK tenant may be deliberately malformed and adversarial.

No vague attacker-strength category, such as "moderate" or "state-level," is used to decide triage. Reports are evaluated against the concrete capabilities and assumptions above.

{{ Q-003: Is a deliberately malicious or compromised Kubernetes API server entirely outside Helm's security boundary, or must every cluster response—not only release records—remain bounded and safe to decode and process? }}

---

## 4. System model

### 4.1 Trust zones

| Zone | Contains |
|---|---|
| **Z1: External content and distribution** | HTTP chart repositories, OCI registries, plugin sources, VCS servers, redirects, authentication services, and untrusted network responses. |
| **Z2: Operator environment** | The Helm CLI or embedding process, chart loader, template engine, caches, configuration, keyrings, signing keys, credential files, kubeconfig, local filesystem, and installed plugins. |
| **Z3: Kubernetes cluster** | Kubernetes API server, admission and RBAC decisions, release storage, resources read through `lookup`, and resources managed by Helm. |

### 4.2 Major components

| Component | Role | Representative code |
|---|---|---|
| CLI and environment | Parses commands, flags, configuration, and environment. | `cmd/helm/`, `pkg/cmd/`, `pkg/cli/` |
| Action layer | Implements install, upgrade, rollback, uninstall, template, lint, and test flows. | `pkg/action/` |
| Chart loader | Loads chart archives and operator-adopted directories. | `pkg/chart/loader/`, `pkg/chart/v2/loader/`, `internal/chart/v3/loader/`, `internal/sympath/` |
| Values and schema | Coalesces values, parses `--set`, and validates `values.schema.json`. | `pkg/chart/common/`, `pkg/strvals/` |
| Template engine | Executes Go templates, Sprig functions, Helm functions, `tpl`, `include`, `.Files`, and `lookup`. | `pkg/engine/` |
| Repository and downloader | Loads indexes, resolves chart URLs, downloads charts and provenance, and maintains caches. | `pkg/repo/v1/`, `pkg/downloader/`, `pkg/getter/` |
| Dependency manager | Resolves chart-declared dependencies and writes `Chart.lock`. | `pkg/downloader/`, `internal/resolver/` |
| OCI registry client | Pulls and pushes artifacts and handles registry authentication. | `pkg/registry/`, `pkg/getter/ocigetter.go` |
| Provenance | Signs and verifies chart and plugin artifacts. | `pkg/provenance/`, `internal/plugin/verify.go` |
| Plugin system | Acquires, verifies, installs, discovers, and executes subprocess and Wasm plugins. | `internal/plugin/`, `pkg/cmd/load_plugins.go`, `pkg/postrenderer/` |
| Kubernetes client | Reads and applies resources, checks ownership, waits, executes hooks, and runs tests. | `pkg/kube/`, `pkg/action/validate.go`, `pkg/action/hooks.go` |
| Release storage | Stores and retrieves release history through Secrets, ConfigMaps, memory, or SQL drivers. | `pkg/storage/` |

Source paths are informative and may move without changing the security property.

### 4.3 Trust boundaries

| ID | Boundary | Data or capability crossing | Helm obligation |
|---|---|---|---|
| **B1** | Z1 -> Z2: external fetch | Indexes, charts, blobs, provenance, plugin artifacts, redirects, and protocol metadata | Enforce the selected transport policy, bound resource use, validate content identity where promised, and avoid undeclared credential propagation. |
| **B2** | Untrusted content -> Helm parser and renderer | Archives, YAML, JSON, schemas, templates, metadata, values, and release records | Treat content as adversarial data and confine it to the selected capability profile. |
| **B3** | Helm -> local filesystem and cache | Extracted files, rendered output, packages, indexes, charts, lock files, config, cache entries, and plugins | Write only beneath operator-selected roots, preserve content identity, and avoid link or path escape. |
| **B4** | Helm -> Kubernetes apply path | Rendered manifests, hooks, tests, deletes, patches, and release records | Use only the selected cluster identity and operation, honor ownership controls, and rely on Kubernetes for authorization and admission. |
| **B5** | Template -> Kubernetes read path | `lookup` and validation reads | Allow only in command modes that grant live cluster access, under the operator's Kubernetes credentials and RBAC. |
| **B6** | Helm -> plugin or post-renderer | Executable, module, arguments, environment, credentials, and rendered manifests | Reach code execution only through an explicit operator gate; make the resulting authority clear. |
| **B7** | Operator credentials -> external endpoint | Repository credentials, registry credentials, bearer tokens, client certificates, and authentication challenges | Keep credentials within their configured scope unless the operator explicitly disables scoping. |
| **B8** | Kubernetes -> Helm | Resource state, discovery data, `lookup` results, and release records | Treat release records and other attacker-influenced data as bounded input; delegate cluster authorization and stored-record confidentiality/integrity to RBAC as documented. |

```mermaid
flowchart LR
    subgraph Z1["Z1: external content and distribution"]
        REPO["HTTP chart repository"]
        OCI["OCI registry"]
        PSRC["Plugin / VCS source"]
    end

    subgraph Z2["Z2: operator environment"]
        FETCH["Repository, registry, downloader"]
        LOAD["Chart loader and schema"]
        ENGINE["Template engine"]
        CACHE["Cache and filesystem output"]
        CREDS["Credentials, keyrings, kubeconfig"]
        PLUGIN["Installed plugin / post-renderer"]
    end

    subgraph Z3["Z3: Kubernetes cluster"]
        API["Kubernetes API server"]
        REL["Release storage"]
        RES["Managed resources, hooks, tests"]
    end

    REPO -- B1 --> FETCH
    OCI -- B1 --> FETCH
    PSRC -- B1 --> FETCH
    FETCH -- B2 --> LOAD
    FETCH -- B3 --> CACHE
    LOAD -- B2 --> ENGINE
    CREDS -- B7 --> FETCH
    ENGINE -- B4 --> API
    ENGINE -- "B5: lookup" --> API
    API --> RES
    API --> REL
    REL -- B8 --> LOAD
    ENGINE -- B6 --> PLUGIN
    PLUGIN -. "trusted code after explicit gate" .-> API
```

---

## 5. Operator-granted capabilities

A Helm command or SDK operation grants a set of capabilities. Untrusted content may supply data used within a capability only where that delegation is documented.

### 5.1 Capability types

| Capability | Meaning |
|---|---|
| **CAP-LOCAL-READ** | Read a chart, values file, keyring, signing key, kubeconfig, or other local path explicitly supplied or configured by the operator. |
| **CAP-LOCAL-WRITE** | Write to an operator-selected destination, cache, configuration location, plugin directory, or output directory. |
| **CAP-FETCH** | Contact an endpoint directly selected by an operator-supplied URL, repository configuration, chart reference, or registry reference. |
| **CAP-DELEGATED-FETCH** | Contact an endpoint supplied by untrusted content in a field whose documented purpose is endpoint delegation, such as a chart URL from `index.yaml` or a dependency repository in `Chart.yaml`. |
| **CAP-DNS** | Allow chart templates to issue DNS lookups through `getHostByName`; granted by `--enable-dns`. |
| **CAP-CLUSTER-READ** | Perform discovery, validation, state reads, or template `lookup` using the selected Kubernetes identity. |
| **CAP-CLUSTER-WRITE** | Create, update, patch, delete, or execute chart-authored Kubernetes resources. |
| **CAP-EXEC** | Execute installed plugins, plugin installation hooks, post-renderers, or documented external helper processes. |
| **CAP-VERIFY** | Require a configured integrity or authenticity check to succeed before content is accepted. |
| **CAP-SIGN** | Read the selected private key and produce a signature for an operator-selected artifact. |

### 5.2 Representative command profiles

This table highlights security-relevant effects. It is not a complete replacement for command documentation.

| Operation | Capabilities normally granted |
|---|---|
| `helm lint` | Read and parse the selected chart and values. No generic chart-selected network access and no live Kubernetes access. |
| `helm template` or client-side dry run | Fetch the chart if the operator supplied a remote reference; parse and render it. No live Kubernetes access by default. |
| `helm template --validate` or server-side dry run | As above, plus CAP-CLUSTER-READ for discovery, validation, and live `lookup`. No manifest apply. |
| `helm install` / `helm upgrade` | Fetch the selected chart when applicable, parse and render it, use CAP-CLUSTER-READ, and use CAP-CLUSTER-WRITE to apply chart output. |
| `helm rollback` / `helm uninstall` / `helm test` | Read release state and use the documented cluster read/write operations for the selected release. |
| `helm repo add` / `helm repo update` | Fetch operator-configured repository endpoints and write repository configuration or cached indexes. |
| `helm pull` | Resolve and fetch the selected chart, including a chart URL delegated by the selected repository index, and write to the selected destination. |
| `helm dependency update` / `helm dependency build` / `helm package --dependency-update` | Read chart dependency declarations and perform CAP-DELEGATED-FETCH to the repositories or registries named by those declarations. |
| `helm package` | Read the operator-adopted chart directory and write a package; optionally CAP-SIGN. |
| `helm push` | Upload the selected artifact to the operator-selected OCI destination. |
| `helm plugin install` | Fetch or read the selected plugin source, verify according to the selected policy, write beneath the plugin root, and cross the plugin code-execution trust gate as documented. |
| Plugin invocation or post-rendering | CAP-EXEC: arbitrary installed code executes with the authority made available to the Helm process. |

### 5.3 Delegation rules

A content-delegated capability is not a general capability. All of the following apply:

1. **The delegation must be part of the documented purpose of the command or API.** A dependency command may use a dependency repository URL. Schema parsing is not a dependency command and therefore may not fetch arbitrary `$ref` targets.
2. **The delegated value is constrained to the documented field and operation.** A repository index may identify a chart download URL; it does not gain filesystem access or permission to execute code.
3. **Network access does not imply credential access.** Credentials remain independently scoped by SP-CRED-001.
4. **A redirect does not expand credential scope.** Redirect following may be part of CAP-FETCH, but credentials remain limited to their configured scope.
5. **Capabilities do not propagate transitively unless documented.** A fetched schema, chart, index, or plugin artifact does not automatically gain the ability to fetch another arbitrary location.
6. **Failure is closed.** If Helm cannot determine whether a requested action stays within the granted capability, the operation must fail rather than silently widening authority.
7. **SDK extensions are operator grants.** A custom URL loader, URN resolver, template function, getter, transport, post-renderer, or plugin runtime supplied by an SDK embedder may widen capabilities. The embedder owns that added authority; Helm must still honor the contract of the extension point.

{{ Q-004: Is the inventory of content-delegated network destinations complete and ratified—repository-index chart URLs, `Chart.yaml` dependency repositories, OCI authentication services, and protocol redirects—and are any other chart-controlled URL fields intended to delegate fetch authority? }}

---

## 6. Assets and security impact

| Asset | Confidentiality | Integrity | Availability | Helm's role |
|---|---:|---:|---:|---|
| Rendered manifests and release intent | Medium | High | Medium | Helm must ensure its resolution, parsing, verification, rendering, caching, and ownership controls behave as documented. Helm does not judge whether chart-authored manifests are safe policy. |
| Operator filesystem and process environment | High | High | Medium | Untrusted chart and repository content must not obtain undeclared access. |
| Kubernetes credentials and service-account identity | High | High | High | Helm must not leak or mis-scope them; Kubernetes decides what they authorize. Installed plugins may receive them by explicit trust decision. |
| Repository and registry credentials | High | High | Medium | Helm is responsible for endpoint scope and protocol use; the OS protects stored credential files. |
| Signing keys and verification keyrings | High | High | Medium | Helm reads them when explicitly requested and must apply verification/signing semantics correctly. |
| Chart, provenance, and cache content identity | Low | High | Medium | Content keyed or accepted by a digest or signature must be bound to the bytes actually used. |
| Helm CLI process | Low | Medium | Medium | Parsing and loading of attacker-influenced data must be bounded. Rendering has an explicit non-guarantee. |
| Long-lived SDK host | High | High | High | The same Helm properties apply, but tenant isolation and render process isolation belong to the embedder. |
| Cluster data exposed through `lookup` | High | Medium | Low | Access is deliberately limited only by the selected command mode and operator's RBAC. |
| Release records | High | High | Medium | Helm stores and parses them; Kubernetes or the selected storage backend protects access. |

Impact and severity are evaluated only after classification under section 15. A hypothetical maximum-impact embedding does not automatically determine severity for every report.

---

## 7. Normative security properties

A violation of a property in this section, in a supported configuration and with meaningful incremental impact, is presumptively a Helm vulnerability.

### SP-CAP-001: Capability confinement

Untrusted input MUST NOT cause Helm to exercise a capability outside the documented profile of the selected command, API, options, and explicit SDK extensions.

A field controlled by untrusted content MAY select a path, URL, resource, or action only where that field is explicitly documented as delegating that choice. Existing implementation behavior is not sufficient by itself to establish an intentional delegation.

### SP-PATH-001: Path and extraction confinement

When Helm writes files derived from untrusted content, every resulting path MUST remain beneath the operator-selected destination root.

This includes chart archives, plugin archives, dependencies, rendered output, cache entries, packages, lock files, and repository data. Helm MUST account for:

- `..` traversal;
- absolute paths;
- Windows drive, UNC, and alternate-separator forms;
- symbolic and hard links;
- path normalization and case behavior on supported platforms;
- duplicate or conflicting archive entries;
- metadata fields interpolated into paths; and
- replacement or race behavior where the implementation promises atomicity.

Archive link entries MUST NOT be followed to escape the destination. The operator-adopted directory exception is described in section 10.

{{ Q-005: Which operating systems and filesystem semantics are included in the path-confinement security contract, especially Windows device/UNC paths, case-insensitive filesystems, symlinks or reparse points, hard links, and time-of-check/time-of-use replacement? }}

### SP-FS-001: Host filesystem read confinement

Chart templates, chart metadata, values, and schemas MUST NOT cause Helm to read an arbitrary host path unless the selected command or API explicitly grants that local read.

Built-in template `.Files` access MUST be limited to files loaded as part of the chart. External JSON Schema references using `file:` MUST be denied. A same-document schema reference is permitted because it does not cross the chart boundary.

A custom resolver or template function supplied by an SDK embedder is an explicit extension of authority and is governed by its documented API contract.

### SP-NET-001: Network capability confinement

Parsing and rendering untrusted chart content MUST NOT create generic network access.

Network requests are permitted only through CAP-FETCH, CAP-DELEGATED-FETCH, CAP-DNS, CAP-CLUSTER-READ, CAP-CLUSTER-WRITE, or CAP-EXEC as selected by the operator.

In particular:

- `values.schema.json` references using `http:`, `https:`, or `file:` MUST fail closed;
- same-document JSON Schema references remain permitted;
- the CLI default URN resolver MUST fail closed, while an embedder-provided URN resolver is an explicit SDK capability grant;
- template DNS access MUST remain disabled unless the operator enables it;
- template `lookup` MAY access only the selected Kubernetes cluster and only in command modes that grant live cluster access; and
- chart dependency repositories, repository-index chart URLs, and protocol redirects MAY be contacted only within the command-specific delegated fetch described in section 5.

{{ Q-006: What is Helm's intended security contract for JSON Schema references? Should `http:`, `https:`, and arbitrary `file:` references be prohibited, treated as chart-delegated fetches, or enabled only through explicit opt-in or an allowlist; should chart-packaged relative references be treated separately; and, if remote references are permitted, how are size, redirects, credentials, mutable content, and provenance handled? How should that decision change the classification or revision of GHSA-93vf-7wpc-3qjq? }}

### SP-ENV-001: Process-state confinement

Built-in chart template functions MUST NOT expose arbitrary process environment variables, command-line state, local credentials, or other host process state to chart content.

Functions such as Sprig `env` and `expandenv` MUST remain unavailable in Helm's built-in template function map. An SDK embedder that registers a custom function exposing host state explicitly assumes responsibility for that added capability.

### SP-CRED-001: Credential scope

A credential MUST be sent only within the scope configured or explicitly selected by the operator.

For HTTP repository authentication, this requirement covers basic or bearer authorization, client certificates, and any other secret authentication material configured for the repository. The default scope is the configured origin: scheme, hostname, and effective port. Helm MUST NOT forward or present that material to a different origin, redirect target, subdomain, port, or scheme solely because a server instructed it to redirect.

For OCI credentials, Helm MUST scope ad-hoc credentials to the registry host selected by the operator and use per-host credential-store entries for other registries. Authentication services used as part of the selected registry protocol MAY receive only the material and scope required by that protocol.

The operator MAY explicitly disable host scoping for ad-hoc username/password credentials with an option documented for that purpose, such as `--pass-credentials-all` or its deprecated compatibility alias. This opt-in MUST be clear that untrusted dependency declarations or other delegated destinations may then receive those credentials. It does not implicitly authorize a repository client certificate to be presented to unrelated redirect targets.

Installed subprocess plugins, getter plugins, and post-renderers may receive environment variables or credentials as documented under CAP-EXEC. That is a separate explicit trust decision and does not weaken default network credential scoping.

{{ Q-007: Is the default repository credential boundary the exact origin—scheme, hostname, and effective port—or another scope? How should redirects to CDNs or object stores, HTTPS-to-HTTP redirects, subdomains, client certificates, cookies, bearer tokens, and OCI token-service realms behave, and which credential types may an option such as `--pass-credentials-all` widen? }}

### SP-TRANSPORT-001: Transport policy fidelity

Helm MUST apply the transport policy selected by the operator and MUST NOT silently weaken it.

When HTTPS or normal OCI TLS is selected, certificate validation MUST be enabled by default. Plain HTTP, custom certificate authorities, client certificates, and disabled certificate verification are explicit operator choices. Redirect handling MUST NOT silently turn an authenticated secure request into a credential-bearing request outside SP-CRED-001.

### SP-VERIFY-001: Verification must bind the bytes used and fail according to the selected mode

When the operator selects a mode that claims verification is required, Helm MUST:

- perform the requested verification;
- treat missing verification material as failure;
- reject malformed, invalid, or mismatched verification data;
- bind the verification result to the exact bytes subsequently rendered, installed, cached as verified, or otherwise used; and
- fail closed on ambiguity or time-of-check/time-of-use substitution.

A best-effort SDK mode such as `VerifyIfPossible` does not provide the same guarantee, but MUST NOT report content as verified when verification failed or did not occur. A deferred-verification mode MUST clearly preserve the distinction between fetched verification material and successful verification.

Chart provenance may remain opt-in. Once required, it may not fail open.

{{ Q-008: Should chart provenance remain opt-in for install, upgrade, pull, template, and dependency operations, and should plugin verification remain default-on for every remotely acquired plugin format? How should unverifiable VCS sources and local-directory plugin installs behave? }}

### SP-CACHE-001: Cache identity and isolation

Content-addressed cache entries MUST be keyed by the digest of the bytes actually stored, not solely by an untrusted party's digest claim.

When an index, manifest, or other resolver supplies an expected digest, Helm MUST compute the digest of newly downloaded content and reject a mismatch before inserting or associating the content with that cache key. An untrusted repository MUST NOT be able to place its bytes under another artifact's digest and thereby affect a later operation.

A cache hit MAY rely on the invariant that content was validated before insertion. Cache implementations and low-level SDK methods that delegate key validation to the caller MUST document that precondition explicitly.

An index digest provides content binding for resolution and cache correctness; because the index itself is normally unsigned, the digest alone does not authenticate the publisher.

{{ Q-009: May high-level Helm trust existing content-cache entries without rehashing them, including entries created before digest validation was added, or must cache reads, upgrades, or migrations verify the key-to-bytes invariant? }}

### SP-RES-001: Attacker-influenced loading and parsing must be bounded

High-level Helm operations that load, buffer, decompress, decode, parse, recursively traverse, or count attacker-influenced input MUST apply finite resource bounds.

This includes, where applicable:

- HTTP response bodies;
- repository indexes and index entry counts;
- chart and plugin archive bytes;
- aggregate decompressed bytes across nested subcharts;
- archive entry counts;
- chart dependency depth;
- YAML, JSON, TOML, schema, provenance, and release-record decoding;
- values coalescing and `--set` parsing; and
- attacker-controlled recursion or collection growth inside Helm-owned parsers and helpers.

A bound MUST apply at the point the resource is consumed and MUST cover nested or aggregate work where resetting a per-object bound would make total work unbounded.

Defaults MAY be deliberately large and MAY be tunable. A bounded operation is not a vulnerability merely because a deployment with less memory can still exhaust its configured resources. A low-level SDK API MAY require the caller to supply a budget only when that requirement is explicit in its public contract.

Template-authored computation and output are governed by the accepted rendering risk in section 9, but a Helm-owned parser or native helper does not become exempt merely because a template invoked it.

{{ Q-010: What is a sufficient finite resource bound: a maximum input-byte, count, and depth budget; an algorithmic-complexity requirement; a wall-clock limit; or some combination? Should Helm expose one composable per-operation SDK budget instead of independent package-level variables? }}

### SP-DATA-001: Untrusted metadata remains data

Untrusted fields from charts, indexes, plugin manifests, provenance files, registries, release records, and Kubernetes objects MUST NOT become executable code, command syntax, filesystem structure, YAML or JSON structure, terminal control, or another trusted identifier without appropriate validation or encoding.

Duplicate, conflicting, or shadowing entries MUST be rejected or resolved by a documented deterministic rule that does not let one principal silently replace another principal's meaning.

Plugin names and commands MUST NOT shadow built-in Helm commands unless such extension behavior is explicitly designed and documented.

{{ Q-011: Which outputs are security-sensitive for control-character and structured-output handling—interactive terminals, logs, error messages, JSON/YAML output, plugin metadata, or all of them—and when must machine-readable output preserve original bytes rather than sanitize them? }}

### SP-OWN-001: Resource ownership controls are security-relevant

When a Helm operation promises to avoid adopting, modifying, or deleting a Kubernetes resource not owned by the selected release, Helm MUST enforce that ownership check.

A chart MUST NOT bypass the check merely by choosing the same resource name or metadata. Operator options such as `--take-ownership`, `--force-conflicts`, or `--force-replace` MAY explicitly relax the relevant protections. The effect of such an option must be documented and scoped to the selected operation.

This property is an additional Helm safety and integrity control. It does not replace Kubernetes RBAC: an operator with direct permission may modify the same resource using other tools.

{{ Q-012: Which ownership guarantees are intended to be security boundaries for install, upgrade, rollback, uninstall, hooks, CRDs, and server-side apply? In particular, must uninstall re-check current ownership before deleting resources recorded in release state, and exactly which override options waive each check? }}

### SP-KUBE-001: Kubernetes authority and mode fidelity

Helm MUST use only the Kubernetes identity, context, impersonation settings, namespace, and API endpoint selected by the operator or SDK host. Helm MUST NOT create authority beyond what the API server grants.

Command mode determines whether live cluster access is permitted:

- client-only rendering and linting MUST NOT perform live `lookup` or apply manifests;
- modes documented as performing validation or server-side dry run MAY perform cluster reads;
- install, upgrade, rollback, uninstall, hooks, and tests MAY perform the documented cluster writes; and
- rendered chart output MAY request any Kubernetes resource that the operator is authorized to submit, subject to SP-OWN-001 and cluster policy.

Helm does not promise to determine whether chart-authored manifests are safe, least-privileged, or desirable.

{{ Q-013: Does selecting a live install, upgrade, server-side dry-run, or validation mode implicitly authorize chart templates to use `lookup` against every object allowed by the operator's RBAC, or should `lookup` require an explicit opt-in, support an opt-out, or permit resource and namespace restrictions? }}

### SP-PLUGIN-001: Plugin acquisition and code-execution gate

Before plugin code is trusted or executed, Helm MUST safely resolve, fetch, verify according to the selected mode, unpack, name, and install it beneath the plugin root. A plugin MUST NOT escape that root or shadow a built-in command through malformed metadata.

{{ Q-014: At what exact point does `helm plugin install` cross CAP-EXEC? Must verification complete before any plugin-supplied hook, executable, Wasm module, or source-specific helper can run, and which source types may be installed only after an explicit verification bypass? }}

Installing or invoking a plugin, getter plugin, or post-renderer is an explicit transition to CAP-EXEC. After that transition, Helm treats the installed plugin as arbitrary code with the privileges and data made available to it.

This draft currently treats Wasm filesystem, network, environment, memory, and timeout restrictions as defense-in-depth controls rather than a normative security boundary. Existing Helm user documentation, however, describes the Wasm runtime as a secure sandbox, so the model and documentation must be reconciled before ratification.

{{ Q-015: Are Wasm runtime restrictions intended to be a user-facing security boundary? If the sandbox promise remains, should an escape be classified as a vulnerability rather than hardening, and what exact filesystem, network, environment, host-function, memory, timeout, and inter-plugin isolation properties are guaranteed? }}

### SP-STATE-001: Release-record processing

Release records read from Kubernetes or another storage driver MUST be treated as attacker-influenced input for decoding and resource-bounding purposes.

Confidentiality and integrity of stored release records are delegated to the selected storage backend and Kubernetes RBAC as described in section 11. A principal that can write a release record is treated as controlling that release's stored state; this does not permit the record to escape parsing bounds or obtain host capabilities.

{{ Q-016: Is write access to a release record intentionally equivalent to authority over every future upgrade, rollback, and uninstall action that a more-privileged operator may perform, or should release records be integrity-protected or revalidated to prevent a lower-privileged storage writer from using Helm as a confused deputy? }}

### SP-SDK-001: SDK parity and explicit extension authority

Documented SDK operations MUST satisfy the same applicable security properties as the CLI.

The SDK does not provide tenant isolation, process isolation, per-tenant credential selection, or hard rendering limits automatically. An embedder is responsible for those deployment controls. Custom template functions, resolvers, getters, transports, cache implementations, action configuration, and post-renderers are part of the operator's trusted extension surface.

---

## 8. Threat register and treatment

The register is representative rather than exhaustive. It records the expected treatment and the evidence that should accompany the implementation.

| ID | Threat or abuse case | Response | Governing property / accepted risk | Required control and evidence |
|---|---|---|---|---|
| **T-PATH-001** | A chart or plugin archive uses traversal, absolute paths, links, or metadata-derived paths to escape its destination. | Mitigate | SP-PATH-001 | Cross-platform path tests, link tests, duplicate-entry tests, and archive-loader fuzzing. |
| **T-FS-001** | A chart schema or template reads an arbitrary local file. | Eliminate by default | SP-FS-001, SP-NET-001 | Deny external `file:` schema references; keep built-in template file access chart-local; test custom SDK extension boundaries. |
| **T-NET-001** | Parsing or rendering a chart causes a hidden HTTP request to a chart-selected URL. | Eliminate except documented delegation | SP-CAP-001, SP-NET-001 | Tests for schema loaders and template functions; review every new URL-bearing chart field for capability semantics. |
| **T-DEP-001** | A chart dependency declaration causes Helm to contact an attacker-controlled repository or registry. | Accept documented delegation; mitigate credentials | CAP-DELEGATED-FETCH, SP-CRED-001, SP-RES-001 | Command documentation, per-host credentials, response bounds, and tests showing unrelated credentials are not sent. |
| **T-CRED-001** | HTTP authorization or a client certificate follows a redirect to a different scheme, host, subdomain, or port. | Mitigate | SP-CRED-001 | Exact-origin redirect tests covering basic authorization, client certificates, scheme, hostname, effective port, subdomains, and multi-hop redirects. |
| **T-CRED-002** | Ad-hoc OCI credentials are offered to every registry named by chart dependencies. | Mitigate by default; explicit compatibility opt-in | SP-CRED-001 | Host-scoped registry credential APIs and tests; clear warning and documentation for all-host options. |
| **T-VERIFY-001** | Required provenance or signature verification accepts missing, malformed, mismatched, or substituted content. | Mitigate | SP-VERIFY-001 | Negative tests for missing provenance, malformed data, wrong keys, byte substitution, cache interaction, and every required-verification command. |
| **T-CACHE-001** | An untrusted repository claims another chart's digest and poisons a shared content-cache slot. | Mitigate | SP-CACHE-001 | Rehash before insertion, fail on digest mismatch, and test cross-repository cache isolation. |
| **T-RES-001** | A response, index, archive, nested subchart, schema, or release record consumes unbounded memory or process time in Helm-owned loading or parsing. | Mitigate | SP-RES-001 | Aggregate byte/count/depth budgets, boundary tests, fuzzing, and tests that nested work is charged to one budget. |
| **T-RENDER-001** | Template-authored recursion, iteration, or output exhausts CPU, memory, or stack. | Accept with deployment guidance | AR-RENDER-001 in section 9 | Clear non-guarantee; process/container isolation guidance for SDK and CI users; hardening guards may still be added. |
| **T-RENDER-002** | A template triggers memory corruption, arbitrary code execution, host file/network access, or an unbounded Helm-owned parser. | Mitigate | SP-CAP-001, SP-FS-001, SP-NET-001, SP-RES-001 | Treat as a property violation; native-function tests and fuzzing. |
| **T-DATA-001** | Metadata injects terminal control characters, command arguments, YAML structure, or trusted names. | Mitigate | SP-DATA-001 | Context-specific validation/encoding tests and duplicate/shadowing tests. |
| **T-LOOKUP-001** | A chart uses `lookup` to read Secrets available to the operator and places them in rendered or deployed output. | Accept documented behavior | AR-LOOKUP-001 | Mode documentation, least-privilege guidance, and tests that client-only modes do not access the cluster. |
| **T-OWN-001** | A chart silently overwrites or deletes a resource owned by another release without an operator override. | Mitigate | SP-OWN-001 | Ownership tests across install, upgrade, rollback, and uninstall; explicit override tests. |
| **T-PLUGIN-001** | A plugin archive escapes its directory, required verification fails open, or plugin metadata shadows a built-in command. | Mitigate | SP-PATH-001, SP-VERIFY-001, SP-PLUGIN-001 | Installation and discovery tests plus archive fuzzing. |
| **T-PLUGIN-002** | An installed plugin exfiltrates environment variables or Kubernetes credentials. | Accept explicit code trust | AR-PLUGIN-001 | Prominent documentation of plugin authority; verification protects identity, not behavior. |
| **T-PLUGIN-003** | A Wasm plugin escapes a runtime restriction. | Hardening under the current model | SP-PLUGIN-001 | Do not market the runtime as a security sandbox; revisit and add normative isolation properties before changing classification. |
| **T-STATE-001** | A crafted release record crashes or exhausts a process that lists, upgrades, or rolls back releases. | Mitigate | SP-STATE-001, SP-RES-001 | Bounded decoding tests and fuzzing for every storage driver input path. |
| **T-STATE-002** | A namespace writer changes a release record and influences a later rollback or upgrade. | Accept delegated integrity boundary | AR-STATE-001 | RBAC guidance; do not represent encoding as integrity protection. |
| **T-TRANSPORT-001** | A network attacker modifies plaintext traffic or traffic for which TLS verification was disabled. | Accept explicit operator choice | AR-TRANSPORT-001 | Secure defaults, explicit trust-widening options, warnings/documentation, and no silent downgrade. |
| **T-INDEX-001** | An unsigned repository index points a chart name to malicious content or a different origin. | Accept unless stronger verification selected | AR-INDEX-001, SP-CACHE-001, SP-VERIFY-001 | Digest binding, optional provenance verification, credential scoping, and documentation that index digests do not authenticate publishers. |
| **T-SDK-001** | One tenant's chart affects another tenant because the SDK host shares credentials, process resources, cache, or release data. | Delegate deployment isolation to embedder; retain Helm properties | SP-SDK-001, AR-RENDER-001 | Embedder guidance, per-tenant credentials/state, isolated rendering, and explicit low-level API contracts. |
| **T-DEPIMPL-001** | A dependency implementation causes Helm to violate a security property. | Mitigate in Helm product; coordinate upstream | Section 2.5 | Regression tests at Helm's boundary and dependency update or upstream fix. |

---

## 9. Resource consumption

### 9.1 Loading and parsing are bounded

SP-RES-001 applies to attacker-influenced work performed by Helm-owned loaders, decoders, parsers, traversals, and network buffering.

The test is whether the operation has a meaningful finite bound, not whether every deployment is guaranteed to have enough memory for that bound.

- An unbounded path is a defect even without a proof of concept that exhausts a particular machine.
- A finite but deliberately large default is not a defect merely because it exceeds a particular container's memory limit.
- Aggregate work matters. A limit that resets for every nested chart, archive, schema, or object is insufficient when an attacker can create an unbounded number or depth of nested objects.
- Streaming or eliminating work is preferable where practical; otherwise an exported, composable budget is preferable to unrelated global variables.

Informative examples of Helm v4 limits at the time of this model include:

| Resource | Default or control |
|---|---|
| Aggregate decompressed chart bytes, including subcharts | 300 MiB |
| Chart dependency nesting depth | 30 |
| Tar entries across the chart tree | 50,000 |
| Default HTTP response body in high-level getter providers | 1 GiB |
| Repository index download | 100 MiB |
| Entries in one repository index | 100,000 |
| `strvals` maximum list index | 65,536 |
| `strvals` maximum nested name level | 30 |

These values are implementation details and may change without weakening SP-RES-001. Low-level SDK constructors may require an explicit budget where their public contract says so.

### 9.2 AR-RENDER-001: Template rendering is not resource-bounded

Helm does not guarantee that rendering an untrusted chart terminates or completes within a particular CPU, memory, stack, output-size, or wall-clock budget.

The template language and Helm's built-in functions permit unbounded recursion, iteration, computation, and output construction. Whether this combination is formally described as Turing-complete is not necessary to the security decision.

Rendering currently occurs inside the Helm or SDK-host process. The Go runtime may schedule and preempt goroutines, but a Helm caller has no supported mechanism to forcibly terminate one arbitrary render and reliably reclaim all of its CPU, memory, and stack resources without terminating the containing process. Template evaluation also does not uniformly observe caller cancellation.

Therefore:

- excessive CPU, memory, output, recursion, or stack use caused solely by template-authored computation is an **accepted rendering risk**, not a violation of SP-RES-001;
- this includes a process-level fatal crash caused solely by the depth or amount of template-authored computation, where no other security property is crossed;
- guards on recursion, output, or helper functions are defense in depth and may be improved through normal public hardening work;
- memory corruption, arbitrary code execution, undeclared host access, or a bug in a Helm-owned parser/native helper remains in scope; and
- a future out-of-process or securely sandboxed rendering architecture may justify changing this accepted risk.

{{ Q-017: Should template-authored resource exhaustion—including an unrecoverable Go stack overflow or another process-fatal runtime failure—remain an accepted risk for both the CLI and documented SDK uses, or are uncatchable whole-process failures vulnerabilities even when ordinary nontermination is not? }}

Ordinary templated manifests are not applied until rendering succeeds. On install, however, CRDs from the chart's `crds/` directory may be installed before ordinary templates are rendered, and a live rendering mode may already have performed cluster reads through `lookup`.

{{ Q-018: Should CRD creation that remains after ordinary template rendering fails be an accepted and documented side effect, or should Helm pre-render or otherwise preflight before making that cluster change? How should a malicious chart that deliberately combines a CRD side effect with a rendering failure be classified? }}

**User guidance:**

| User | Guidance |
|---|---|
| Interactive CLI operator | Treat a chart that hangs or exhausts resources as defective or hostile. Interrupt the command and do not install it. |
| CI pipeline | Run Helm with job-level CPU, memory, process, and wall-clock limits, as for any build step that evaluates third-party programs. |
| SDK embedder accepting untrusted charts | Render in a separate process or container with OS-enforced CPU and memory limits and a killable wall-clock timeout. Do not render one tenant's chart inside a process that serves unrelated tenants. Context deadlines and `GOMEMLIMIT` alone are not a hard isolation boundary. |

---

## 10. Local chart content: archives and directories

The relevant question is not merely whether a chart is local. It is who selected the directory contents and whether Helm is crossing from untrusted bytes into the operator's filesystem.

| Input form | Treatment | Consequence |
|---|---|---|
| Chart archive (`.tgz`) from a repository, registry, SDK tenant, or local file | Untrusted content | SP-PATH-001, SP-RES-001, and the other content properties apply. Archive links are not followed. |
| Directory authored or adopted by the operator, including a working tree or checkout | Operator-supplied local input | Helm may follow ordinary filesystem semantics, including symlinks in the adopted directory. A symlink to another readable file is equivalent to the operator selecting that file. |
| Directory produced by Helm from untrusted downloaded content | Untrusted content written by Helm | The content does not become trusted merely because it is now on disk. Path and link confinement continue to apply. |
| Directory supplied by an untrusted SDK tenant to a service | Tenant-controlled unless the service explicitly adopts it | The embedder must not treat the tenant as the operator merely because the input is represented as a directory. |

Helm cannot determine whether a local working tree was written by the operator, cloned from a stranger, or modified by another local process. When a CLI operator points Helm at a directory as their working tree, the operator adopts that directory and must review it as they would other source code before building or packaging it.

This exception does not allow untrusted archive extraction, downloaded content, or tenant content to create a directory and then rely on local-directory semantics to escape the original boundary.

{{ Q-019: Does selecting a local chart directory explicitly authorize Helm to follow symlinks outside that directory for every relevant CLI command and SDK path, including package, lint, template, and dependency operations, or should some operations remain root-confined? }}

---

## 11. Kubernetes and release-state behavior

### 11.1 `lookup` is an explicit cluster-read capability

`lookup` gives template code a Kubernetes client under the operator's selected identity. In a live mode, chart code may read any object that identity can read, including Secrets in other namespaces. Helm adds no object allowlist or per-chart prompt.

Current Helm v4 behavior is:

| Invocation | `lookup` behavior |
|---|---|
| `helm install` / `helm upgrade` | Live cluster reads. |
| Server-side dry run and `helm template --validate` | Live cluster reads. |
| `helm template` default, client-side dry run | Empty result; no live cluster read. |
| `helm lint` | Empty result; no live cluster read. |

A chart can place data obtained through `lookup` into rendered output, resource names, annotations, image references, or a workload it deploys. This behavior is accepted under CAP-CLUSTER-READ and Kubernetes RBAC.

Operators should:

- use credentials scoped to what the chart needs;
- remember that server-side validation and live `lookup` are not safe offline inspection modes;
- protect rendered output and pipeline logs; and
- enforce workload, image, and resource policy with admission controls or a pre-apply policy step.

### 11.2 Manifest application and ownership

A chart may render any Kubernetes object. If the selected identity is authorized, Kubernetes may accept privileged Pods, cluster-wide RBAC, admission webhooks, Jobs, hooks, or CRDs. Helm does not audit chart output for dangerous policy.

Helm does, however, promise the ownership behavior in SP-OWN-001. A resource that exists and is not owned by the selected release must not be silently adopted, modified, or deleted unless the operator selects an override whose purpose is to relax that protection.

Server-side apply field ownership and options such as `--force-conflicts` or `--force-replace` are separate operator choices. They do not implicitly grant `--take-ownership` semantics beyond what is documented.

### 11.3 Hooks and tests

Chart hooks and `helm test` create chart-authored resources, commonly Pods and Jobs. They run inside the cluster with the service account and other permissions described by the chart and allowed by cluster policy. Their runtime behavior is chart behavior, not Helm plugin behavior.

### 11.4 CRDs

CRDs in a chart's `crds/` directory are installed before other resources if they do not already exist. Helm does not normally upgrade or remove those CRDs. Because CRDs are cluster-scoped and affect all namespaces, cluster operators must govern their installation through RBAC, review, and admission policy.

### 11.5 AR-STATE-001: Release-record access is delegated to the storage boundary

Release records contain rendered manifests, values, metadata, and prior revisions. In the default Kubernetes storage drivers they are encoded and stored in Secrets or ConfigMaps. Encoding is not encryption.

- A principal that can read the release storage object can read the release history, including values that may contain secrets.
- A principal that can write the release storage object is treated as controlling that release's stored state and may influence later history, rollback, upgrade, or uninstall behavior.
- Kubernetes RBAC or the selected storage backend is the confidentiality and integrity boundary.
- SP-STATE-001 and SP-RES-001 still apply to decoding. Write access to a record does not authorize a parser escape, unbounded allocation, or host capability.

---

## 12. Plugins, post-renderers, and external code

### 12.1 The acquisition gate

Before installation, a plugin source and archive are untrusted. Helm is responsible for:

- resolving the source safely;
- applying the selected transport and credential policy;
- enforcing resource and extraction bounds;
- performing required verification and failing closed;
- installing only beneath the plugin root;
- validating plugin names, commands, and metadata; and
- preventing a plugin from shadowing a built-in Helm command through malformed or conflicting metadata.

A defect before the code-execution gate, such as path escape or verification bypass, is in scope.

### 12.2 AR-PLUGIN-001: Installed plugins are trusted code

Installing or invoking a plugin is an explicit decision to run third-party code with the authority Helm makes available to it. Depending on plugin type and runtime, that may include:

- the Helm process environment;
- kubeconfig paths or Kubernetes tokens;
- repository credentials supplied to a getter plugin;
- rendered manifests supplied to a post-renderer;
- local filesystem access; and
- network access.

A malicious installed plugin that uses those documented capabilities is not crossing a Helm security boundary. Verification can establish the identity or integrity of plugin bytes; it does not establish that the plugin is safe.

### 12.3 Wasm plugins

The current Wasm runtime may restrict filesystem or network access according to plugin configuration. Helm nevertheless does not currently promise that these restrictions isolate the operator from a malicious installed plugin.

Pending resolution of Q-015, this draft classifies a Wasm runtime escape as hardening unless it also violates another independent property, such as acquisition verification or path confinement. This classification must not be used as the final basis for triage while the documentation and security contract disagree. A ratified sandbox boundary must define:

- protected assets;
- allowed host functions and environment variables;
- filesystem and network capability semantics;
- isolation and escape properties;
- denial-of-service expectations; and
- test and review evidence.

### 12.4 Post-renderers

A post-renderer can modify the complete rendered manifest stream before application. Selecting a post-renderer grants CAP-EXEC and authorizes it to change those manifests. Helm must pass and receive the stream safely, but it does not protect the operator from the behavior of the chosen post-renderer.

---

## 13. Known accepted risks and non-guarantees

These decisions are part of the security model. A report matching one of them may still motivate hardening or a feature proposal, but is not a vulnerability unless another normative property is violated.

| ID | Accepted risk or non-guarantee | Detail |
|---|---|---|
| **AR-VERIFY-001** | Chart provenance is opt-in | A missing chart signature is not an error unless the operator or SDK mode requires verification. Plugin installation may use a different default because plugins are executable code. |
| **AR-INDEX-001** | Repository indexes are normally unsigned | An index can select chart URLs and advertise digests. The digest binds resolution/cache content but does not authenticate the publisher without a stronger verification mechanism. |
| **AR-TRANSPORT-001** | The operator may choose insecure transport | Plain HTTP, plain OCI, custom roots, or disabled TLS verification are explicit operator choices. Helm must not select them silently. |
| **AR-FRESHNESS-001** | Repository-index freshness is not guaranteed | A cached index may be stale. Helm does not guarantee a maximum index age. |
| **AR-CREDS-ATREST-001** | Local credential confidentiality is delegated to the OS and credential helper | Helm does not encrypt every local configuration file or defend against another user who can read the operator's files. |
| **AR-LOOKUP-001** | Live `lookup` is limited only by Kubernetes RBAC | In live modes, a chart can read whatever the selected identity can read. |
| **AR-RENDER-001** | Template rendering is not CPU, memory, stack, output, or time bounded | See section 9.2. |
| **AR-PLUGIN-001** | Installed plugins and post-renderers are trusted arbitrary code | See section 12. |
| **AR-STATE-001** | Release-record confidentiality and integrity are delegated to the storage backend and RBAC | See section 11.5. |
| **AR-CRD-001** | Helm does not normally upgrade or delete chart CRDs | Cluster operators must govern CRDs. |
| **AR-DNS-001** | Template DNS is available after explicit opt-in | `--enable-dns` permits chart templates to issue DNS queries from the Helm process's network position. |
| **AR-REPO-POLICY-001** | Helm provides no central repository allow/deny policy | An administrator must enforce source policy in wrappers, CI, network policy, or organizational controls. |
| **AR-AUDIT-001** | Helm does not provide a complete durable audit log | External systems must record who invoked Helm, source identity, resolved dependencies, digests, and cluster changes when required. |
| **AR-CLUSTER-001** | A selected Kubernetes API server is trusted to implement its protocol and policy | A malicious cluster can lie about state. Release records remain bounded inputs, but Helm does not defend the operator from a deliberately malicious selected cluster. |
| **AR-MANIFEST-001** | Helm does not judge whether chart-authored manifests are safe | Use review, policy engines, and admission control. |

"By design" or "accepted" means the behavior was explicitly considered and documented. The fact that code has behaved a certain way historically is not, by itself, evidence of an accepted risk.

{{ Q-020: If chart verification remains optional, should any command, source type, organizational mode, or future major release make verification default-on, and how would Helm preserve compatibility for the large unsigned-chart ecosystem? }}

{{ Q-021: Should Helm continue to treat repository indexes as unauthenticated metadata, or adopt signed indexes, Sigstore or OCI signatures, transparency, or another publisher-authentication mechanism? If stronger verification is added, what exactly is covered: the index, chart bytes, dependencies, and resolved download URLs? }}

---

## 14. CLI and SDK deployment profiles

The CLI and SDK share code but not necessarily blast radius.

| Profile | Typical lifetime | Typical authority | Failure scope |
|---|---|---|---|
| Interactive CLI | One command | One user's local and Kubernetes credentials | The command and its selected target. |
| CI job | Minutes | Job-scoped repository, registry, and cluster credentials | The job, runner workspace, and selected targets. |
| Long-lived single-tenant SDK host | Hours or days | Service identity for one tenant or environment | The service and that tenant. |
| Long-lived multi-tenant SDK host | Days or longer | Potentially broad shared identity and shared process/cache | Multiple tenants unless the embedder isolates them. |

### 14.1 Classification is separate from severity

A behavior first qualifies as a vulnerability, accepted risk, hardening issue, or another class under section 15. Severity is then assessed against supported deployment profiles that are actually affected.

Maintainers should record both CLI and relevant SDK impact rather than automatically choosing the most severe hypothetical embedding. A multi-tenant deployment may increase severity when it uses a supported API as documented. Severity should not assume an unsupported design that ignores explicit caller preconditions or grants every tenant cluster-admin credentials.

{{ Q-022: Is a long-lived multi-tenant SDK host a supported Helm deployment profile for vulnerability severity and compatibility purposes, or merely a possible embedding? Which tenant-isolation guarantees, if any, does Helm undertake for documented high-level APIs? }}

### 14.2 Embedder responsibilities

An SDK embedder accepting untrusted tenants should:

- use per-tenant or least-privilege Kubernetes identities;
- isolate untrusted rendering in a killable, resource-constrained process or container;
- avoid registering template functions or schema resolvers that expose host state unless intentionally granting that capability;
- scope repository and registry credentials per tenant and host;
- partition or validate caches where tenants should not share trust;
- protect and partition release storage;
- apply explicit budgets to low-level loaders and getters where required by their contract; and
- prevent one tenant from selecting another tenant's output path, keyring, plugin, post-renderer, or cluster configuration.

---

## 15. Vulnerability classification and triage

### 15.1 Central rule

A report is presumptively a Helm vulnerability when all of the following are true:

1. it affects a supported Helm version and supported configuration;
2. an untrusted principal controls the relevant input or interaction;
3. the behavior violates a ratified security property or bypasses an operator-selected security control;
4. the behavior grants meaningful incremental capability or impact beyond the attacker's prerequisites; and
5. the behavior is not an explicitly accepted risk for that configuration.

{{ Q-023: How should "meaningful incremental capability or impact" be applied when an attacker has partial but not equivalent authority—for example, write access to one release Secret but not the Kubernetes permissions later used by Helm? Should the model include an explicit confused-deputy test? }}

### 15.2 Classification taxonomy

| Classification | Meaning |
|---|---|
| **VULNERABILITY** | Supported Helm behavior violates a normative security property or bypasses a security control with meaningful incremental impact. |
| **ACCEPTED BEHAVIOR** | The observed action is an intentional functional capability explicitly granted by the operator, such as applying a privileged manifest the operator is authorized to submit. |
| **ACCEPTED RISK** | The project intentionally does not provide the proposed protection, and the residual risk is documented in section 9 or 13. |
| **HARDENING** | An improvement would reduce risk or improve resilience without correcting a violation of the current security contract. |
| **OUT OF SCOPE** | The behavior belongs entirely to an excluded system or an attacker already has equal or greater capability, and no Helm property is violated. |
| **MODEL GAP** | The current model does not make a defensible decision. Maintainers must decide the security contract and update this document before closing the report on scope grounds. |
| **UNSUPPORTED VERSION** | The affected release is outside its security-support window. The underlying behavior may still be classified for historical or coordination purposes. |

### 15.3 Triage flow

For each report, record the answers in order:

1. **Version and configuration.** Which Helm versions, commands, APIs, options, storage drivers, and deployment profiles are affected?
2. **Principal.** Who controls the triggering input: operator, chart author, repository, registry, plugin source, namespace writer, network attacker, SDK tenant, or another actor?
3. **Prerequisite capability.** What authority must the attacker already possess?
4. **Granted capability.** Which capability profile did the operator select? Did a documented content delegation apply?
5. **Security property or accepted risk.** Which SP or AR identifier governs the behavior?
6. **Incremental impact.** Does exploitation give the attacker a capability or effect not already inherent in the prerequisite?
7. **Dependency role.** If a dependency caused the behavior, does Helm still violate its product-level property?
8. **Model completeness.** If no property or accepted risk decides the case, classify it as MODEL GAP rather than assuming it is out of scope.
9. **Classification.** Choose one taxonomy value and record the rationale.
10. **Severity.** Only for a vulnerability, assess actual affected supported profiles, exploitability, and impact. Record CLI and SDK consequences where materially different.

A MODEL GAP must not be closed as "not a vulnerability" until the maintainers and security team decide whether to add a guarantee, accept the risk, or place the behavior outside scope.

{{ Q-024: Who has authority to resolve a MODEL GAP, what review or quorum is required, and must the resolution be recorded in this file before the report can be closed or discussed publicly? }}

A newly narrowed guarantee should not be used retroactively to dismiss a report against a release whose documented or reasonably implied security contract was stronger.

### 15.4 Special triage rules

- **Explicit options matter.** A bypass without `--take-ownership`, `--pass-credentials-all`, `--enable-dns`, insecure TLS options, or another trust-widening choice may be a vulnerability even though the operator could have disabled the protection explicitly.
- **Parsing and rendering differ.** Helm-owned loading and parsing are governed by SP-RES-001; template-authored computation is governed by AR-RENDER-001.
- **Authentication is not authorization of every capability.** A valid chart or plugin signature does not make arbitrary host access acceptable.
- **Blind impact may still be security impact.** Lack of response-body disclosure does not by itself make an undeclared network or filesystem capability acceptable.
- **A safety control can be security-relevant.** The fact that an operator could perform the same action through `kubectl` does not make a bypass of Helm's promised ownership control acceptable.
- **Current behavior is not self-ratifying.** "The code already does this" is not sufficient evidence of accepted behavior.

CVSS conventions, CWE selection, embargo handling, and disclosure mechanics belong to the Helm security process rather than this model.

---

## 16. Maintenance, review, and assurance

### 16.1 Review triggers

The threat model must be reviewed when a change introduces or materially alters any of the following:

- a chart, repository, registry, plugin, cluster, cache, or release-storage input;
- a URL-bearing or path-bearing field controlled by untrusted content;
- a new template function or a change to `lookup`, `.Files`, `tpl`, or `include`;
- a network protocol, redirect policy, authentication challenge, credential option, or credential store;
- an archive, compression, schema, YAML/JSON/TOML, provenance, or release-record parser;
- resource limits or aggregate-budget semantics;
- content-addressed cache behavior or digest verification;
- provenance, signing, verification, or trust-root behavior;
- plugin installation, runtime, Wasm host function, or post-renderer behavior;
- Kubernetes ownership, server-side apply, hooks, tests, CRDs, or storage behavior;
- an SDK API that changes caller security preconditions; or
- a security report that cannot be decided by the current model.

The model should also be reviewed before each major Helm release and after any security incident that reveals a missing or incorrect assumption.

### 16.2 Change-control rules

A pull request that changes a normative security property or accepted risk must:

- state whether the change widens or narrows Helm's security contract;
- update affected capability profiles, threat entries, scenarios, and user responsibilities;
- add or update tests and evidence;
- identify backward-compatibility and release-note impact;
- receive maintainer review and review from at least one member of the Helm security team; and
- increment the model version.

Unratified proposals may be kept in issues or design documents, but must not appear as ambiguous "proposed" language in normative sections used for triage.

{{ Q-025: What is the formal ratification mechanism for this document—maintainer approval, Helm security-team approval, a HIP, a release-manager decision, or another process—and which unresolved questions are release-blocking? }}

### 16.3 Assurance evidence

For each normative property, maintainers should be able to point to some combination of:

- unit and integration tests, especially negative tests;
- fuzz targets and corpus coverage;
- code paths and public API documentation;
- command documentation and security warnings;
- regression tests for prior advisories;
- external audit findings and their disposition; and
- release tests demonstrating that the same bytes are resolved, verified, cached, rendered, and applied.

The threat register in section 8 describes the minimum style of evidence expected. Evidence may live outside this file, but the mapping should remain discoverable.

### 16.4 Ratification checklist for this draft

Before this draft becomes normative, reviewers should specifically verify:

- HTTP repository authorization is not retained by redirect behavior when redirecting to a subdomain, different scheme, or different port unless username/password credential widening was explicitly selected, and repository client certificates are not presented to unrelated redirect targets;
- OCI ad-hoc credentials are host-scoped by default across all dependency-resolution paths;
- external JSON Schema `http:`, `https:`, and `file:` references fail closed in CLI and high-level SDK operations;
- chart downloads are rehashed before insertion into a content-addressed cache and digest mismatch fails;
- aggregate chart byte, entry-count, and nesting budgets cannot be reset by nested subcharts;
- high-level HTTP, repository-index, archive, and release-record paths apply finite bounds;
- required provenance verification fails when provenance is missing and binds the exact bytes used;
- ownership checks cover create/update/delete paths as documented and overrides are explicit;
- client-only rendering and linting do not perform live `lookup`;
- plugin installation cannot escape the plugin root or shadow built-in commands; and
- user documentation does not describe Wasm restrictions as a security sandbox under this model.

---

## 17. Responsibilities by persona

| Persona | Helm promises | Persona responsibility |
|---|---|---|
| **Application operator** | The normative properties in section 7 for supported CLI behavior. | Choose sources, commands, clusters, credentials, keyrings, plugins, and trust-widening options; use least privilege; review output; protect local configuration. |
| **Chart author or distributor** | Charts are resolved, parsed, rendered, verified when requested, and submitted according to the documented operation. | Package dependencies and schemas predictably; avoid secrets in chart values; document `lookup`, hooks, CRDs, and required capabilities; sign artifacts when providing provenance. |
| **Plugin author** | Safe acquisition and installation before the execution gate; required verification behaves as selected. | Treat every received environment variable, credential, manifest, and filesystem/network capability as sensitive operator authority. |
| **SDK embedder** | Applicable Helm properties and documented low-level API contracts. | Tenant isolation, render process isolation, budgets where required, per-tenant credentials, safe custom functions/resolvers, cache partitioning, and storage policy. |
| **Cluster operator** | Helm does not exceed the selected Kubernetes identity and honors its documented ownership control. | RBAC, admission, API security, release-storage access, CRD policy, workload policy, and audit. |
| **Security reporter** | A repeatable classification against stable property and accepted-risk identifiers. | Describe the attacker, prerequisite, affected profile, capability crossed, incremental impact, and reproducer without public disclosure before coordination. |
| **Helm maintainer/security team** | Consistent triage, explicit model-gap resolution, and versioned security-contract changes. | Keep implementation, tests, command docs, advisories, and this model aligned. |

---

## 18. Related documents and reporting

This model supersedes earlier Helm threat-model conclusions where they conflict with its ratified properties. Earlier documents remain useful historical evidence and sources of unresolved design questions.

- [Helm Security Process and Policy](https://github.com/helm/community/blob/main/SECURITY.md)
- [Cure53 Security Review (HLM-01), 2019](https://github.com/helm/community/blob/main/security-audit/HLM-01-report.pdf)
- [Helm Security Assurance Case v0.1.0, 2020](https://github.com/helm/community/blob/main/security-assurance-case/Helm%20Security%20Assurance%20Case%20v0.1.0.pdf)
- [Trail of Bits Helm Security Assessment, 2020](https://github.com/helm/community/blob/main/security-audit/Helm%20Final%20Report%202020.pdf)
- [Trail of Bits Helm Threat Model, 2020](https://github.com/helm/community/blob/main/security-audit/Helm%20Threat%20Model%202020.pdf)
- [Ada Logics Fuzzing Audit, 2022](https://github.com/helm/community/blob/main/security-audit/FUZZING_AUDIT_2022.pdf)
- [OWASP Threat Modeling Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Threat_Modeling_Cheat_Sheet.html)

Report suspected vulnerabilities privately as described in [SECURITY.md](SECURITY.md). A report classified as HARDENING, ACCEPTED RISK, or OUT OF SCOPE may still be welcome as a public design proposal or pull request after the security team confirms that public handling is appropriate.

---

## Appendix A: Scenario classification

The scenarios are examples, not an exhaustive list. Where the facts differ, apply section 15 rather than relying only on the nearest example.

| ID | Scenario | Classification | Governing reference |
|---|---|---|---|
| **A1** | A chart archive entry escapes the chart root using `../`, an absolute path, a Windows path, or a link. | VULNERABILITY | SP-PATH-001 |
| **A2** | A plugin archive writes outside the plugin directory during installation. | VULNERABILITY | SP-PATH-001, SP-PLUGIN-001 |
| **A3** | `--verify` or another required-verification mode succeeds when provenance is missing or invalid. | VULNERABILITY | SP-VERIFY-001 |
| **A4** | Helm verifies one chart file and then renders or installs different bytes. | VULNERABILITY | SP-VERIFY-001 |
| **A5** | HTTP repository authorization or a client certificate is sent or presented after redirect to a different scheme, subdomain, host, or port without explicit credential widening. | VULNERABILITY | SP-CRED-001 |
| **A6** | Ad-hoc OCI credentials are sent to a dependency registry not selected by the operator, without `--pass-credentials-all` or equivalent explicit opt-in. | VULNERABILITY | SP-CRED-001 |
| **A7** | A chart's `values.schema.json` causes Helm to fetch an `http:` or `https:` `$ref`. | VULNERABILITY | SP-NET-001 |
| **A8** | A chart's `values.schema.json` causes Helm to read a `file:` `$ref`. | VULNERABILITY | SP-FS-001, SP-NET-001 |
| **A9** | A schema uses a same-document `#/...` reference. | ACCEPTED BEHAVIOR | SP-NET-001 |
| **A10** | An SDK embedder installs a custom URN resolver that intentionally performs network requests. | ACCEPTED BEHAVIOR for the extension; resolver defects belong to its contract | SP-SDK-001, section 5.3 |
| **A11** | An index, response, archive, nested subchart tree, schema, or release record has no finite resource bound. | VULNERABILITY | SP-RES-001 |
| **A12** | A bounded 300 MiB chart still exceeds a user's 128 MiB container memory limit. | ACCEPTED RISK / deployment sizing issue, absent another defect | SP-RES-001 |
| **A13** | A nested chart tree resets a per-chart decompression budget and makes aggregate work unbounded. | VULNERABILITY | SP-RES-001 |
| **A14** | An untrusted repository claims another chart's digest and stores attacker bytes under that digest in the shared content cache. | VULNERABILITY | SP-CACHE-001 |
| **A15** | A repository serves chart bytes whose digest does not match the selected index entry and Helm accepts them. | VULNERABILITY | SP-CACHE-001 |
| **A16** | A chart template loops, recurses, grows output, or causes a stack exhaustion solely through template-authored computation. | ACCEPTED RISK; hardening welcome | AR-RENDER-001 |
| **A17** | A template exploits memory corruption or arbitrary code execution in a Helm native helper. | VULNERABILITY | SP-CAP-001 and applicable property |
| **A18** | A template calls a Helm-owned parser whose input path is unbounded. | VULNERABILITY | SP-RES-001 |
| **A19** | A live chart uses `lookup` to read a Secret that the operator can read and places it in rendered output. | ACCEPTED BEHAVIOR / ACCEPTED RISK | AR-LOOKUP-001 |
| **A20** | Default `helm template` or `helm lint` unexpectedly performs a live `lookup`. | VULNERABILITY | SP-KUBE-001 |
| **A21** | A chart deploys a privileged Pod, cluster-wide RBAC, webhook, hook Job, or CRD that the operator is authorized to create. | ACCEPTED BEHAVIOR | AR-MANIFEST-001, SP-KUBE-001 |
| **A22** | A chart overwrites or deletes a resource owned by another release without an explicit ownership override. | VULNERABILITY | SP-OWN-001 |
| **A23** | The operator uses `--take-ownership` and the selected release adopts an existing resource as documented. | ACCEPTED BEHAVIOR | SP-OWN-001 |
| **A24** | An installed subprocess plugin exfiltrates `KUBECONFIG`, tokens, or cloud credentials available in its environment. | ACCEPTED RISK | AR-PLUGIN-001 |
| **A25** | A Wasm plugin escapes a runtime restriction, with no independent acquisition or confinement property violated. | HARDENING under this model | SP-PLUGIN-001, section 12.3 |
| **A26** | A plugin name or command shadows a built-in Helm command before the operator knowingly invokes the plugin. | VULNERABILITY | SP-DATA-001, SP-PLUGIN-001 |
| **A27** | An unsigned chart is installed when verification was not requested. | ACCEPTED RISK | AR-VERIFY-001 |
| **A28** | A network attacker modifies a chart fetched over operator-selected plaintext HTTP. | ACCEPTED RISK | AR-TRANSPORT-001 |
| **A29** | An unsigned index points a selected chart to a different download origin, and Helm fetches it without forwarding unrelated credentials. | ACCEPTED BEHAVIOR within delegated fetch; authenticity risk remains | AR-INDEX-001, SP-CRED-001 |
| **A30** | A chart dependency command contacts a repository named in `Chart.yaml`, without sending unrelated credentials. | ACCEPTED BEHAVIOR | CAP-DELEGATED-FETCH |
| **A31** | A local user who can edit the operator's Helm config or cache changes the next operation. | OUT OF SCOPE, unless Helm bypasses an independent property | Section 3.2 |
| **A32** | A symlink in an operator-adopted chart working directory includes another file readable by that operator. | OUT OF SCOPE | Section 10 |
| **A33** | Untrusted downloaded content is extracted to a directory and then uses a symlink to escape because Helm treats it as operator-adopted. | VULNERABILITY | SP-PATH-001, section 10 |
| **A34** | A release-namespace reader extracts secret values from Helm release history. | ACCEPTED RISK | AR-STATE-001 |
| **A35** | A release-namespace writer modifies release state and influences rollback. | ACCEPTED RISK | AR-STATE-001 |
| **A36** | A crafted release record causes unbounded allocation or parser failure in a reader. | VULNERABILITY | SP-STATE-001, SP-RES-001 |
| **A37** | A multi-tenant SDK host renders every tenant in one unrestricted process and one tenant exhausts it through template-authored computation. | Embedder design / ACCEPTED RISK | AR-RENDER-001, SP-SDK-001 |
| **A38** | A multi-tenant SDK host is compromised by an unbounded Helm archive or release-record parser. | VULNERABILITY | SP-RES-001, SP-SDK-001 |
| **A39** | Chart metadata injects terminal control sequences or changes structured output because Helm failed to encode it. | VULNERABILITY | SP-DATA-001 |
| **A40** | A chart uses `getHostByName` after the operator selected `--enable-dns`. | ACCEPTED BEHAVIOR / ACCEPTED RISK | AR-DNS-001 |
| **A41** | A raw SDK cache method stores bytes under a caller-supplied incorrect digest despite an explicit documented caller-validation precondition. | Embedder defect; high-level Helm callers must still satisfy SP-CACHE-001 | Section 2.4, SP-CACHE-001 |
| **A42** | A dependency's unsafe behavior causes supported Helm to violate exact-origin credential scoping. | VULNERABILITY in Helm; coordinate remediation upstream | Section 2.5, SP-CRED-001 |

---

## Appendix B: Entry points and review map

| Entry point | Principal / boundary | Representative code |
|---|---|---|
| CLI arguments and flags | Operator -> Helm | `pkg/cmd/` |
| Process environment and Helm config | Operator -> Helm | `pkg/cli/`, `pkg/cli/environment.go` |
| Local chart archive | Untrusted content -> B2 | `pkg/chart/loader/archive/` |
| Operator-adopted chart directory | Operator -> Helm; section 10 | `pkg/chart/v2/loader/directory.go`, `internal/sympath/` |
| HTTP repository index and chart fetch | B1, B7 | `pkg/getter/httpgetter.go`, `pkg/repo/v1/`, `pkg/downloader/` |
| OCI pull and push | B1, B7 | `pkg/getter/ocigetter.go`, `pkg/registry/` |
| Repository index chart URL | CAP-DELEGATED-FETCH | `pkg/downloader/` |
| `Chart.yaml` dependency repository | CAP-DELEGATED-FETCH | `pkg/downloader/manager.go`, `internal/resolver/` |
| Content cache | B1, B3 | `pkg/downloader/`, cache implementations |
| `values.schema.json` | B2 | `pkg/chart/common/util/jsonschema.go` |
| Values and `--set` | Operator/untrusted values -> B2 | `pkg/chart/common/`, `pkg/strvals/` |
| Template rendering | B2; AR-RENDER-001 | `pkg/engine/` |
| `.Files` | Chart-local read | `pkg/engine/`, chart file accessors |
| `lookup` | B5 | `pkg/engine/lookup_func.go` |
| Provenance verification and signing | B1 / operator trust roots | `pkg/provenance/`, `internal/plugin/verify.go` |
| Plugin install from HTTP, OCI, VCS, or local source | B1, B2, B3, B6 | `internal/plugin/installer/` |
| Plugin execution and post-rendering | B6 | `internal/plugin/runtime_*`, `pkg/postrenderer/` |
| Kubernetes apply and ownership checks | B4 | `pkg/kube/`, `pkg/action/validate.go` |
| Hooks and tests | B4 | `pkg/action/hooks.go`, action test paths |
| Release storage read/write | B4, B8 | `pkg/storage/driver/` |
| Custom SDK getter, resolver, transport, function, cache, or post-renderer | Operator extension -> applicable boundary | Public API contract |

---

## Appendix C: Change history

| Model version | Date | Status | Summary |
|---|---|---|---|
| `0.3-draft` | 2026-12-20 | Draft | Added inline, stable `{{ Q-###: ...? }}` markers for unresolved policy and scope decisions; corrected the rendering-side-effect description to account for CRDs installed before ordinary template rendering; and identified the Wasm documentation/model inconsistency. |
| `0.2-draft` | 2026-12-20 | Draft | Reframed the model around explicit operator-granted capabilities; separated normative properties, threats, accepted risks, and triage; added model-gap handling, release versioning, cache identity, exact credential scope, external schema-reference policy, SDK contracts, assurance evidence, and resolved prior proposed positions. |
| Unversioned initial draft | 2026-12-16 | Draft | Initial living Helm v4 threat-model proposal. |

---

## Appendix D: Relationship to the 2020 Trail of Bits threat model

This document replaces the 2020 assessment as the current Helm v4 security contract. The following mapping preserves the historical context without importing the earlier document's conclusions where this model makes a different decision.

| 2020 topic | Treatment in this model |
|---|---|
| **TM01: repository indexes are not signed** | Accepted risk AR-INDEX-001. SP-CACHE-001 now requires digest-to-bytes binding for cache integrity, while provenance remains the stronger publisher-authentication mechanism when selected. |
| **TM02: transport security can be disabled** | Accepted operator choice AR-TRANSPORT-001, constrained by SP-TRANSPORT-001 and SP-CRED-001. |
| **TM03: chart provenance verification is optional** | Accepted risk AR-VERIFY-001. When verification is selected, SP-VERIFY-001 requires fail-closed, exact-byte verification. |
| **TM04/TM05: local repository or registry credentials may rely on filesystem protection** | Accepted risk AR-CREDS-ATREST-001. Network use and propagation remain governed by SP-CRED-001. |
| **TM06: Helm does not provide a complete audit trail** | Accepted non-guarantee AR-AUDIT-001. External CI, platform, or cluster audit systems should record source, digest, identity, and operation. |
| **TM07: templates can read cluster state through `lookup`** | Accepted capability AR-LOOKUP-001, limited by command mode and Kubernetes RBAC under SP-KUBE-001. |
| **TM08: cached repository indexes may be stale** | Accepted risk AR-FRESHNESS-001. |
| **TM09: Helm has no central repository allow/deny policy** | Accepted non-guarantee AR-REPO-POLICY-001. |
| **TM10: cluster responses are trusted** | A malicious selected cluster remains outside scope under AR-CLUSTER-001, but release records and other explicitly attacker-influenced stored data remain subject to SP-STATE-001 and SP-RES-001. |
| **Denial of service classified as not applicable** | Superseded. Helm-owned loading and parsing are bounded by SP-RES-001; template-authored rendering remains the narrower accepted risk AR-RENDER-001. |
