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

package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

type cliCommandShape struct {
	Aliases  []string
	Runnable bool
	Flags    map[string]cliFlagShape
	Routes   map[string]string
}

type cliFlagShape struct {
	Shorthand   string
	Type        string
	NoOptDefVal string
	Required    bool
	Owner       string
}

type cliShape map[string]cliCommandShape

// TestCLICompatibilitySnapshot describes the command tree for its revision.
// CI runs it separately on the target branch and the proposed merge.
func TestCLICompatibilitySnapshot(t *testing.T) {
	output := os.Getenv("HELM_CLI_COMPAT_OUTPUT")
	if output == "" {
		t.Skip("run by the CLI compatibility workflow")
	}

	root, err := NewRootCmd(io.Discard, nil, func(bool) {})
	require.NoError(t, err)
	root.InitDefaultHelpCmd()
	got := describeCLI(root)

	data, err := json.MarshalIndent(got, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(output, append(data, '\n'), 0o600))
}

func TestCLICompatibilityAgainstBaseline(t *testing.T) {
	baseline := os.Getenv("HELM_CLI_COMPAT_BASELINE")
	if baseline == "" {
		t.Skip("run by the CLI compatibility workflow")
	}

	before := readCLICompatibilitySnapshot(t, baseline)
	after := readCLICompatibilitySnapshot(t, os.Getenv("HELM_CLI_COMPAT_PROPOSED"))
	problems := cliCompatibilityProblems(before, after)
	if len(problems) > 0 {
		t.Error("CLI compatibility violations under HIP-0004 (https://github.com/helm/community/blob/main/hips/hip-0004.md)")
		for _, problem := range problems {
			t.Error(problem)
		}
	}
}

func readCLICompatibilitySnapshot(t *testing.T, path string) cliShape {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err, "read CLI snapshot %q", path)
	var snapshot cliShape
	require.NoError(t, json.Unmarshal(data, &snapshot), "decode CLI snapshot %q", path)
	require.NotEmpty(t, snapshot, "CLI snapshot %q is empty", path)
	return snapshot
}

func describeCLI(root *cobra.Command) cliShape {
	// Commands sorts the child slice in place by default. Preserve the
	// order in which Cobra's Find would resolve tokens on this tree.
	sorting := cobra.EnableCommandSorting
	cobra.EnableCommandSorting = false
	defer func() { cobra.EnableCommandSorting = sorting }()

	result := make(cliShape)
	flagOwners := make(map[*pflag.Flag]string)
	var visit func(*cobra.Command)
	visit = func(cmd *cobra.Command) {
		if cmd.Hidden {
			return
		}
		cmd.InitDefaultHelpFlag()
		command := cliCommandShape{
			Aliases:  cmd.Aliases,
			Runnable: cmd.Runnable(),
			Flags:    make(map[string]cliFlagShape),
			Routes:   describeCLICommandRoutes(cmd),
		}
		record := func(flag *pflag.Flag) {
			required := flag.Annotations[cobra.BashCompOneRequiredFlag]
			command.Flags[flag.Name] = cliFlagShape{
				Shorthand:   flag.Shorthand,
				Type:        flag.Value.Type(),
				NoOptDefVal: flag.NoOptDefVal,
				Required:    len(required) > 0 && required[0] == "true",
				Owner:       flagOwners[flag],
			}
		}
		cmd.LocalFlags().VisitAll(func(flag *pflag.Flag) {
			flagOwners[flag] = cmd.CommandPath()
			record(flag)
		})
		cmd.InheritedFlags().VisitAll(record)
		result[cmd.CommandPath()] = command
		for _, child := range cmd.Commands() {
			visit(child)
		}
	}
	visit(root)
	return result
}

// Resolve tokens through Cobra to match the precedence it uses when a new
// command name and an existing alias (or two aliases) collide.
func describeCLICommandRoutes(cmd *cobra.Command) map[string]string {
	routes := make(map[string]string)
	for _, child := range cmd.Commands() {
		if child.Hidden {
			continue
		}
		for _, token := range append([]string{child.Name()}, child.Aliases...) {
			target, remaining, err := cmd.Find([]string{token})
			if err == nil && len(remaining) == 0 {
				routes[token] = target.CommandPath()
			}
		}
	}
	return routes
}

func cliCompatibilityProblems(before, after cliShape) []string {
	var problems []string
	seen := make(map[cliFlagProblemKey]bool)
	for _, path := range slices.Sorted(maps.Keys(before)) {
		old := before[path]
		current, exists := after[path]
		if !exists {
			problems = append(problems, fmt.Sprintf("command %q was removed, renamed, moved, or hidden", path))
			continue
		}
		if old.Runnable && !current.Runnable {
			problems = append(problems, fmt.Sprintf("command %q is no longer runnable", path))
		}
		for _, alias := range old.Aliases {
			if !slices.Contains(current.Aliases, alias) {
				problems = append(problems, fmt.Sprintf("command %q lost alias %q", path, alias))
			}
		}
		for _, token := range slices.Sorted(maps.Keys(old.Routes)) {
			target, exists := current.Routes[token]
			if exists && target != old.Routes[token] {
				problems = append(problems, fmt.Sprintf("%q resolved to %q and now resolves to %q", path+" "+token, old.Routes[token], target))
			}
		}
		for _, name := range slices.Sorted(maps.Keys(old.Flags)) {
			oldFlag := old.Flags[name]
			newFlag, exists := current.Flags[name]
			for _, change := range cliFlagCompatibilityChanges(oldFlag, newFlag, exists) {
				addCLIFlagProblem(&problems, seen, path, name, oldFlag.Owner, newFlag.Owner, change)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(current.Flags)) {
			newFlag := current.Flags[name]
			if newFlag.Required && !old.Flags[name].Required {
				addCLIFlagProblem(&problems, seen, path, name, old.Flags[name].Owner, newFlag.Owner, "became required")
			}
		}
	}
	return problems
}

func cliFlagCompatibilityChanges(old, current cliFlagShape, exists bool) []string {
	if !exists {
		return []string{"was removed, renamed, or moved"}
	}
	var changes []string
	if old.Shorthand != "" && old.Shorthand != current.Shorthand {
		changes = append(changes, fmt.Sprintf("changed shorthand from %q to %q", old.Shorthand, current.Shorthand))
	}
	if !compatibleCLIFlagType(old.Type, current.Type) {
		changes = append(changes, fmt.Sprintf("changed type from %q to %q", old.Type, current.Type))
	}
	if old.NoOptDefVal != current.NoOptDefVal {
		switch {
		case old.NoOptDefVal == "":
			changes = append(changes, fmt.Sprintf("now accepts an implicit value of %q", current.NoOptDefVal))
		case current.NoOptDefVal == "":
			changes = append(changes, "now requires an explicit value")
		default:
			changes = append(changes, fmt.Sprintf("changed implicit value from %q to %q", old.NoOptDefVal, current.NoOptDefVal))
		}
	}
	return changes
}

// Compare effective flags on every command, but report each change only once
// for commands inheriting the same old and new definitions.
type cliFlagProblemKey struct {
	oldOwner, newOwner, name, change string
}

func addCLIFlagProblem(problems *[]string, seen map[cliFlagProblemKey]bool, path, name, oldOwner, newOwner, change string) {
	key := cliFlagProblemKey{oldOwner: oldOwner, newOwner: newOwner, name: name, change: change}
	if seen[key] {
		return
	}
	seen[key] = true
	*problems = append(*problems, path+" --"+name+" "+change)
}

func compatibleCLIFlagType(before, after string) bool {
	if before == after {
		return true
	}
	// HIP-0004 permits widening. An explicit list keeps custom and
	// collection types out of the widening rules.
	widening := map[string][]string{
		"int8":    {"int16", "int32", "int", "int64", "float32", "float64", "string"},
		"int16":   {"int32", "int", "int64", "float32", "float64", "string"},
		"int32":   {"int", "int64", "float64", "string"},
		"int":     {"int64", "float64", "string"},
		"int64":   {"float64", "string"},
		"uint8":   {"uint16", "uint32", "uint", "uint64", "int16", "int32", "int", "int64", "float32", "float64", "string"},
		"uint16":  {"uint32", "uint", "uint64", "int32", "int", "int64", "float32", "float64", "string"},
		"uint32":  {"uint", "uint64", "int64", "float64", "string"},
		"uint":    {"uint64", "float64", "string"},
		"uint64":  {"float64", "string"},
		"float32": {"float64", "string"},
		"float64": {"string"},
	}
	return slices.Contains(widening[before], after)
}

func TestCLICompatibility(t *testing.T) {
	command := func() *cobra.Command {
		root := &cobra.Command{Use: "helm"}
		root.PersistentFlags().StringP("namespace", "n", "", "")
		child := &cobra.Command{Use: "install", Aliases: []string{"add"}, Run: func(*cobra.Command, []string) {}}
		child.Flags().Int32P("count", "c", 0, "")
		child.Flags().Bool("verify", false, "")
		root.AddCommand(child, &cobra.Command{Use: "rollback"})
		return root
	}

	before := describeCLI(command())
	require.Equal(t, cliFlagShape{Shorthand: "n", Type: "string", Owner: "helm"}, before["helm install"].Flags["namespace"])

	after := command()
	after.RemoveCommand(after.Commands()[1])
	child := after.Commands()[0]
	child.Aliases = nil
	child.ResetFlags()
	child.Flags().Int64P("count", "m", 0, "")
	after.AddCommand(&cobra.Command{Use: "extra"})
	require.Equal(t, []string{
		`command "helm install" lost alias "add"`,
		`helm install --count changed shorthand from "c" to "m"`,
		`helm install --verify was removed, renamed, or moved`,
		`command "helm rollback" was removed, renamed, moved, or hidden`,
	}, cliCompatibilityProblems(before, describeCLI(after)))
}

func TestCompatibleCLIFlagType(t *testing.T) {
	for _, test := range []struct {
		before, after string
		compatible    bool
	}{
		{"bool", "bool", true},
		{"int8", "int32", true},
		{"int32", "float64", true},
		{"float64", "string", true},
		{"int64", "int32", false},
		{"uint", "int", false},
		{"bool", "string", false},
		{"stringArray", "stringSlice", false},
	} {
		t.Run(test.before+"/"+test.after, func(t *testing.T) {
			require.Equal(t, test.compatible, compatibleCLIFlagType(test.before, test.after))
		})
	}
}

func TestCLICompatibilityFlagValues(t *testing.T) {
	command := func() *cobra.Command {
		root := &cobra.Command{Use: "helm"}
		child := &cobra.Command{Use: "install", Run: func(*cobra.Command, []string) {}}
		child.Flags().String("wait", "", "")
		child.Flags().Lookup("wait").NoOptDefVal = "watcher"
		child.Flags().String("dry-run", "", "")
		child.Flags().Lookup("dry-run").NoOptDefVal = "client"
		child.Flags().String("profile", "", "")
		child.Flags().String("output", "", "")
		root.AddCommand(child)
		return root
	}
	before := describeCLI(command())

	after := command()
	child := after.Commands()[0]
	child.Flags().Lookup("wait").NoOptDefVal = ""
	child.Flags().Lookup("dry-run").NoOptDefVal = "server"
	child.Flags().Lookup("output").NoOptDefVal = "yaml"
	require.NoError(t, child.MarkFlagRequired("profile"))
	child.Flags().String("target", "", "")
	require.NoError(t, child.MarkFlagRequired("target"))
	child.Flags().String("optional", "", "")
	require.Equal(t, []string{
		`helm install --dry-run changed implicit value from "client" to "server"`,
		`helm install --output now accepts an implicit value of "yaml"`,
		"helm install --wait now requires an explicit value",
		"helm install --profile became required",
		"helm install --target became required",
	}, cliCompatibilityProblems(before, describeCLI(after)))
}

func TestCLICompatibilityCommandResolution(t *testing.T) {
	command := func(shadow bool) *cobra.Command {
		root := &cobra.Command{Use: "helm"}
		repo := &cobra.Command{Use: "repo", Aliases: []string{"r"}}
		if shadow {
			// These commands are registered first, but sort after the
			// commands whose existing tokens they take over.
			root.AddCommand(&cobra.Command{Use: "zz", Aliases: []string{"repo", "r"}})
			repo.AddCommand(&cobra.Command{Use: "zz", Aliases: []string{"ls"}})
		}
		repo.AddCommand(&cobra.Command{Use: "list", Aliases: []string{"ls"}})
		root.AddCommand(repo)
		return root
	}
	sorting := cobra.EnableCommandSorting
	before := describeCLI(command(false))
	require.Equal(t, []string{
		`"helm r" resolved to "helm repo" and now resolves to "helm zz"`,
		`"helm repo" resolved to "helm repo" and now resolves to "helm zz"`,
		`"helm repo ls" resolved to "helm repo list" and now resolves to "helm repo zz"`,
	}, cliCompatibilityProblems(before, describeCLI(command(true))))
	require.Equal(t, sorting, cobra.EnableCommandSorting)
}

func TestCLICompatibilityExistingCommandShadowsAlias(t *testing.T) {
	root, err := NewRootCmd(io.Discard, nil, func(bool) {})
	require.NoError(t, err)
	root.InitDefaultHelpCmd()
	before := describeCLI(root)

	create, remaining, err := root.Find([]string{"create"})
	require.NoError(t, err)
	require.Empty(t, remaining)
	create.Aliases = append(create.Aliases, "fetch")

	require.Contains(t, cliCompatibilityProblems(before, describeCLI(root)),
		`"helm fetch" resolved to "helm pull" and now resolves to "helm create"`)
}

func TestCLICompatibilityInheritedFlags(t *testing.T) {
	command := func() *cobra.Command {
		root := &cobra.Command{Use: "helm"}
		root.PersistentFlags().StringP("namespace", "n", "", "")
		root.AddCommand(&cobra.Command{Use: "install"}, &cobra.Command{Use: "upgrade"})
		return root
	}
	before := describeCLI(command())
	after := command()
	after.PersistentFlags().Lookup("namespace").NoOptDefVal = "default"
	after.Commands()[1].Flags().StringP("namespace", "m", "", "")
	require.Equal(t, []string{
		`helm --namespace now accepts an implicit value of "default"`,
		`helm upgrade --namespace changed shorthand from "n" to "m"`,
	}, cliCompatibilityProblems(before, describeCLI(after)))
}
