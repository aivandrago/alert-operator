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

package crd

import (
	"context"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	alertsv1 "hypersurgery.dev/alert-operator/api/v1"
)

// warningLog keeps the warnings the API server sends with its responses.
type warningLog struct {
	mu   sync.Mutex
	seen []string
}

func (w *warningLog) HandleWarningHeaderWithContext(_ context.Context, _ int, _ string, text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seen = append(w.seen, text)
}

func (w *warningLog) all() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.seen, "\n")
}

// legacyClient is an admin client that records the warnings it gets.
func legacyClient(env *envtest.Environment) client.Client {
	u, err := env.AddUser(envtest.User{Name: "legacy", Groups: []string{"system:masters"}}, nil)
	if err != nil {
		panic(err)
	}
	cfg := u.Config()
	cfg.WarningHandlerWithContext = warnings
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		panic(err)
	}
	return c
}

// A manifest written for 0.x still applies: v1alpha1 is served, deprecated with a warning that
// names v1, and the object reads back as v1 with the same fields.
func TestV1alpha1ManifestsStillApply(t *testing.T) {
	ctx := context.Background()
	if err := admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-legacy"}}); err != nil {
		t.Fatal(err)
	}
	docs := []string{`
apiVersion: alerts.hypersurgery.dev/v1alpha1
kind: AlertScope
metadata: {name: legacy}
spec:
  prometheus: {url: "http://prometheus-operated.monitoring.svc:9090"}
  quality: {window: 7d}
  silences: {mode: Propose, maxDuration: 2d}
`, `
apiVersion: alerts.hypersurgery.dev/v1alpha1
kind: AlertSilence
metadata: {name: legacy, namespace: team-legacy}
spec:
  scopeRef: legacy
  matchers: [{name: alertname, value: PaymentsHighLatency}]
  duration: 4h
  owner: payments
  reason: Database migration CHG-1234
`}
	for _, doc := range docs {
		obj := &unstructured.Unstructured{}
		if err := yaml.Unmarshal([]byte(doc), &obj.Object); err != nil {
			t.Fatal(err)
		}
		if err := legacy.Create(ctx, obj); err != nil {
			t.Fatalf("%s at v1alpha1 refused: %v", obj.GetKind(), err)
		}
		want := "alerts.hypersurgery.dev/v1alpha1 " + obj.GetKind() + " is deprecated; use alerts.hypersurgery.dev/v1 " +
			obj.GetKind()
		if !strings.Contains(warnings.all(), want) {
			t.Errorf("no deprecation warning %q, got %q", want, warnings.all())
		}
	}

	scope := &alertsv1.AlertScope{}
	if err := admin.Get(ctx, client.ObjectKey{Name: "legacy"}, scope); err != nil {
		t.Fatal(err)
	}
	if scope.Spec.Quality.Window != "7d" || scope.Spec.Silences.Mode != alertsv1.SilenceModePropose ||
		scope.Spec.Silences.MaxDuration != "2d" || scope.Spec.Quality.ResyncInterval != "15m" {
		t.Errorf("v1alpha1 scope read back as v1: %+v", scope.Spec)
	}
	silence := &unstructured.Unstructured{}
	silence.SetAPIVersion("alerts.hypersurgery.dev/v1")
	silence.SetKind("AlertSilence")
	if err := admin.Get(ctx, client.ObjectKey{Namespace: "team-legacy", Name: "legacy"}, silence); err != nil {
		t.Fatal(err)
	}
	if silence.GetAPIVersion() != "alerts.hypersurgery.dev/v1" {
		t.Errorf("read as %s", silence.GetAPIVersion())
	}
	if owner, _, _ := unstructured.NestedString(silence.Object, "spec", "owner"); owner != "payments" {
		t.Errorf("owner %q after reading at v1", owner)
	}
}
