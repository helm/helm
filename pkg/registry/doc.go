/*
Copyright The Helm Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

/*
Package registry provides Helm's client for OCI registries: logging in and
out, and pushing, pulling and tagging charts and other artifacts.

# Implementation details

The client is built on oras-go, which is an implementation detail of this
package. The exported API must not expose oras-go types, whether in function
and method signatures, struct fields, interfaces or variables. An oras-go type
in the API ties Helm's SDK to one oras-go major version, so moving Helm to the
next major version breaks every SDK caller that uses it, which the
backwards-compatibility rules in HIP-0004 do not allow. Use a Helm-owned type
or a small interface instead, and convert to and from oras-go types inside
this package.

Types from the OCI image specification
(github.com/opencontainers/image-spec), such as ocispec.Descriptor, are not
covered by this rule: they describe the OCI format, not oras-go.

These exported identifiers expose oras-go v2 types from before this rule. They
are kept for backwards compatibility; do not add to this list:

  - [ClientOptAuthorizer] takes an oras-go auth.Client.
  - [NewTransport] returns an oras-go retry.Transport.
  - [GenericPullResult].MemoryStore is an oras-go memory.Store.
  - [GenericClient.GetDescriptorData] takes an oras-go memory.Store.

# Repository index artifacts

A repository index artifact carries a chart repository's index.yaml in an OCI
registry (HIP-9999). [Client.PushRepositoryIndex] pushes one, and
[Client.PullRepositoryIndex] pulls one and returns its decompressed
index.yaml. The artifact type is [RepositoryIndexArtifactType]; its single
layer is gzip-compressed ([RepositoryIndexGzipLayerMediaType], which Helm
pushes) or uncompressed ([RepositoryIndexLayerMediaType], which Helm also
accepts). References to the artifact, such as oci://registry.example.com/team/index,
are normalized by [NormalizeRepositoryIndexReference].
*/
package registry
