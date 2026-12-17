package config

import (
	"bufio"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/caarlos0/env/v11"
)

// exampleVar matches a set or commented-out variable in .env.example, with its
// value.
var exampleVar = regexp.MustCompile(`^(#?)([A-Z][A-Z0-9_]*)=(.*)$`)

// docsRow matches a row of a configuration table of the docs: the variable
// and its default.
var docsRow = regexp.MustCompile("^\\| `([A-Z][A-Z0-9_]*)` \\| ([^|]+) \\|")

// TestEnvExampleListsEveryVariable keeps .env.example in step with Config and
// WorkerConfig. A commented-out line shows the default where there is one.
func TestEnvExampleListsEveryVariable(t *testing.T) {
	t.Parallel()

	params := fieldParams(t)

	f, err := os.Open("../../.env.example")
	if err != nil {
		t.Fatalf("open .env.example: %v", err)
	}

	defer func() { _ = f.Close() }()

	var listed []string

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		m := exampleVar.FindStringSubmatch(scanner.Text())
		if m == nil {
			continue
		}

		commented, key, value := m[1] == "#", m[2], m[3]
		listed = append(listed, key)

		if p, ok := params[key]; ok && commented && value != "" && p.HasDefaultValue && value != p.DefaultValue {
			t.Errorf(".env.example shows %s=%s, but its default is %q", key, value, p.DefaultValue)
		}
	}

	if err := scanner.Err(); err != nil {
		t.Fatalf("read .env.example: %v", err)
	}

	for key := range params {
		if !slices.Contains(listed, key) {
			t.Errorf(".env.example lacks %s", key)
		}
	}

	for _, key := range listed {
		if _, ok := params[key]; !ok && !strings.HasPrefix(key, "TEST_") {
			t.Errorf(".env.example lists %s, which neither Config nor WorkerConfig reads", key)
		}
	}
}

// envDocs is the docs page that documents every variable.
const envDocs = "../../docs/configuration/environment.md"

// TestDocsDocumentEveryVariable keeps the configuration tables of the docs in
// step with Config and WorkerConfig: one row per variable, with its default,
// "required" for a required one, and no other default in code formatting.
func TestDocsDocumentEveryVariable(t *testing.T) {
	t.Parallel()

	params := fieldParams(t)
	defaults := docsDefaults(t)

	for key, p := range params {
		got, ok := defaults[key]

		switch {
		case !ok:
			t.Errorf("%s lacks %s", envDocs, key)
		case p.HasDefaultValue:
			if want := "`" + p.DefaultValue + "`"; got != want {
				t.Errorf("%s gives %s the default %s, want %s", envDocs, key, got, want)
			}
		case p.Required:
			if got != "required" {
				t.Errorf("%s gives %s the default %s, want required", envDocs, key, got)
			}
		case strings.HasPrefix(got, "`"):
			t.Errorf("%s gives %s the default %s, which the configuration doesn't have", envDocs, key, got)
		}
	}

	for key := range defaults {
		if _, ok := params[key]; !ok {
			t.Errorf("%s documents %s, which neither Config nor WorkerConfig reads", envDocs, key)
		}
	}
}

// fieldParams are the variables of the API's and the worker's configuration
// by name. They share some structs, so a variable both read must agree.
func fieldParams(t *testing.T) map[string]env.FieldParams {
	t.Helper()

	api, err := env.GetFieldParams(&Config{})
	if err != nil {
		t.Fatalf("field params of Config: %v", err)
	}

	worker, err := env.GetFieldParams(&WorkerConfig{})
	if err != nil {
		t.Fatalf("field params of WorkerConfig: %v", err)
	}

	params := make(map[string]env.FieldParams, len(api)+len(worker))
	for _, p := range slices.Concat(api, worker) {
		if q, dup := params[p.Key]; dup && (q.DefaultValue != p.DefaultValue || q.HasDefaultValue != p.HasDefaultValue) {
			t.Errorf("Config and WorkerConfig disagree on the default of %s", p.Key)
		}

		params[p.Key] = p
	}

	return params
}

// docsDefaults reads the default column of the tables of envDocs, by
// variable.
func docsDefaults(t *testing.T) map[string]string {
	t.Helper()

	f, err := os.Open(envDocs)
	if err != nil {
		t.Fatalf("open %s: %v", envDocs, err)
	}

	defer func() { _ = f.Close() }()

	defaults := map[string]string{}

	scanner := bufio.NewScanner(f)
	scanner.Buffer(nil, 1<<20)

	for scanner.Scan() {
		m := docsRow.FindStringSubmatch(scanner.Text())
		if m == nil {
			continue
		}

		if _, dup := defaults[m[1]]; dup {
			t.Errorf("%s documents %s twice", envDocs, m[1])
		}

		defaults[m[1]] = strings.TrimSpace(m[2])
	}

	if err := scanner.Err(); err != nil {
		t.Fatalf("read %s: %v", envDocs, err)
	}

	if len(defaults) == 0 {
		t.Fatalf("%s has no configuration table", envDocs)
	}

	return defaults
}
