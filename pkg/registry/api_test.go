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

package registry

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// orasModulePrefixes are the import paths of oras-go, whose types must not
// appear in the exported API of this package.
var orasModulePrefixes = []string{
	"oras.land/oras-go",
	"github.com/oras-project/oras-go",
}

// legacyOrasAPI lists exported identifiers that exposed oras-go types before
// this rule was enforced. They are kept for backwards compatibility (HIP-0004)
// and must not grow. Each entry is "<identifier>: <import path>.<name>".
var legacyOrasAPI = []string{
	"ClientOptAuthorizer: oras.land/oras-go/v2/registry/remote/auth.Client",
	"GenericClient.GetDescriptorData: oras.land/oras-go/v2/content/memory.Store",
	"GenericPullResult.MemoryStore: oras.land/oras-go/v2/content/memory.Store",
	"NewTransport: oras.land/oras-go/v2/registry/remote/retry.Transport",
}

// TestExportedAPIDoesNotExposeOrasTypes enforces that the exported API does not
// expose oras-go types. Exposing them ties Helm's SDK to one oras-go major
// version, so moving to the next one breaks SDK callers (HIP-0004); keeping
// them out leaves oras-go an implementation detail of this package.
func TestExportedAPIDoesNotExposeOrasTypes(t *testing.T) {
	found := exportedOrasReferences(t, ".")

	var leaks []string
	for _, ref := range found {
		if !slices.Contains(legacyOrasAPI, ref) {
			leaks = append(leaks, ref)
		}
	}
	if len(leaks) > 0 {
		t.Errorf("the exported API of package registry exposes oras-go types:\n\t%s\n"+
			"Exposing oras-go types ties Helm's SDK to one oras-go major version. "+
			"Use a Helm-owned type or an interface instead.",
			strings.Join(leaks, "\n\t"))
	}

	for _, ref := range legacyOrasAPI {
		if !slices.Contains(found, ref) {
			t.Errorf("legacyOrasAPI entry %q no longer matches the exported API; remove it", ref)
		}
	}
}

// exportedOrasReferences parses the non-test Go files in dir and returns every
// exported identifier whose declaration refers to an oras-go type, as
// "<identifier>: <import path>.<name>", sorted and without duplicates.
func exportedOrasReferences(t *testing.T, dir string) []string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}

	var refs []string
	fset := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		orasImports := orasImportNames(file)
		if len(orasImports) == 0 {
			continue
		}
		collect := func(name string, node ast.Node) {
			if node == nil {
				return
			}
			ast.Inspect(node, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); ok {
					if path, ok := orasImports[pkg.Name]; ok {
						refs = append(refs, name+": "+path+"."+sel.Sel.Name)
					}
				}
				return true
			})
		}

		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				name, exported := funcName(d)
				if exported {
					collect(name, d.Type)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if !s.Name.IsExported() {
							continue
						}
						collectTypeSpec(s, collect)
					case *ast.ValueSpec:
						for _, n := range s.Names {
							if !n.IsExported() {
								continue
							}
							collect(n.Name, s.Type)
							// Without an explicit type, an exported var takes
							// the type of its value.
							if s.Type == nil {
								for _, v := range s.Values {
									collect(n.Name, v)
								}
							}
						}
					}
				}
			}
		}
	}

	slices.Sort(refs)
	return slices.Compact(refs)
}

// collectTypeSpec reports the oras-go references in an exported type
// declaration. For structs only exported and embedded fields count, and for
// interfaces only exported and embedded methods, since the rest is not part of
// the API.
func collectTypeSpec(s *ast.TypeSpec, collect func(string, ast.Node)) {
	if s.TypeParams != nil {
		collect(s.Name.Name, s.TypeParams)
	}
	var fields *ast.FieldList
	switch typ := s.Type.(type) {
	case *ast.StructType:
		fields = typ.Fields
	case *ast.InterfaceType:
		fields = typ.Methods
	default:
		collect(s.Name.Name, s.Type)
		return
	}
	for _, f := range fields.List {
		if len(f.Names) == 0 {
			collect(s.Name.Name, f.Type)
			continue
		}
		for _, n := range f.Names {
			if n.IsExported() {
				collect(s.Name.Name+"."+n.Name, f.Type)
			}
		}
	}
}

// funcName returns the name of a function or method declaration as
// "Func" or "Type.Method", and whether it is part of the exported API: the
// function is exported and, for a method, so is its receiver type.
func funcName(d *ast.FuncDecl) (string, bool) {
	if !d.Name.IsExported() {
		return "", false
	}
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return d.Name.Name, true
	}
	recv := d.Recv.List[0].Type
	if star, ok := recv.(*ast.StarExpr); ok {
		recv = star.X
	}
	switch r := recv.(type) {
	case *ast.IndexExpr:
		recv = r.X
	case *ast.IndexListExpr:
		recv = r.X
	}
	ident, ok := recv.(*ast.Ident)
	if !ok || !ident.IsExported() {
		return "", false
	}
	return ident.Name + "." + d.Name.Name, true
}

// orasImportNames maps the names the file uses for its oras-go imports to
// their import paths.
func orasImportNames(file *ast.File) map[string]string {
	names := map[string]string{}
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || !isOrasImport(path) {
			continue
		}
		var name string
		switch {
		case imp.Name != nil:
			name = imp.Name.Name
		default:
			name = defaultImportName(path)
		}
		if name != "_" && name != "." {
			names[name] = path
		}
	}
	return names
}

func isOrasImport(path string) bool {
	for _, prefix := range orasModulePrefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

// defaultImportName returns the name an unaliased import is referred to by:
// the last path element, skipping a major-version suffix such as "v2".
// oras-go's package names match their directory names.
func defaultImportName(path string) string {
	elems := strings.Split(path, "/")
	name := elems[len(elems)-1]
	if len(elems) > 1 && len(name) > 1 && name[0] == 'v' && strings.Trim(name[1:], "0123456789") == "" {
		name = elems[len(elems)-2]
	}
	return strings.TrimSuffix(name, "-go")
}
