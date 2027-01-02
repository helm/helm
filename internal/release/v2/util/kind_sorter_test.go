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

package util

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	release "helm.sh/helm/v4/internal/release/v2"
)

func TestKindSorter(t *testing.T) {
	manifests := []Manifest{
		{
			Name: "U",
			Head: &SimpleHead{Kind: "IngressClass"},
		},
		{
			Name: "E",
			Head: &SimpleHead{Kind: "SecretList"},
		},
		{
			Name: "i",
			Head: &SimpleHead{Kind: "ClusterRole"},
		},
		{
			Name: "I",
			Head: &SimpleHead{Kind: "ClusterRoleList"},
		},
		{
			Name: "j",
			Head: &SimpleHead{Kind: "ClusterRoleBinding"},
		},
		{
			Name: "J",
			Head: &SimpleHead{Kind: "ClusterRoleBindingList"},
		},
		{
			Name: "f",
			Head: &SimpleHead{Kind: "ConfigMap"},
		},
		{
			Name: "u",
			Head: &SimpleHead{Kind: "CronJob"},
		},
		{
			Name: "2",
			Head: &SimpleHead{Kind: "CustomResourceDefinition"},
		},
		{
			Name: "n",
			Head: &SimpleHead{Kind: "DaemonSet"},
		},
		{
			Name: "r",
			Head: &SimpleHead{Kind: "Deployment"},
		},
		{
			Name: "!",
			Head: &SimpleHead{Kind: "HonkyTonkSet"},
		},
		{
			Name: "v",
			Head: &SimpleHead{Kind: "Ingress"},
		},
		{
			Name: "t",
			Head: &SimpleHead{Kind: "Job"},
		},
		{
			Name: "c",
			Head: &SimpleHead{Kind: "LimitRange"},
		},
		{
			Name: "a",
			Head: &SimpleHead{Kind: "Namespace"},
		},
		{
			Name: "A",
			Head: &SimpleHead{Kind: "NetworkPolicy"},
		},
		{
			Name: "g",
			Head: &SimpleHead{Kind: "PersistentVolume"},
		},
		{
			Name: "h",
			Head: &SimpleHead{Kind: "PersistentVolumeClaim"},
		},
		{
			Name: "o",
			Head: &SimpleHead{Kind: "Pod"},
		},
		{
			Name: "3",
			Head: &SimpleHead{Kind: "PodDisruptionBudget"},
		},
		{
			Name: "C",
			Head: &SimpleHead{Kind: "PodSecurityPolicy"},
		},
		{
			Name: "q",
			Head: &SimpleHead{Kind: "ReplicaSet"},
		},
		{
			Name: "p",
			Head: &SimpleHead{Kind: "ReplicationController"},
		},
		{
			Name: "b",
			Head: &SimpleHead{Kind: "ResourceQuota"},
		},
		{
			Name: "k",
			Head: &SimpleHead{Kind: "Role"},
		},
		{
			Name: "K",
			Head: &SimpleHead{Kind: "RoleList"},
		},
		{
			Name: "l",
			Head: &SimpleHead{Kind: "RoleBinding"},
		},
		{
			Name: "L",
			Head: &SimpleHead{Kind: "RoleBindingList"},
		},
		{
			Name: "e",
			Head: &SimpleHead{Kind: "Secret"},
		},
		{
			Name: "m",
			Head: &SimpleHead{Kind: "Service"},
		},
		{
			Name: "d",
			Head: &SimpleHead{Kind: "ServiceAccount"},
		},
		{
			Name: "s",
			Head: &SimpleHead{Kind: "StatefulSet"},
		},
		{
			Name: "1",
			Head: &SimpleHead{Kind: "StorageClass"},
		},
		{
			Name: "w",
			Head: &SimpleHead{Kind: "APIService"},
		},
		{
			Name: "x",
			Head: &SimpleHead{Kind: "HorizontalPodAutoscaler"},
		},
		{
			Name: "F",
			Head: &SimpleHead{Kind: "PriorityClass"},
		},
		{
			Name: "7",
			Head: &SimpleHead{Kind: "ValidatingAdmissionPolicyBinding"},
		},
		{
			Name: "4",
			Head: &SimpleHead{Kind: "MutatingAdmissionPolicy"},
		},
		{
			Name: "6",
			Head: &SimpleHead{Kind: "MutatingAdmissionPolicyBinding"},
		},
		{
			Name: "5",
			Head: &SimpleHead{Kind: "ValidatingAdmissionPolicy"},
		},
		{
			Name: "M",
			Head: &SimpleHead{Kind: "MutatingWebhookConfiguration"},
		},
		{
			Name: "V",
			Head: &SimpleHead{Kind: "ValidatingWebhookConfiguration"},
		},
	}

	for _, test := range []struct {
		description string
		order       KindSortOrder
		expected    string
	}{
		{"install", InstallOrder, "FaAbcC3deEf1gh2iIjJkKlLm4567nopqrxstuUvwMV!"},
		{"uninstall", UninstallOrder, "VM7654wvUmutsxrqponLlKkJjIi2hg1fEed3CcbAaF!"},
	} {
		var buf bytes.Buffer
		t.Run(test.description, func(t *testing.T) {
			require.Len(t, manifests, len(test.expected), "Expected %d names in order", len(manifests))
			defer buf.Reset()
			orig := manifests
			for _, r := range sortManifestsByKind(manifests, test.order) {
				buf.WriteString(r.Name)
			}
			assert.Equal(t, test.expected, buf.String())
			for i, manifest := range orig {
				require.Equal(t, manifest, manifests[i], "Expected input to sortManifestsByKind to stay the same")
			}
		})
	}
}

// TestKindSorterKeepOriginalOrder verifies manifests of same kind are kept in original order
func TestKindSorterKeepOriginalOrder(t *testing.T) {
	manifests := []Manifest{
		{
			Name: "a",
			Head: &SimpleHead{Kind: "ClusterRole"},
		},
		{
			Name: "A",
			Head: &SimpleHead{Kind: "ClusterRole"},
		},
		{
			Name: "0",
			Head: &SimpleHead{Kind: "ConfigMap"},
		},
		{
			Name: "1",
			Head: &SimpleHead{Kind: "ConfigMap"},
		},
		{
			Name: "z",
			Head: &SimpleHead{Kind: "ClusterRoleBinding"},
		},
		{
			Name: "!",
			Head: &SimpleHead{Kind: "ClusterRoleBinding"},
		},
		{
			Name: "u2",
			Head: &SimpleHead{Kind: "Unknown"},
		},
		{
			Name: "u1",
			Head: &SimpleHead{Kind: "Unknown"},
		},
		{
			Name: "t3",
			Head: &SimpleHead{Kind: "Unknown2"},
		},
	}
	for _, test := range []struct {
		description string
		order       KindSortOrder
		expected    string
	}{
		// expectation is sorted by kind (unknown is last) and within each group of same kind, the order is kept
		{"cm,clusterRole,clusterRoleBinding,Unknown,Unknown2", InstallOrder, "01aAz!u2u1t3"},
	} {
		var buf bytes.Buffer
		t.Run(test.description, func(t *testing.T) {
			defer buf.Reset()
			for _, r := range sortManifestsByKind(manifests, test.order) {
				buf.WriteString(r.Name)
			}
			assert.Equal(t, test.expected, buf.String())
		})
	}
}

// TestKindSorterCSIDriver verifies CSIDriver is ordered before the storage
// kinds and workloads that may use its inline CSI volumes, since admission
// (e.g. OpenShift's csi-ephemeral-volume-profile check) requires the
// CSIDriver object to exist first.
func TestKindSorterCSIDriver(t *testing.T) {
	manifests := []Manifest{
		{Name: "deployment", Head: &SimpleHead{Kind: "Deployment"}},
		{Name: "csiDriver", Head: &SimpleHead{Kind: "CSIDriver"}},
		{Name: "storageClass", Head: &SimpleHead{Kind: "StorageClass"}},
		{Name: "configMap", Head: &SimpleHead{Kind: "ConfigMap"}},
		{Name: "statefulSet", Head: &SimpleHead{Kind: "StatefulSet"}},
		{Name: "persistentVolumeClaim", Head: &SimpleHead{Kind: "PersistentVolumeClaim"}},
	}

	for _, test := range []struct {
		description string
		order       KindSortOrder
		expected    []string
	}{
		{
			description: "install",
			order:       InstallOrder,
			expected:    []string{"configMap", "csiDriver", "storageClass", "persistentVolumeClaim", "deployment", "statefulSet"},
		},
		{
			description: "uninstall",
			order:       UninstallOrder,
			expected:    []string{"statefulSet", "deployment", "persistentVolumeClaim", "storageClass", "csiDriver", "configMap"},
		},
	} {
		t.Run(test.description, func(t *testing.T) {
			var got []string
			for _, r := range sortManifestsByKind(manifests, test.order) {
				got = append(got, r.Name)
			}
			assert.Equal(t, test.expected, got)
		})
	}
}

func TestKindSorterNamespaceAgainstUnknown(t *testing.T) {
	unknown := Manifest{
		Name: "a",
		Head: &SimpleHead{Kind: "Unknown"},
	}
	namespace := Manifest{
		Name: "b",
		Head: &SimpleHead{Kind: "Namespace"},
	}

	manifests := []Manifest{unknown, namespace}
	manifests = sortManifestsByKind(manifests, InstallOrder)

	expectedOrder := []Manifest{namespace, unknown}
	for i, manifest := range manifests {
		assert.Equal(t, expectedOrder[i].Name, manifest.Name)
	}
}

// test hook sorting with a small subset of kinds, since it uses the same algorithm as sortManifestsByKind
func TestKindSorterForHooks(t *testing.T) {
	hooks := []*release.Hook{
		{
			Name: "i",
			Kind: "ClusterRole",
		},
		{
			Name: "j",
			Kind: "ClusterRoleBinding",
		},
		{
			Name: "c",
			Kind: "LimitRange",
		},
		{
			Name: "a",
			Kind: "Namespace",
		},
	}

	for _, test := range []struct {
		description string
		order       KindSortOrder
		expected    string
	}{
		{"install", InstallOrder, "acij"},
		{"uninstall", UninstallOrder, "jica"},
	} {
		var buf bytes.Buffer
		t.Run(test.description, func(t *testing.T) {
			require.Len(t, hooks, len(test.expected), "Expected %d names in order", len(hooks))
			defer buf.Reset()
			orig := hooks
			for _, r := range sortHooksByKind(hooks, test.order) {
				buf.WriteString(r.Name)
			}
			for i, hook := range orig {
				require.Equal(t, hook, hooks[i], "Expected input to sortHooksByKind to stay the same")
			}
			assert.Equal(t, test.expected, buf.String())
		})
	}
}
