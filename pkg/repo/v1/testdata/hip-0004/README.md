# File format compatibility

`TestHIP0004FileFormats` runs in the existing unit test workflow. It compares
the serialized field names, shapes, and JSON tag options against these
contracts for Chart.yaml v2, index.yaml v1, and repositories.yaml v1.
The `embedded-pointer` prefix marks fields promoted from an embedded
pointer. A nil pointer omits these fields even without an omission tag.

The three contracts live together because index entries embed v2 chart
metadata. This package already imports the chart types. The shared test
checks the same fields in both formats without a reverse dependency.
Reviewed contracts keep changes to persisted data visible in the PR diff.

Chart v2 fields are fixed. For repository formats, the test reports every
new field for review. The tags `omitempty` and `omitzero` describe what
the writer emits. They cannot establish whether a reader accepts missing
or unknown fields. Test the reader with the field absent before treating
an addition as optional.

For a permitted optional addition to index.yaml or repositories.yaml, add
the new field and any children to the contract in the same PR. Include
compatibility evidence in the PR that covers older readers and writers as
applicable. Verify both the omitted and populated field. Older strict
index readers can reject unknown fields. Older repository writers can drop
unknown fields when rewriting the configuration.

When adding an omission option to an existing index or repository field, update
the contract to record the omission option and protect against a later
reversal. Changes to existing Chart.yaml fields require a new chart API
version. Review each proposed contract change against
[HIP-0004](https://github.com/helm/community/blob/main/hips/hip-0004.md).

The test covers the structure of fields described by Go types and JSON tags.
Custom serialization, decode and validation behavior, and chart content
outside Chart.yaml require behavioral tests and review.
