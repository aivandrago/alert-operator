/*
Copyright 2026.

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

package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// flags10 are the flags of hsalert lint in 1.0. Within 1.x none is removed or renamed, and the
// exit codes keep their meaning (docs/compatibility.md): CI pipelines call the CLI.
var flags10 = []string{
	"team-from", "require-runbook", "severities", "prometheus", "namespace", "namespace-labels",
	"prometheus-url", "bearer-token-file", "timeout", "format", "strict",
}

func TestLintFlagsAndExitCodesOfOneZero(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"lint", "-h"}, &out, &errOut); code != 0 {
		t.Fatalf("lint -h: exit %d", code)
	}
	for _, f := range flags10 {
		if !strings.Contains(errOut.String(), "  -"+f+" ") && !strings.Contains(errOut.String(), "  -"+f+"\n") {
			t.Errorf("flag --%s of 1.0 is gone:\n%s", f, errOut.String())
		}
	}

	testdata := filepath.Join("..", "..", "test", "e2e", "testdata")
	for _, c := range []struct {
		name string
		args []string
		want int
	}{
		{"no problem", []string{"lint", filepath.Join(testdata, "good-rule.yaml")}, 0},
		{"a blocking problem", []string{"lint", filepath.Join(testdata, "bad-rule.yaml")}, 1},
		{"a blocking problem, json", []string{"lint", "--format", "json", filepath.Join(testdata, "bad-rule.yaml")}, 1},
		{"a blocking problem, github", []string{"lint", "--format", "github", filepath.Join(testdata, "bad-rule.yaml")}, 1},
		{"strict, no problem", []string{"lint", "--strict", filepath.Join(testdata, "good-rule.yaml")}, 0},
		{"no file given", []string{"lint"}, 2},
		{"a file that does not exist", []string{"lint", filepath.Join(t.TempDir(), "missing.yaml")}, 2},
		{"an unknown flag", []string{"lint", "--no-such-flag", "x.yaml"}, 2},
		{"an unknown command", []string{"frobnicate"}, 2},
	} {
		out.Reset()
		errOut.Reset()
		if code := run(c.args, &out, &errOut); code != c.want {
			t.Errorf("%s: exit %d, want %d\n%s%s", c.name, code, c.want, out.String(), errOut.String())
		}
		switch {
		case strings.HasSuffix(c.name, ", json") && !json.Valid(out.Bytes()):
			t.Errorf("%s: not JSON:\n%s", c.name, out.String())
		case strings.HasSuffix(c.name, ", github") && !strings.Contains(out.String(), "::error "):
			t.Errorf("%s: no workflow annotation:\n%s", c.name, out.String())
		}
	}
}
