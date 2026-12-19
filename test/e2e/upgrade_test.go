//go:build e2e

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

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	alertsv1 "hypersurgery.dev/alert-operator/api/v1"
)

// The upgrade a user makes (docs/upgrade.md): the published chart of the previous release, with
// a scope, the fixtures' rules and an AlertSilence written to Alertmanager, then the CRDs and
// the chart of the build under test. Afterwards the operator must carry on as if nothing had
// happened, with everything stored at v1.

const (
	// publishedRepo is where released charts are published.
	publishedRepo = "https://charts.hypersurgery.dev"
)

var ownCRDs = []string{
	"alertscopes.alerts.hypersurgery.dev",
	"alertrules.alerts.hypersurgery.dev",
	"alertsilences.alerts.hypersurgery.dev",
}

// storedVersions lists each CRD's status.storedVersions.
func storedVersions(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, crd := range ownCRDs {
		out[crd] = strings.TrimSpace(kubectl(t, "get", "crd", crd, "-o", "jsonpath={.status.storedVersions}"))
	}
	return out
}

type ruleSnapshot struct {
	name, uid, identity, findings string
}

// snapshotRules reads every AlertRule, by namespace/name.
func snapshotRules(t *testing.T) map[string]ruleSnapshot {
	t.Helper()
	list := &alertsv1.AlertRuleList{}
	if err := json.Unmarshal([]byte(kubectl(t, "get", "alertrules", "-A", "-o", "json")), list); err != nil {
		t.Fatal(err)
	}
	out := map[string]ruleSnapshot{}
	for _, r := range list.Items {
		out[r.Namespace+"/"+r.Name] = ruleSnapshot{name: r.Spec.Source.Alert, uid: string(r.UID),
			identity: r.Status.Identity, findings: r.Status.FindingsSummary}
	}
	return out
}

func lastSync(t *testing.T) time.Time {
	t.Helper()
	out := strings.TrimSpace(kubectl(t, "get", "alertscope", "main", "-o", "jsonpath={.status.lastSync}"))
	ts, _ := time.Parse(time.RFC3339, out)
	return ts
}

// operatorSilences are the silences in Alertmanager the operator wrote for an AlertSilence.
func operatorSilences(t *testing.T, ns, name string) []amSilence {
	t.Helper()
	var out []amSilence
	for _, s := range amSilences(t) {
		if s.CreatedBy == "alert-operator" && s.Status.State == "active" &&
			strings.HasPrefix(s.Comment, "[alert-operator "+ns+"/"+name+" uid=") {
			out = append(out, s)
		}
	}
	return out
}

func TestUpgrade(t *testing.T) {
	cluster := os.Getenv("KIND_CLUSTER")
	if cluster == "" {
		t.Skip("KIND_CLUSTER is not set: run make test-e2e")
	}
	from := os.Getenv("UPGRADE_FROM")
	if from == "" {
		t.Fatal("UPGRADE_FROM is not set: the published release to upgrade from, UPGRADE_FROM in the Makefile")
	}
	helm := tool("helm", "HELM")
	k := tool("kubectl", "KUBECTL")
	image := loadImage(t, cluster)
	installStack(t, helm)

	t.Log("Removing what an earlier test installed: objects, the operator, its CRDs")
	_, _ = runErr(k, "delete", "alertsilences", "--all", "-A", "--timeout", "2m")
	_, _ = runErr(k, "delete", "alertscopes", "--all", "--timeout", "2m")
	_, _ = runErr(helm, "uninstall", release, "--namespace", operatorNS, "--wait", "--timeout", "3m")
	kubectl(t, append([]string{"delete", "crd", "--ignore-not-found", "--timeout", "3m"}, ownCRDs...)...)

	defer func() {
		if t.Failed() {
			out, _ := runErr(k, "logs", "-n", operatorNS, "deployment/"+release, "--tail=300")
			t.Logf("operator logs:\n%s", out)
		}
	}()

	values := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(values, fmt.Appendf(nil, `replicaCount: 1
writes:
  enabled: true
webhook:
  enabled: true
  certificate:
    certManager: false
scope:
  create: true
  name: main
  spec:
    prometheus:
      url: http://prometheus-operated.monitoring.svc:9090
      resourceRef: { namespace: monitoring, name: %s }
    alertmanager:
      url: http://alertmanager-operated.monitoring.svc:9093
    quality:
      window: 1h
      resyncInterval: 1m
      noisy: { firingsAbove: 3 }
      flapping: { activationsPerDayAbove: 1, medianDurationBelow: 10m }
      alwaysSilenced: { silencedFractionAbove: 0.5 }
    silences:
      mode: Apply
`, promResource), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Logf("Installing the published chart %s, image ghcr.io/aivandrago/alert-operator:%s", from, from)
	run(t, helm, "install", release, "alert-operator", "--repo", publishedRepo, "--version", from,
		"--namespace", operatorNS, "--create-namespace", "-f", values, "--wait", "--timeout", "5m")
	if v := strings.TrimSpace(kubectl(t, "get", "deployment", release, "-n", operatorNS,
		"-o", "jsonpath={.spec.template.spec.containers[0].image}")); v != "ghcr.io/aivandrago/alert-operator:"+from {
		t.Fatalf("the published chart runs %s", v)
	}
	// A 0.x release stores v1alpha1 and the upgrade migrates it; from 1.0 on, storage is v1 already
	// and there is nothing to migrate.
	fromZero := strings.HasPrefix(from, "0.")
	wantBefore := `["v1"]`
	if fromZero {
		wantBefore = `["v1alpha1"]`
	}
	for crd, v := range storedVersions(t) {
		if v != wantBefore {
			t.Fatalf("%s: storedVersions %s before the upgrade, want %s", crd, v, wantBefore)
		}
	}

	// DemoSilenced is AlwaysSilenced through a silence a person made; TestE2E makes it, and a
	// run of this test alone makes its own.
	human := false
	for _, s := range amSilences(t) {
		human = human || (s.CreatedBy == "e2e" && s.Status.State == "active")
	}
	if !human {
		silence, _ := json.Marshal(map[string]any{
			"matchers":  []map[string]any{{"name": "alertname", "value": "DemoSilenced", "isRegex": false, "isEqual": true}},
			"startsAt":  time.Now().UTC().Format(time.RFC3339),
			"endsAt":    time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339),
			"createdBy": "e2e", "comment": "made by the test, not by the operator",
		})
		curl(t, "create-silence", "-X", "POST", "-H", "Content-Type: application/json", "-d", string(silence),
			"http://alertmanager-operated.monitoring.svc:9093/api/v2/silences")
	}

	t.Log("Waiting for the verdicts of " + from)
	waitVerdicts(t)
	kubectl(t, "label", "namespace", "team-b", "alerts.hypersurgery.dev/validation=enforce", "--overwrite")
	t.Log("An AlertSilence, written to Alertmanager by " + from)
	applyYAML(t, strings.Replace(silenceDoc("team-a", "upgrade", "DemoDead", "duration: 2h", false),
		"alerts.hypersurgery.dev/v1\n", "alerts.hypersurgery.dev/v1alpha1\n", 1))
	waitSilenceState(t, "team-a", "upgrade", "Active", 3*time.Minute)
	silenceID := silenceField(t, "team-a", "upgrade", ".status.silenceID")
	silenceUID := strings.TrimSpace(kubectl(t, "get", "alertsilence", "upgrade", "-n", "team-a", "-o", "jsonpath={.metadata.uid}"))
	if got := operatorSilences(t, "team-a", "upgrade"); len(got) != 1 || got[0].ID != silenceID {
		t.Fatalf("before the upgrade: silences in Alertmanager %+v, want one with ID %s", got, silenceID)
	}
	before := snapshotRules(t)
	scopeUID := strings.TrimSpace(kubectl(t, "get", "alertscope", "main", "-o", "jsonpath={.metadata.uid}"))

	t.Log("Upgrading: the CRDs first (Helm does not upgrade them), then the chart")
	kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "charts/alert-operator/crds/")
	upgradeStarted := time.Now()
	run(t, helm, "upgrade", release, "charts/alert-operator", "--namespace", operatorNS, "-f", values,
		"--set", "image.repository=example.com/alert-operator", "--set", "image.tag="+strings.TrimPrefix(image, "example.com/alert-operator:"),
		"--set", "image.pullPolicy=IfNotPresent", "--wait", "--timeout", "5m")
	kubectl(t, "rollout", "status", "deployment/"+release, "-n", operatorNS, "--timeout", "3m")

	t.Log("The operator moves every object to v1 storage and trims storedVersions")
	waitFor(t, 3*time.Minute, func() bool {
		for _, v := range storedVersions(t) {
			if v != `["v1"]` {
				return false
			}
		}
		return true
	})
	for _, kind := range []string{"alertscopes", "alertrules", "alertsilences"} {
		out := kubectl(t, "get", kind+".v1.alerts.hypersurgery.dev", "-A", "-o", "jsonpath={.items[*].apiVersion}")
		for v := range strings.FieldsSeq(out) {
			if v != "alerts.hypersurgery.dev/v1" {
				t.Errorf("%s read as %s", kind, v)
			}
		}
	}
	if events := kubectl(t, "get", "events", "-A", "--field-selector", "reason=StorageVersionMigrated", "-o", "name"); fromZero && strings.TrimSpace(events) == "" {
		t.Error("no StorageVersionMigrated event")
	}

	t.Log("Waiting for a sync of the upgraded operator")
	waitFor(t, 4*time.Minute, func() bool { return lastSync(t).After(upgradeStarted) })
	waitVerdicts(t)

	t.Log("The same AlertRule objects, with the same identities and findings")
	after := snapshotRules(t)
	if len(after) != len(before) {
		t.Errorf("%d AlertRules before the upgrade, %d after", len(before), len(after))
	}
	for key, b := range before {
		a, ok := after[key]
		switch {
		case !ok:
			t.Errorf("AlertRule %s is gone", key)
		case a.uid != b.uid:
			t.Errorf("AlertRule %s was recreated: uid %s became %s", key, b.uid, a.uid)
		case a.identity != b.identity:
			t.Errorf("AlertRule %s: identity %s became %s", key, b.identity, a.identity)
		case a.findings != b.findings:
			t.Errorf("AlertRule %s (%s): findings %q became %q", key, b.name, b.findings, a.findings)
		}
	}
	if got := strings.TrimSpace(kubectl(t, "get", "alertscope", "main", "-o", "jsonpath={.metadata.uid}")); got != scopeUID {
		t.Errorf("the AlertScope was recreated: uid %s became %s", scopeUID, got)
	}

	t.Log("The owned silence is still there, once")
	waitSilenceState(t, "team-a", "upgrade", "Active", 2*time.Minute)
	if id := silenceField(t, "team-a", "upgrade", ".status.silenceID"); id != silenceID {
		t.Errorf("silence ID %s became %s", silenceID, id)
	}
	if uid := strings.TrimSpace(kubectl(t, "get", "alertsilence", "upgrade", "-n", "team-a", "-o", "jsonpath={.metadata.uid}")); uid != silenceUID {
		t.Errorf("the AlertSilence was recreated: uid %s became %s", silenceUID, uid)
	}
	if got := operatorSilences(t, "team-a", "upgrade"); len(got) != 1 || got[0].ID != silenceID {
		t.Errorf("after the upgrade: silences in Alertmanager %+v, want only %s", got, silenceID)
	}

	t.Log("The webhook still answers")
	var out string
	waitFor(t, 3*time.Minute, func() bool {
		var err error
		out, err = runErr(k, "apply", "-n", "team-b", "-f", "test/e2e/testdata/bad-rule.yaml")
		if err == nil {
			_, _ = runErr(k, "delete", "prometheusrule", "bad", "-n", "team-b", "--ignore-not-found")
			return false
		}
		return true
	})
	if !strings.Contains(out, "denied the request") || !strings.Contains(out, "bad/DemoBroken: LoadError") {
		t.Errorf("webhook after the upgrade:\n%s", out)
	}

	t.Log("Metrics continue")
	_, _ = runErr(k, "create", "serviceaccount", "metrics-check", "-n", "monitoring")
	_, _ = runErr(k, "create", "clusterrolebinding", "metrics-check", "--clusterrole="+release+"-metrics-reader",
		"--serviceaccount=monitoring:metrics-check")
	token := strings.TrimSpace(kubectl(t, "create", "token", "metrics-check", "-n", "monitoring"))
	metrics := curl(t, "scrape-upgraded", "-k", "-H", "Authorization: Bearer "+token,
		fmt.Sprintf("https://%s-metrics.%s.svc:8443/metrics", release, operatorNS))
	for _, want := range []string{`hs_alert_rules{`, `finding="Flapping"`, `hs_alert_silences{`,
		`hs_alert_scope_last_sync_timestamp_seconds{scope="main"}`,
		`hs_alert_crd_stored_versions{kind="AlertSilence",version="v1"} 1`} {
		if !strings.Contains(metrics, want) {
			t.Errorf("metrics after the upgrade lack %s", want)
		}
	}
	for line := range strings.SplitSeq(metrics, "\n") {
		if strings.HasPrefix(line, "hs_alert_crd_stored_versions{") && strings.Contains(line, `version="v1alpha1"`) {
			t.Errorf("metrics still list v1alpha1: %s", line)
		}
	}

	t.Log("Cleaning up: deleting the AlertSilence expires its silence")
	kubectl(t, "delete", "alertsilence", "upgrade", "-n", "team-a", "--timeout", "2m")
	if st := amSilences(t)[silenceID].Status.State; st != "expired" {
		t.Errorf("silence %s after delete: %s", silenceID, st)
	}
	kubectl(t, "label", "namespace", "team-b", "alerts.hypersurgery.dev/validation-")
	kubectl(t, "delete", "alertscope", "main", "--wait=true")
}
