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

// Package compat holds the operator to the promises of docs/compatibility.md that are not the
// CRD schema (test/crd holds that one): the metric names and labels, the finding codes and the
// Helm values of 1.0 stay, within 1.x.
package compat

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/yaml"

	alertsv1 "hypersurgery.dev/alert-operator/api/v1"
	"hypersurgery.dev/alert-operator/internal/crdversions"
	"hypersurgery.dev/alert-operator/internal/metrics"
	"hypersurgery.dev/alert-operator/internal/webhook"
)

// metrics10 are the metrics of 1.0 and their labels. Within 1.x none is removed or renamed and
// none loses or renames a label; new metrics may appear. Adding a label to a metric of this list
// also breaks it: every aggregation that does not name the new label splits.
var metrics10 = map[string][]string{
	"hs_alert_rules":                                     {"scope", "team", "namespace", "loaded"},
	"hs_alert_rule_findings":                             {"scope", "namespace", "team", "alertname", "finding", "severity"},
	"hs_alert_rule_activations":                          {"scope", "namespace", "team", "alertname"},
	"hs_alert_rule_firing_fraction":                      {"scope", "namespace", "team", "alertname"},
	"hs_alert_scope_effective_window_seconds":            {"scope"},
	"hs_alert_scope_sync_duration_seconds":               {"scope"},
	"hs_alert_scope_last_sync_timestamp_seconds":         {"scope"},
	"hs_alert_query_total":                               {"scope", "target", "result"},
	"hs_alert_query_budget_exhausted_total":              {"scope"},
	"hs_alert_webhook_reviews_total":                     {"mode", "result"},
	"hs_alert_webhook_review_duration_seconds":           {},
	"hs_alert_silence_writes_total":                      {"scope", "action", "result"},
	"hs_alert_silences":                                  {"scope", "state"},
	"hs_alert_crd_stored_versions":                       {"kind", "version"},
	"hs_alert_storage_migration_rewritten_objects_total": {"kind"},
}

// findings10 are the finding codes of 1.0. Within 1.x none is removed or renamed; new ones may
// appear (a consumer must ignore codes it does not know, docs/compatibility.md).
var findings10 = []alertsv1.FindingType{
	"NotLoaded", "LoadError", "DeadQuery", "NeverFired", "Noisy", "Flapping", "AlwaysSilenced",
	"Unowned", "NoRunbook", "NoSeverity",
}

var descRE = regexp.MustCompile(`fqName: "([^"]+)".*variableLabels: \{([^}]*)\}`)

// described returns every metric the operator serves, with its variable labels, sorted.
func described(t *testing.T) map[string][]string {
	t.Helper()
	all := slices.Concat(metrics.Collectors(), webhook.Collectors(), crdversions.Collectors())
	got := map[string][]string{}
	for _, c := range all {
		ch := make(chan *prometheus.Desc, 16)
		go func() { c.Describe(ch); close(ch) }()
		for d := range ch {
			m := descRE.FindStringSubmatch(d.String())
			if m == nil {
				t.Fatalf("cannot read %s", d)
			}
			labels := []string{}
			for l := range strings.SplitSeq(m[2], ",") {
				if l = strings.TrimSpace(l); l != "" {
					labels = append(labels, l)
				}
			}
			slices.Sort(labels)
			got[m[1]] = labels
		}
	}
	return got
}

func sorted(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return s
}

func TestMetricsOfOneZeroStay(t *testing.T) {
	got := described(t)
	for name, labels := range metrics10 {
		have, ok := got[name]
		if !ok {
			t.Errorf("metric %s of 1.0 is gone", name)
			continue
		}
		if !slices.Equal(have, sorted(labels)) {
			t.Errorf("metric %s: labels %v, 1.0 has %v", name, have, sorted(labels))
		}
	}
}

// docRow is a row of the table in docs/metrics.md: | `name` | type | labels | meaning |.
var docRow = regexp.MustCompile("^\\| `(hs_alert_[a-z_]+)` \\| [a-z]+ \\| ([^|]+) \\|")

func TestMetricsDocMatchesTheCode(t *testing.T) {
	b, err := os.ReadFile("../../docs/metrics.md")
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string][]string{}
	var previous []string
	for line := range strings.SplitSeq(string(b), "\n") {
		m := docRow.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		labels := []string{}
		switch cell := strings.TrimSpace(m[2]); cell {
		case "-":
		case "same":
			labels = previous
		default:
			for l := range strings.SplitSeq(cell, ",") {
				labels = append(labels, strings.Trim(strings.TrimSpace(l), "`"))
			}
		}
		previous = labels
		documented[m[1]] = sorted(labels)
	}
	got := described(t)
	for name, labels := range got {
		if doc, ok := documented[name]; !ok {
			t.Errorf("metric %s is not in docs/metrics.md", name)
		} else if !slices.Equal(doc, labels) {
			t.Errorf("docs/metrics.md: %s has labels %v, the code %v", name, doc, labels)
		}
	}
	for name := range documented {
		if _, ok := got[name]; !ok {
			t.Errorf("docs/metrics.md lists %s, which the operator does not serve", name)
		}
	}
}

func TestFindingsOfOneZeroStay(t *testing.T) {
	// The enum of the CRD, which test/crd holds to only grow, comes from this marker; the
	// constants are what the operator writes.
	b, err := os.ReadFile("../../api/v1/alertrule_types.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^// \+kubebuilder:validation:Enum=(NotLoaded;[A-Za-z;]+)$`).FindSubmatch(b)
	if m == nil {
		t.Fatal("no enum marker for FindingType in api/v1/alertrule_types.go")
	}
	enum := strings.Split(string(m[1]), ";")
	for _, f := range findings10 {
		if !slices.Contains(enum, string(f)) {
			t.Errorf("finding %s of 1.0 is not in the FindingType enum", f)
		}
		if !strings.Contains(string(b), `FindingType = "`+string(f)+`"`) {
			t.Errorf("finding %s of 1.0 has no constant", f)
		}
	}
	doc, err := os.ReadFile("../../docs/findings.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range enum {
		if !strings.Contains(string(doc), "\n## "+f+"\n") {
			t.Errorf("finding %s is not in docs/findings.md", f)
		}
	}
}

// TestValuesOfOneZeroStay checks that every value of the 1.0 chart is still a value of this
// chart, so `helm upgrade --reuse-values` and the values files people keep go on working. A
// value may gain keys, and new values may appear.
func TestValuesOfOneZeroStay(t *testing.T) {
	read := func(path string) map[string]any {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := yaml.Unmarshal(b, &v); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return v
	}
	old := read("testdata/values-1.0.yaml")
	now := read("../../charts/alert-operator/values.yaml")
	var walk func(prefix string, o, n map[string]any)
	walk = func(prefix string, o, n map[string]any) {
		for k, ov := range o {
			nv, ok := n[k]
			if !ok {
				t.Errorf("value %s%s of the 1.0 chart is gone", prefix, k)
				continue
			}
			om, oIsMap := ov.(map[string]any)
			if !oIsMap {
				continue
			}
			// An empty map in 1.0 (e.g. podAnnotations: {}) is a free-form value.
			if len(om) == 0 {
				continue
			}
			nm, nIsMap := nv.(map[string]any)
			if !nIsMap {
				t.Errorf("value %s%s was a map in the 1.0 chart and is not now", prefix, k)
				continue
			}
			walk(prefix+k+".", om, nm)
		}
	}
	walk("", old, now)
}
