package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHeadingSlugsMatchPython(t *testing.T) {
	cases := []string{"First _one_ _two_", "__Bold__ and _emphasis_", "name_", "_name", "foo_bar_baz", "A &amp; B", "[Linked][ref] and ![image](x)", "Γειά σου κόσμε", "Emoji 😺 and text", "one\ttwo", "x _a_!_b_"}
	script, err := filepath.Abs("../../../scripts/validate-docs.py")
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	harness := `import json, runpy, sys
module = runpy.run_path(sys.argv[1])
json.dump([module['_slugify_heading'](x) for x in json.load(sys.stdin)], sys.stdout)`
	cmd := exec.Command("python3", "-c", harness, script)
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var expected []string
	if err := json.Unmarshal(output, &expected); err != nil {
		t.Fatal(err)
	}
	for i, heading := range cases {
		if got := slug(heading); got != expected[i] {
			t.Errorf("heading %q: Go=%q Python=%q", heading, got, expected[i])
		}
	}
}

func TestDifferentialFixtures(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "validator")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	fixture := filepath.Join(root, "repo")
	write := func(path, content string) {
		t.Helper()
		full := filepath.Join(fixture, path)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var mapText, ci strings.Builder
	for _, command := range commands {
		fmt.Fprintln(&ci, "run:", command)
	}
	workflows := map[string]string{"ci.yml": ci.String()}
	for _, pair := range workflowScripts {
		workflow, script := ".github/workflows/"+pair[0], "scripts/"+pair[1]
		workflows[pair[0]] += "run: python3 " + script + "\n"
		write(script, "")
		fmt.Fprintf(&mapText, "<!-- ci-script-map: workflow=%s script=%s -->\n", workflow, script)
	}
	for name, content := range workflows {
		write(".github/workflows/"+name, content)
	}
	write(".githooks/pre-commit", strings.Join(hookCommands, "\n"))
	for _, doc := range docs {
		content := "> Last reviewed: 2026-12-13\n\n# Doc\n"
		if doc == "README.md" || doc == "CONTRIBUTING.md" {
			content += strings.Join(commands, "\n") + "\n"
		}
		if doc == "docs/reference/ci-workflow-map.md" {
			content += mapText.String()
		}
		write(doc, content)
	}
	script, err := filepath.Abs("../../../scripts/validate-docs.py")
	if err != nil {
		t.Fatal(err)
	}
	compare := func() {
		t.Helper()
		args := []string{"--root", fixture, "--today", "2026-12-13"}
		invoke := func(name string, args ...string) ([]byte, []byte, int) {
			t.Helper()
			cmd := exec.Command(name, args...)
			var out, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &stderr
			err := cmd.Run()
			code := 0
			if err != nil {
				if e, ok := err.(*exec.ExitError); ok {
					code = e.ExitCode()
				} else {
					t.Fatal(err)
				}
			}
			return out.Bytes(), stderr.Bytes(), code
		}
		a, b, c := invoke("python3", append([]string{script}, args...)...)
		x, y, z := invoke(bin, args...)
		if c != z || !bytes.Equal(a, x) || !bytes.Equal(b, y) {
			t.Errorf("Python=(%d,%q,%q) Go=(%d,%q,%q)", c, a, b, z, x, y)
		}
	}
	compare()
	write("README.md", "> Last reviewed: 2020-01-01\n"+strings.Join(commands, "\n")+"\n[missing](missing.md)\n[bad](CONTRIBUTING.md#absent)\n")
	compare()
	write("CONTRIBUTING.md", "> Last reviewed: 2026-12-13\n"+strings.Join(commands, "\n")+"\n## Example\n## Example\n~~~text\n## Fake\n~~~\n")
	write("README.md", "> Last reviewed: 2026-12-13\n"+strings.Join(commands, "\n")+"\n[second](CONTRIBUTING.md#example-1)\n[fake](CONTRIBUTING.md#fake)\n")
	compare()
	write(".github/workflows/extra.yml", "run: python scripts/new-check.py\n")
	compare()
}

func TestExistingPythonFixturesAgainstGo(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "validator")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	script, err := filepath.Abs("../../../tests/test_validate_docs.py")
	if err != nil {
		t.Fatal(err)
	}
	harness := `import importlib.util, subprocess, sys, unittest
spec = importlib.util.spec_from_file_location('fixture_suite', sys.argv[1])
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
def go_findings(self, *, today=None, review_window_days=None):
    args = [sys.argv[2], '--root', str(self.root)]
    if today is not None:
        args += ['--today', today.isoformat()]
    if review_window_days is not None:
        args += ['--review-window', str(review_window_days)]
    result = subprocess.run(args, capture_output=True, text=True, check=False)
    if result.returncode not in (0, 1) or result.stderr:
        raise AssertionError(f'validator failed: {result.returncode} {result.stderr}')
    lines = result.stdout.splitlines()
    if lines == ['validate-docs: PASS - docs and gates agree']:
        return []
    if not lines or lines[0] != 'validate-docs: FAIL':
        raise AssertionError(f'unexpected validator output: {result.stdout}')
    return [line.removeprefix('  - ') for line in lines[1:]]
module.ValidatorFixture.run_findings = go_findings
suite = unittest.defaultTestLoader.loadTestsFromTestCase(module.FindingsTest)
sys.exit(not unittest.TextTestRunner().run(suite).wasSuccessful())`
	cmd := exec.Command("python3", "-c", harness, script, bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Python fixture suite against Go: %v\n%s", err, out)
	}
}
