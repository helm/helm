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

package engine

import (
	"math"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/Masterminds/sprig/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
)

func TestFuncs(t *testing.T) {
	// TODO write tests for failure cases
	tests := []struct {
		tpl, expect string
		vars        any
	}{{
		tpl:    `{{ toYaml . }}`,
		expect: `foo: bar`,
		vars:   map[string]any{"foo": "bar"},
	}, {
		tpl:    `{{ toYamlPretty . }}`,
		expect: "baz:\n  - 1\n  - 2\n  - 3",
		vars:   map[string]any{"baz": []int{1, 2, 3}},
	}, {
		tpl:    `{{ toToml . }}`,
		expect: "foo = \"bar\"\n",
		vars:   map[string]any{"foo": "bar"},
	}, {
		tpl:    `{{ fromToml . }}`,
		expect: "map[hello:world]",
		vars:   `hello = "world"`,
	}, {
		tpl:    `{{ fromToml . }}`,
		expect: "map[table:map[keyInTable:valueInTable subtable:map[keyInSubtable:valueInSubTable]]]",
		vars: `
[table]
keyInTable = "valueInTable"
[table.subtable]
keyInSubtable = "valueInSubTable"`,
	}, {
		tpl:    `{{ fromToml . }}`,
		expect: "map[tableArray:[map[keyInElement0:valueInElement0] map[keyInElement1:valueInElement1]]]",
		vars: `
[[tableArray]]
keyInElement0 = "valueInElement0"
[[tableArray]]
keyInElement1 = "valueInElement1"`,
	}, {
		tpl:    `{{ fromToml . }}`,
		expect: "map[Error:toml: line 1: unexpected EOF; expected key separator '=']",
		vars:   "one",
	}, {
		tpl:    `{{ toJson . }}`,
		expect: `{"foo":"bar"}`,
		vars:   map[string]any{"foo": "bar"},
	}, {
		// toPrettyRawJson must not HTML-escape &, <, > and must use 2-space indent
		tpl:    "{{ toPrettyRawJson . }}",
		expect: "{\n  \"url\": \"https://example.com?a=1&b=2<>\"\n}",
		vars:   map[string]any{"url": "https://example.com?a=1&b=2<>"},
	}, {
		tpl:    "{{ toPrettyRawJson . }}",
		expect: "{\n  \"foo\": \"bar\"\n}",
		vars:   map[string]any{"foo": "bar"},
	}, {
		// toPrettyJson (from Sprig) must keep HTML-escaping &, <, > for
		// backwards compatibility.
		tpl:    "{{ toPrettyJson . }}",
		expect: "{\n  \"url\": \"https://example.com?a=1\\u0026b=2\\u003c\\u003e\"\n}",
		vars:   map[string]any{"url": "https://example.com?a=1&b=2<>"},
	}, {
		tpl:    `{{ fromYaml . }}`,
		expect: "map[hello:world]",
		vars:   `hello: world`,
	}, {
		tpl:    `{{ fromYamlArray . }}`,
		expect: "[one 2 map[name:helm]]",
		vars:   "- one\n- 2\n- name: helm\n",
	}, {
		tpl:    `{{ fromYamlArray . }}`,
		expect: "[one 2 map[name:helm]]",
		vars:   `["one", 2, { "name": "helm" }]`,
	}, {
		// Regression for https://github.com/helm/helm/issues/2271
		tpl:    `{{ toToml . }}`,
		expect: "[mast]\n  sail = \"white\"\n",
		vars:   map[string]map[string]string{"mast": {"sail": "white"}},
	}, {
		tpl:    `{{ fromYaml . }}`,
		expect: "map[Error:error unmarshaling JSON: while decoding JSON: json: cannot unmarshal array into Go value of type map[string]interface {}]",
		vars:   "- one\n- two\n",
	}, {
		tpl:    `{{ fromJson .}}`,
		expect: `map[hello:world]`,
		vars:   `{"hello":"world"}`,
	}, {
		tpl:    `{{ fromJson . }}`,
		expect: `map[Error:json: cannot unmarshal array into Go value of type map[string]interface {}]`,
		vars:   `["one", "two"]`,
	}, {
		tpl:    `{{ fromJsonArray . }}`,
		expect: `[one 2 map[name:helm]]`,
		vars:   `["one", 2, { "name": "helm" }]`,
	}, {
		tpl:    `{{ fromJsonArray . }}`,
		expect: `[json: cannot unmarshal object into Go value of type []interface {}]`,
		vars:   `{"hello": "world"}`,
	}, {
		tpl:    `{{ merge .dict (fromYaml .yaml) }}`,
		expect: `map[a:map[b:c]]`,
		vars:   map[string]any{"dict": map[string]any{"a": map[string]any{"b": "c"}}, "yaml": `{"a":{"b":"d"}}`},
	}, {
		tpl:    `{{ merge (fromYaml .yaml) .dict }}`,
		expect: `map[a:map[b:d]]`,
		vars:   map[string]any{"dict": map[string]any{"a": map[string]any{"b": "c"}}, "yaml": `{"a":{"b":"d"}}`},
	}, {
		tpl:    `{{ fromYaml . }}`,
		expect: `map[Error:error unmarshaling JSON: while decoding JSON: json: cannot unmarshal array into Go value of type map[string]interface {}]`,
		vars:   `["one", "two"]`,
	}, {
		tpl:    `{{ fromYamlArray . }}`,
		expect: `[error unmarshaling JSON: while decoding JSON: json: cannot unmarshal object into Go value of type []interface {}]`,
		vars:   `hello: world`,
	}, {
		// This should never result in a network lookup. Regression for #7955
		tpl:    `{{ lookup "v1" "Namespace" "" "unlikelynamespace99999999" }}`,
		expect: `map[]`,
		vars:   `["one", "two"]`,
	}}

	for _, tt := range tests {
		var b strings.Builder
		require.NoError(t, template.Must(template.New("test").Funcs(funcMap()).Parse(tt.tpl)).Execute(&b, tt.vars))
		assert.Equal(t, tt.expect, b.String(), tt.tpl)
	}

	loopMap := map[string]any{
		"foo": "bar",
	}
	loopMap["loop"] = []any{loopMap}

	mustFuncsTests := []struct {
		tpl    string
		expect any
		vars   any
	}{
		{
			tpl:  `{{ mustToYaml . }}`,
			vars: loopMap,
		}, {
			tpl:  `{{ mustToJson . }}`,
			vars: loopMap,
		}, {
			tpl:  `{{ mustToPrettyRawJson . }}`,
			vars: loopMap, // circular reference must panic
		}, {
			tpl:    `{{ mustToPrettyRawJson . }}`,
			expect: "{\n  \"foo\": \"bar\"\n}",
			vars:   map[string]any{"foo": "bar"},
		}, {
			tpl:    `{{ toPrettyRawJson . }}`,
			expect: "", // circular reference must swallow error and return ""
			vars:   loopMap,
		}, {
			tpl:    `{{ mustToDuration 30 }}`,
			expect: `30s`,
			vars:   nil,
		}, {
			tpl:    `{{ mustToDuration "1m30s" }}`,
			expect: `1m30s`,
			vars:   nil,
		}, {
			tpl:  `{{ mustToDuration "foo" }}`,
			vars: nil,
		}, {
			tpl:    `{{ toYaml . }}`,
			expect: "", // should return empty string and swallow error
			vars:   loopMap,
		}, {
			tpl:    `{{ toJson . }}`,
			expect: "", // should return empty string and swallow error
			vars:   loopMap,
		}, {
			tpl:  `{{ mustToToml . }}`,
			vars: map[int]string{1: "one"}, // non-string key is invalid in TOML
		}, {
			tpl:    `{{ mustToToml . }}`,
			expect: "foo = \"bar\"\n", // should succeed and return TOML string
			vars:   map[string]string{"foo": "bar"},
		},
	}

	for _, tt := range mustFuncsTests {
		var b strings.Builder
		err := template.Must(template.New("test").Funcs(funcMap()).Parse(tt.tpl)).Execute(&b, tt.vars)
		if tt.expect != nil {
			require.NoError(t, err)
			assert.Equal(t, tt.expect, b.String(), tt.tpl)
		} else {
			assert.Error(t, err)
		}
	}
}

func TestDurationHelpers(t *testing.T) {
	tests := []struct {
		name   string
		tpl    string
		vars   any
		expect string
	}{{
		name:   "durationSeconds parses duration string",
		tpl:    `{{ durationSeconds "1m30s" }}`,
		expect: `90`,
	}, {
		name:   "durationSeconds parses numeric string as seconds",
		tpl:    `{{ durationSeconds "2.5" }}`,
		expect: `2.5`,
	}, {
		name:   "durationSeconds trims whitespace around numeric string",
		tpl:    `{{ durationSeconds "  2.5  " }}`,
		expect: `2.5`,
	}, {
		name:   "durationSeconds int treated as seconds",
		tpl:    `{{ durationSeconds 2 }}`,
		expect: `2`,
	}, {
		name:   "durationSeconds float treated as seconds",
		tpl:    `{{ durationSeconds 2.5 }}`,
		expect: `2.5`,
	}, {
		name:   "durationSeconds uint treated as seconds",
		tpl:    `{{ durationSeconds . }}`,
		vars:   uint(2),
		expect: `2`,
	}, {
		name:   "durationSeconds time.Duration passthrough",
		tpl:    `{{ durationSeconds . }}`,
		vars:   1500 * time.Millisecond,
		expect: `1.5`,
	}, {
		name:   "invalid duration string returns 0",
		tpl:    `{{ durationSeconds "nope" }}`,
		expect: `0`,
	}, {
		name:   "empty duration string returns 0",
		tpl:    `{{ durationSeconds "" }}`,
		expect: `0`,
	}, {
		name:   "whitespace-only duration string returns 0",
		tpl:    `{{ durationSeconds "   " }}`,
		expect: `0`,
	}, {
		name:   "nil returns 0",
		tpl:    `{{ durationSeconds . }}`,
		vars:   nil,
		expect: `0`,
	}, {
		name:   "durationSeconds uint overflow returns 0",
		tpl:    `{{ durationSeconds . }}`,
		vars:   uint64(math.MaxInt64) + 1,
		expect: `0`,
	}, {
		name:   "durationSeconds int overflow returns 0",
		tpl:    `{{ durationSeconds . }}`,
		vars:   maxDurationSeconds + 1,
		expect: `0`,
	}, {
		name:   "durationSeconds int underflow returns 0",
		tpl:    `{{ durationSeconds . }}`,
		vars:   minDurationSeconds - 1,
		expect: `0`,
	}, {
		name:   "durationSeconds float overflow returns 0",
		tpl:    `{{ durationSeconds . }}`,
		vars:   maxDurationSecondsFloat + 0.5,
		expect: `0`,
	}, {
		name:   "durationSeconds float underflow returns 0",
		tpl:    `{{ durationSeconds . }}`,
		vars:   minDurationSecondsFloat - 0.5,
		expect: `0`,
	}, {
		name:   "durationSeconds NaN returns 0",
		tpl:    `{{ durationSeconds . }}`,
		vars:   math.NaN(),
		expect: `0`,
	}, {
		name:   "durationSeconds Inf returns 0",
		tpl:    `{{ durationSeconds . }}`,
		vars:   math.Inf(1),
		expect: `0`,
	}, {
		name:   "durationMilliseconds int seconds",
		tpl:    `{{ durationMilliseconds 2 }}`,
		expect: `2000`,
	}, {
		name:   "durationMilliseconds float seconds",
		tpl:    `{{ durationMilliseconds 1.5 }}`,
		expect: `1500`,
	}, {
		name:   "durationMicroseconds int seconds",
		tpl:    `{{ durationMicroseconds 2 }}`,
		expect: `2000000`,
	}, {
		name:   "durationNanoseconds int seconds",
		tpl:    `{{ durationNanoseconds 2 }}`,
		expect: `2000000000`,
	}, {
		name:   "durationMinutes parses duration string",
		tpl:    `{{ durationMinutes "90s" }}`,
		expect: `1.5`,
	}, {
		name:   "durationHours parses duration string",
		tpl:    `{{ durationHours "90m" }}`,
		expect: `1.5`,
	}, {
		name:   "durationDays parses duration string",
		tpl:    `{{ durationDays "36h" }}`,
		expect: `1.5`,
	}, {
		name:   "durationDays numeric seconds",
		tpl:    `{{ durationDays 86400 }}`,
		expect: `1`,
	}, {
		name:   "durationWeeks parses duration string",
		tpl:    `{{ durationWeeks "168h" }}`,
		expect: `1`,
	}, {
		name:   "durationWeeks parses fractional weeks",
		tpl:    `{{ durationWeeks "252h" }}`,
		expect: `1.5`,
	}, {
		name:   "durationRoundTo numeric seconds",
		tpl:    `{{ durationRoundTo 93 60 }}`, // 93s rounded to 60s = 120s
		expect: `2m0s`,
	}, {
		name:   "durationTruncateTo numeric seconds",
		tpl:    `{{ durationTruncateTo 93 60 }}`, // 93s truncated to 60s = 60s
		expect: `1m0s`,
	}, {
		name:   "durationRoundTo accepts duration-string multiplier",
		tpl:    `{{ durationRoundTo "93s" "1m" }}`,
		expect: `2m0s`,
	}, {
		name:   "durationTruncateTo accepts duration-string multiplier",
		tpl:    `{{ durationTruncateTo "93s" "1m" }}`,
		expect: `1m0s`,
	}, {
		name:   "durationRoundTo invalid m returns v unchanged",
		tpl:    `{{ durationRoundTo "93s" "nope" }}`,
		expect: `1m33s`,
	}, {
		name:   "durationTruncateTo invalid m returns v unchanged",
		tpl:    `{{ durationTruncateTo "93s" "nope" }}`,
		expect: `1m33s`,
	}, {
		name:   "durationRoundTo zero m returns v unchanged",
		tpl:    `{{ durationRoundTo "93s" 0 }}`,
		expect: `1m33s`,
	}, {
		name:   "durationTruncateTo negative m returns v unchanged",
		tpl:    `{{ durationTruncateTo "93s" -1 }}`,
		expect: `1m33s`,
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b strings.Builder
			require.NoError(t, template.Must(template.New("test").Funcs(funcMap()).Parse(tt.tpl)).Execute(&b, tt.vars), tt.tpl)
			assert.Equal(t, tt.expect, b.String(), tt.tpl)
		})
	}

	mustErrTests := []struct {
		name string
		tpl  string
		vars any
	}{
		{
			name: "mustToDuration invalid string",
			tpl:  `{{ mustToDuration "nope" }}`,
		}, {
			name: "mustToDuration empty string",
			tpl:  `{{ mustToDuration "" }}`,
		}, {
			name: "mustToDuration whitespace string",
			tpl:  `{{ mustToDuration "   " }}`,
		}, {
			name: "mustToDuration unsupported type",
			tpl:  `{{ mustToDuration . }}`,
			vars: []int{1, 2, 3},
		}, {
			name: "mustToDuration uint overflow",
			tpl:  `{{ mustToDuration . }}`,
			vars: uint64(math.MaxInt64) + 1,
		}, {
			name: "mustToDuration int overflow",
			tpl:  `{{ mustToDuration . }}`,
			vars: maxDurationSeconds + 1,
		}, {
			name: "mustToDuration int underflow",
			tpl:  `{{ mustToDuration . }}`,
			vars: minDurationSeconds - 1,
		}, {
			name: "mustToDuration float overflow",
			tpl:  `{{ mustToDuration . }}`,
			vars: maxDurationSecondsFloat + 0.5,
		}, {
			name: "mustToDuration float underflow",
			tpl:  `{{ mustToDuration . }}`,
			vars: minDurationSecondsFloat - 0.5,
		}, {
			name: "mustToDuration NaN",
			tpl:  `{{ mustToDuration . }}`,
			vars: math.NaN(),
		}, {
			name: "mustToDuration Inf",
			tpl:  `{{ mustToDuration . }}`,
			vars: math.Inf(-1),
		},
	}

	for _, tt := range mustErrTests {
		t.Run(tt.name, func(t *testing.T) {
			var b strings.Builder
			tmpl := template.Must(
				template.New("test").
					Funcs(funcMap()).
					Parse(tt.tpl),
			)
			require.Error(t, tmpl.Execute(&b, tt.vars), tt.tpl)
		})
	}
}

// This test to check a function provided by sprig is due to a change in a
// dependency of sprig. mergo in v0.3.9 changed the way it merges and only does
// public fields (i.e. those starting with a capital letter). This test, from
// sprig, fails in the new version. This is a behavior change for mergo that
// impacts sprig and Helm users. This test will help us to not update to a
// version of mergo (even accidentally) that causes a breaking change. See
// sprig changelog and notes for more details.
// Note, Go modules assume semver is never broken. So, there is no way to tell
// the tooling to not update to a minor or patch version. `go install` could
// be used to accidentally update mergo. This test and message should catch
// the problem and explain why it's happening.
func TestMerge(t *testing.T) {
	dict := map[string]any{
		"src2": map[string]any{
			"h": 10,
			"i": "i",
			"j": "j",
		},
		"src1": map[string]any{
			"a": 1,
			"b": 2,
			"d": map[string]any{
				"e": "four",
			},
			"g": []int{6, 7},
			"i": "aye",
			"j": "jay",
			"k": map[string]any{
				"l": false,
			},
		},
		"dst": map[string]any{
			"a": "one",
			"c": 3,
			"d": map[string]any{
				"f": 5,
			},
			"g": []int{8, 9},
			"i": "eye",
			"k": map[string]any{
				"l": true,
			},
		},
	}
	tpl := `{{merge .dst .src1 .src2}}`
	var b strings.Builder
	require.NoError(t, template.Must(template.New("test").Funcs(funcMap()).Parse(tpl)).Execute(&b, dict))

	expected := map[string]any{
		"a": "one", // key overridden
		"b": 2,     // merged from src1
		"c": 3,     // merged from dst
		"d": map[string]any{ // deep merge
			"e": "four",
			"f": 5,
		},
		"g": []int{8, 9}, // overridden - arrays are not merged
		"h": 10,          // merged from src2
		"i": "eye",       // overridden twice
		"j": "jay",       // overridden and merged
		"k": map[string]any{
			"l": true, // overridden
		},
	}
	assert.Equal(t, expected, dict["dst"])
}

// executeWithFuncs renders tpl with the functions charts get from funcMap.
func executeWithFuncs(t *testing.T, tpl string, vars any) (string, error) {
	t.Helper()
	parsed, err := template.New("test").Funcs(funcMap()).Parse(tpl)
	require.NoError(t, err, tpl)
	var b strings.Builder
	err = parsed.Execute(&b, vars)
	return b.String(), err
}

func TestHtpasswdBcrypt(t *testing.T) {
	tests := []struct {
		name     string
		tpl      string
		username string
		password string
	}{{
		name:     "no algorithm defaults to bcrypt",
		tpl:      `{{ htpasswd .Username .Password }}`,
		username: "myUser",
		password: "myPassword",
	}, {
		name:     "no algorithm with piped password",
		tpl:      `{{ .Password | htpasswd .Username }}`,
		username: "myUser",
		password: "myPassword",
	}, {
		name:     "explicit bcrypt",
		tpl:      `{{ htpasswd .Username .Password "bcrypt" }}`,
		username: "myUser",
		password: "myPassword",
	}, {
		name:     "bcrypt taken from a value",
		tpl:      `{{ htpasswd .Username .Password .Algorithm }}`,
		username: "myUser",
		password: "myPassword",
	}, {
		name:     "special characters",
		tpl:      `{{ htpasswd .Username .Password }}`,
		username: "special'o79Cv_*qFe,)<user",
		password: "special<j7+3p#6-.Jx2U:m8G;kGypassword",
	}, {
		name:     "non-ASCII password",
		tpl:      `{{ htpasswd .Username .Password "bcrypt" }}`,
		username: "myUser",
		password: "pässwörd-密码",
	}, {
		name:     "empty password",
		tpl:      `{{ htpasswd .Username .Password }}`,
		username: "myUser",
		password: "",
	}, {
		name:     "longest password bcrypt accepts",
		tpl:      `{{ htpasswd .Username .Password }}`,
		username: "myUser",
		password: strings.Repeat("a", 72),
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := executeWithFuncs(t, tt.tpl, map[string]any{
				"Username":  tt.username,
				"Password":  tt.password,
				"Algorithm": "bcrypt",
			})
			require.NoError(t, err)

			username, hash, found := strings.Cut(out, ":")
			require.True(t, found, "expected username:hash, got %q", out)
			assert.Equal(t, tt.username, username)
			require.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte(tt.password)))
			require.Error(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte("wrong-"+tt.password)))

			cost, err := bcrypt.Cost([]byte(hash))
			require.NoError(t, err)
			assert.Equal(t, bcrypt.DefaultCost, cost)
		})
	}
}

func TestHtpasswdBcryptIsSalted(t *testing.T) {
	for _, tpl := range []string{
		`{{ htpasswd "myUser" "myPassword" }}`,
		`{{ htpasswd "myUser" "myPassword" "bcrypt" }}`,
	} {
		first, err := executeWithFuncs(t, tpl, nil)
		require.NoError(t, err, tpl)
		second, err := executeWithFuncs(t, tpl, nil)
		require.NoError(t, err, tpl)
		assert.NotEqual(t, first, second, tpl)
	}
}

func TestHtpasswdSHA(t *testing.T) {
	tests := []struct {
		name   string
		tpl    string
		vars   any
		expect string
	}{{
		name:   "literal arguments",
		tpl:    `{{ htpasswd "myUser" "myPassword" "sha" }}`,
		expect: "myUser:{SHA}VBPuJHI7uixaa6LQGWx4s+5GKNE=",
	}, {
		name:   "arguments taken from values",
		tpl:    `{{ htpasswd .Username .Password .Algorithm }}`,
		vars:   map[string]any{"Username": "admin", "Password": "password", "Algorithm": "sha"},
		expect: "admin:{SHA}W6ph5Mm5Pz8GgiULbPgzG37mj9g=",
	}, {
		name:   "algorithm piped in as the last argument",
		tpl:    `{{ "sha" | htpasswd "admin" "password" }}`,
		expect: "admin:{SHA}W6ph5Mm5Pz8GgiULbPgzG37mj9g=",
	}, {
		name:   "empty password",
		tpl:    `{{ htpasswd "myUser" "" "sha" }}`,
		expect: "myUser:{SHA}2jmj7l5rSw0yVb/vlWAYkK/YBwk=",
	}, {
		name:   "password containing a colon",
		tpl:    `{{ htpasswd "myUser" "a:b" "sha" }}`,
		expect: "myUser:{SHA}3OptnM09ILoVSfbZtd3mB0IViII=",
	}, {
		name:   "password longer than bcrypt accepts",
		tpl:    `{{ htpasswd "myUser" . "sha" }}`,
		vars:   strings.Repeat("a", 73),
		expect: "myUser:{SHA}OcGxnWuBRhzwGiiVLMHhnHCpOFE=",
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := executeWithFuncs(t, tt.tpl, tt.vars)
			require.NoError(t, err)
			assert.Equal(t, tt.expect, out)

			again, err := executeWithFuncs(t, tt.tpl, tt.vars)
			require.NoError(t, err)
			assert.Equal(t, out, again, "sha output must be deterministic")
		})
	}
}

// Sprig's htpasswd reports a bad username or a bcrypt failure in its output
// instead of failing the template. Charts rely on templates that render today
// still rendering, so the replacement has to return the very same strings.
func TestHtpasswdMatchesSprig(t *testing.T) {
	sprigHtpasswd, ok := sprig.TxtFuncMap()["htpasswd"].(func(string, string) string)
	require.True(t, ok, "sprig htpasswd no longer takes a username and a password")

	tests := []struct {
		name     string
		username string
		password string
		expect   string
	}{{
		name:     "colon in username",
		username: "wrongus:er",
		password: "doesn'tmatter",
		expect:   "invalid username: wrongus:er",
	}, {
		name:     "password longer than bcrypt accepts",
		username: "myUser",
		password: strings.Repeat("a", 73),
		expect:   "myUser:failed to encrypt string with bcrypt: " + bcrypt.ErrPasswordTooLong.Error(),
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vars := map[string]any{"Username": tt.username, "Password": tt.password}
			require.Equal(t, tt.expect, sprigHtpasswd(tt.username, tt.password))

			for _, tpl := range []string{
				`{{ htpasswd .Username .Password }}`,
				`{{ .Password | htpasswd .Username }}`,
				`{{ htpasswd .Username .Password "bcrypt" }}`,
			} {
				out, err := executeWithFuncs(t, tpl, vars)
				require.NoError(t, err, tpl)
				assert.Equal(t, tt.expect, out, tpl)
			}
		})
	}

	t.Run("colon in username with sha", func(t *testing.T) {
		out, err := executeWithFuncs(t, `{{ htpasswd "wrongus:er" "doesn'tmatter" "sha" }}`, nil)
		require.NoError(t, err)
		assert.Equal(t, "invalid username: wrongus:er", out)
	})
}

func TestHtpasswdInvalidAlgorithm(t *testing.T) {
	const unsupported = `htpasswd: unsupported hash algorithm, expected "bcrypt" or "sha"`

	tests := []struct {
		name      string
		tpl       string
		vars      any
		expectErr string
		// secret is a value the template was given, as opposed to text in
		// the template itself, and must not show up in the error.
		secret string
	}{{
		name:      "unknown algorithm",
		tpl:       `{{ htpasswd "myUser" "myPassword" "rot13" }}`,
		expectErr: unsupported,
	}, {
		name:      "unknown algorithm taken from a value",
		tpl:       `{{ htpasswd "myUser" "myPassword" .Algorithm }}`,
		vars:      map[string]any{"Algorithm": "rot13-cipher"},
		expectErr: unsupported,
		secret:    "rot13-cipher",
	}, {
		name:      "apache md5 is not supported",
		tpl:       `{{ htpasswd "myUser" "myPassword" "apr1" }}`,
		expectErr: unsupported,
	}, {
		name:      "md5 is not supported",
		tpl:       `{{ htpasswd "myUser" "myPassword" "md5" }}`,
		expectErr: unsupported,
	}, {
		name:      "sha256 is not supported",
		tpl:       `{{ htpasswd "myUser" "myPassword" "sha256" }}`,
		expectErr: unsupported,
	}, {
		name:      "sha1 is not an alias for sha",
		tpl:       `{{ htpasswd "myUser" "myPassword" "sha1" }}`,
		expectErr: unsupported,
	}, {
		name:      "plain text is not supported",
		tpl:       `{{ htpasswd "myUser" "myPassword" "plain" }}`,
		expectErr: unsupported,
	}, {
		name:      "empty algorithm",
		tpl:       `{{ htpasswd "myUser" "myPassword" "" }}`,
		expectErr: unsupported,
	}, {
		name:      "empty algorithm taken from a value",
		tpl:       `{{ htpasswd "myUser" "myPassword" .Algorithm }}`,
		vars:      map[string]any{"Algorithm": ""},
		expectErr: unsupported,
	}, {
		name:      "upper case sha",
		tpl:       `{{ htpasswd "myUser" "myPassword" "SHA" }}`,
		expectErr: unsupported,
	}, {
		name:      "mixed case bcrypt",
		tpl:       `{{ htpasswd "myUser" "myPassword" "Bcrypt" }}`,
		expectErr: unsupported,
	}, {
		name:      "surrounding whitespace",
		tpl:       `{{ htpasswd "myUser" "myPassword" " sha " }}`,
		expectErr: unsupported,
	}, {
		name:      "unknown algorithm with invalid username",
		tpl:       `{{ htpasswd "wrongus:er" "myPassword" "md5" }}`,
		expectErr: unsupported,
	}, {
		name:      "piped password lands in the algorithm position",
		tpl:       `{{ .Password | htpasswd "myUser" "sha" }}`,
		vars:      map[string]any{"Password": "s3cr3t-pa55word"},
		expectErr: unsupported,
		secret:    "s3cr3t-pa55word",
	}, {
		name:      "two algorithms",
		tpl:       `{{ htpasswd "myUser" "myPassword" "sha" "bcrypt" }}`,
		expectErr: "htpasswd: expected at most one hash algorithm, got 2",
	}, {
		name:      "piped value after an algorithm pair",
		tpl:       `{{ "bcrypt" | htpasswd "myUser" "myPassword" "sha" "sha" }}`,
		expectErr: "htpasswd: expected at most one hash algorithm, got 3",
	}, {
		name:      "integer algorithm",
		tpl:       `{{ htpasswd "myUser" "myPassword" 5 }}`,
		expectErr: "expected string",
	}, {
		name:      "boolean algorithm",
		tpl:       `{{ htpasswd "myUser" "myPassword" true }}`,
		expectErr: "expected string",
	}, {
		name:      "list algorithm",
		tpl:       `{{ htpasswd "myUser" "myPassword" (list "sha") }}`,
		expectErr: "expected string",
	}, {
		name:      "algorithm missing from values",
		tpl:       `{{ htpasswd "myUser" "myPassword" .Algorithm }}`,
		vars:      map[string]any{},
		expectErr: "expected string",
	}, {
		name:      "password missing",
		tpl:       `{{ htpasswd "myUser" }}`,
		expectErr: "wrong number of args for htpasswd",
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := executeWithFuncs(t, tt.tpl, tt.vars)
			require.ErrorContains(t, err, tt.expectErr)
			assert.Empty(t, out, "nothing may be rendered when htpasswd fails")
			if tt.secret != "" {
				assert.NotContains(t, err.Error(), tt.secret)
			}
		})
	}
}

func TestHtpasswdRenderedByEngine(t *testing.T) {
	render := func(t *testing.T, algorithm string, templates map[string]string) (map[string]string, error) {
		t.Helper()
		c := &chart.Chart{Metadata: &chart.Metadata{Name: "moby", Version: "1.2.3"}}
		modTime := time.Now()
		for name, data := range templates {
			c.Templates = append(c.Templates, &common.File{Name: name, ModTime: modTime, Data: []byte(data)})
		}
		vals, err := util.CoalesceValues(c, map[string]any{
			"Values": map[string]any{
				"username":  "admin",
				"password":  "password",
				"algorithm": algorithm,
			},
		})
		require.NoError(t, err)
		return new(Engine).RenderWithContext(t.Context(), c, vals)
	}

	t.Run("supported algorithms", func(t *testing.T) {
		out, err := render(t, "sha", map[string]string{
			"templates/default": `{{ htpasswd .Values.username .Values.password }}`,
			"templates/piped":   `{{ .Values.password | htpasswd .Values.username }}`,
			"templates/sha":     `{{ htpasswd .Values.username .Values.password .Values.algorithm }}`,
		})
		require.NoError(t, err)

		assert.Equal(t, "admin:{SHA}W6ph5Mm5Pz8GgiULbPgzG37mj9g=", out["moby/templates/sha"])
		for _, name := range []string{"moby/templates/default", "moby/templates/piped"} {
			username, hash, found := strings.Cut(out[name], ":")
			require.True(t, found, "expected username:hash in %s, got %q", name, out[name])
			assert.Equal(t, "admin", username, name)
			require.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte("password")), name)
		}
	})

	t.Run("unsupported algorithm fails the render", func(t *testing.T) {
		_, err := render(t, "md5", map[string]string{
			"templates/secret": `{{ htpasswd .Values.username .Values.password .Values.algorithm }}`,
		})
		require.ErrorContains(t, err, "htpasswd: unsupported hash algorithm")
	})
}
