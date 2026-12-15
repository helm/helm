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

package loader

import (
	"fmt"
	"strconv"
	"strings"

	yamlv2 "go.yaml.in/yaml/v2"
	yamlv3 "go.yaml.in/yaml/v3"
)

// checkDuplicateKeys reports mapping keys that collide once values are loaded.
//
// Helm decodes values with YAML 1.1 rules and stores them as JSON, so keys
// that look different in YAML can still become the same key, for example
// 1 and "1", or on and "true". Keys are compared in that converted form.
// Keys pulled in by a YAML merge (<<) are not compared, so a mapping can
// still override a merged default.
func checkDuplicateKeys(raw []byte) error {
	var doc yamlv3.Node
	if err := yamlv3.Unmarshal(raw, &doc); err != nil {
		return err
	}
	return checkNodeKeys(&doc)
}

func checkNodeKeys(n *yamlv3.Node) error {
	switch n.Kind {
	case yamlv3.DocumentNode, yamlv3.SequenceNode:
		for _, c := range n.Content {
			if err := checkNodeKeys(c); err != nil {
				return err
			}
		}
	case yamlv3.MappingNode:
		seen := make(map[string]*yamlv3.Node, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Kind == yamlv3.AliasNode && k.Alias != nil {
				k = k.Alias
			}
			if k.Kind == yamlv3.ScalarNode && k.Tag != "!!merge" {
				name, ok := jsonKey(k)
				if ok {
					if prev, dup := seen[name]; dup {
						return fmt.Errorf("line %d: mapping key %q already defined at line %d", n.Content[i].Line, name, prev.Line)
					}
					seen[name] = n.Content[i]
				}
			}
			if err := checkNodeKeys(v); err != nil {
				return err
			}
		}
	case yamlv3.ScalarNode:
		// Scalars have no keys to check.
	case yamlv3.AliasNode:
		// Aliases are not followed: the anchored node is checked where it is
		// defined, and following aliases could expand a document exponentially.
	}
	return nil
}

// jsonKey returns the key a scalar becomes after YAML 1.1 decoding and JSON
// conversion, matching sigs.k8s.io/yaml. It reports false for keys that
// sigs.k8s.io/yaml rejects, such as null, so that error is left to it.
func jsonKey(k *yamlv3.Node) (string, bool) {
	// Quoted, block and explicitly !!str-tagged scalars are always strings.
	// Tag alone is not enough: it holds the YAML 1.2 resolution, which
	// differs from YAML 1.1 for keys such as on and yes.
	quoted := yamlv3.DoubleQuotedStyle | yamlv3.SingleQuotedStyle | yamlv3.LiteralStyle | yamlv3.FoldedStyle
	if k.Style&quoted != 0 || (k.Style&yamlv3.TaggedStyle != 0 && k.Tag == "!!str") {
		return k.Value, true
	}
	if isPlainString(k.Value) {
		return k.Value, true
	}
	var v any
	if err := yamlv2.Unmarshal([]byte(k.Value), &v); err != nil {
		return k.Value, true
	}
	switch v := v.(type) {
	case string:
		return v, true
	case int:
		return strconv.Itoa(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case float64:
		s := strconv.FormatFloat(v, 'g', -1, 32)
		switch s {
		case "+Inf":
			s = ".inf"
		case "-Inf":
			s = "-.inf"
		case "NaN":
			s = ".nan"
		}
		return s, true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

// isPlainString reports whether an unquoted scalar is certainly a string
// under YAML 1.1, so most keys skip a decode. This follows the resolver in
// go.yaml.in/yaml/v2: only scalars that start with a sign, dot or digit can
// be numbers, and only the words below are booleans or null.
func isPlainString(s string) bool {
	if s == "" || strings.ContainsRune("+-.0123456789", rune(s[0])) {
		return false
	}
	return !yaml11Words[s]
}

var yaml11Words = map[string]bool{
	"y": true, "Y": true, "yes": true, "Yes": true, "YES": true,
	"n": true, "N": true, "no": true, "No": true, "NO": true,
	"true": true, "True": true, "TRUE": true,
	"false": true, "False": true, "FALSE": true,
	"on": true, "On": true, "ON": true,
	"off": true, "Off": true, "OFF": true,
	"~": true, "null": true, "Null": true, "NULL": true,
}
