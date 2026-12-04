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
	"flag"
	"strings"
	"testing"
)

func TestFlagsFromEnv(t *testing.T) {
	fs := flag.NewFlagSet("manager", flag.ContinueOnError)
	writes := fs.Bool("enable-writes", false, "")
	mode := fs.String("webhook-default-mode", "warn", "")
	ns := fs.String("operator-namespace", "", "")
	env := map[string]string{
		"ALERT_OPERATOR_ENABLE_WRITES":        "true",
		"ALERT_OPERATOR_WEBHOOK_DEFAULT_MODE": "enforce",
		"ALERT_OPERATOR_OPERATOR_NAMESPACE":   "from-env",
	}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	if err := fs.Parse([]string{"--operator-namespace=from-args"}); err != nil {
		t.Fatal(err)
	}
	got, err := flagsFromEnv(fs, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if !*writes || *mode != "enforce" {
		t.Errorf("environment not applied: writes %v, mode %q", *writes, *mode)
	}
	if *ns != "from-args" {
		t.Errorf("the command line must win over the environment, got %q", *ns)
	}
	if len(got) != 2 || got[0].Flag != "--enable-writes" || got[0].Env != "ALERT_OPERATOR_ENABLE_WRITES" {
		t.Errorf("settings reported: %+v", got)
	}

	env = map[string]string{"ALERT_OPERATOR_ENABLE_WRITES": "maybe"}
	fs = flag.NewFlagSet("manager", flag.ContinueOnError)
	fs.Bool("enable-writes", false, "")
	_ = fs.Parse(nil)
	if _, err := flagsFromEnv(fs, lookup); err == nil || !strings.Contains(err.Error(), "ALERT_OPERATOR_ENABLE_WRITES") {
		t.Errorf("an invalid value must be refused naming the variable, got %v", err)
	}
}
