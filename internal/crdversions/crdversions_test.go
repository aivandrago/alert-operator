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

package crdversions

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

// The test runs against a real API server. It installs the CRDs as 0.3.0 shipped them
// (testdata/crds-0.3.0, v1alpha1 only), writes one object of every kind, and then applies the
// CRDs of this release the way the upgrade guide does: the objects are then stored as v1alpha1
// and the CRDs list both versions in status.storedVersions, the state a cluster is in right
// after the upgrade.

const group = "alerts.hypersurgery.dev"

var k8sClient client.Client

func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if dir := firstEnvtestDir(); dir != "" {
			_ = os.Setenv("KUBEBUILDER_ASSETS", dir)
		}
	}
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = apiextensionsv1.AddToScheme(scheme)
	env := &envtest.Environment{}
	cfg, err := env.Start()
	if err != nil {
		panic(err)
	}
	code := func() int {
		defer func() { _ = env.Stop() }()
		k8sClient, err = client.New(cfg, client.Options{Scheme: scheme})
		if err != nil {
			panic(err)
		}
		return m.Run()
	}()
	os.Exit(code)
}

func firstEnvtestDir() string {
	matches, _ := filepath.Glob(filepath.Join("..", "..", "bin", "k8s", "*"))
	if len(matches) == 0 {
		return ""
	}
	abs, _ := filepath.Abs(matches[len(matches)-1])
	return abs
}

// fixtures are one object of every kind, as a 0.3.0 user has them, statuses included.
var fixtures = []struct {
	kind, namespace, name string
	spec, status          map[string]any
}{
	{kind: "AlertScope", name: "main", spec: map[string]any{
		"prometheus": map[string]any{"url": "http://prometheus-operated.monitoring.svc:9090"},
		"silences":   map[string]any{"mode": "Apply", "maxDuration": "2d"},
	}, status: map[string]any{"effectiveWindow": "15d", "findingsTotal": int64(3),
		"rules": map[string]any{"total": int64(2), "loaded": int64(1), "notLoaded": int64(1)}}},
	{kind: "AlertRule", namespace: "default", name: "payments-highlatency-3f9c1a", spec: map[string]any{
		"scopeRef": "main", "expr": "up == 0", "for": "5m",
		"source": map[string]any{"kind": "PrometheusRule", "namespace": "default", "name": "payments",
			"group": "payments.latency", "alert": "PaymentsHighLatency"},
	}, status: map[string]any{"identity": "3f9c1a7e", "loaded": true, "team": "payments",
		"findings": []any{map[string]any{"type": "NoRunbook", "severity": "info", "message": "no runbook"}}}},
	{kind: "AlertSilence", namespace: "default", name: "payments-db-migration", spec: map[string]any{
		"scopeRef": "main", "owner": "payments", "reason": "Database migration CHG-1234", "duration": "4h",
		"matchers": []any{map[string]any{"name": "alertname", "value": "PaymentsHighLatency"}},
	}, status: map[string]any{"state": "Active", "silenceID": "6d4f", "matchedAlerts": int64(2)}},
}

func gvk(version, kind string) schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: group, Version: version, Kind: kind}
}

func readCRDs(t *testing.T, dir string) []*apiextensionsv1.CustomResourceDefinition {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(Kinds) {
		t.Fatalf("%s: %d CRDs, want %d", dir, len(files), len(Kinds))
	}
	crds := make([]*apiextensionsv1.CustomResourceDefinition, 0, len(files))
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		crd := &apiextensionsv1.CustomResourceDefinition{}
		if err := yaml.UnmarshalStrict(raw, crd); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		crds = append(crds, crd)
	}
	return crds
}

func eventually(t *testing.T, what string, f func() error) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := f()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %v", what, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func get(ctx context.Context, version, kind, namespace, name string) (*unstructured.Unstructured, error) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk(version, kind))
	err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, obj)
	return obj, err
}

func storedVersionsOf(ctx context.Context, t *testing.T, k Kind) []string {
	t.Helper()
	crd := &apiextensionsv1.CustomResourceDefinition{}
	if err := k8sClient.Get(ctx, client.ObjectKey{Name: k.CRDName()}, crd); err != nil {
		t.Fatal(err)
	}
	return crd.Status.StoredVersions
}

// One test, in order: it walks a cluster through the upgrade, and the steps depend on each
// other.
func TestUpgradeFrom030(t *testing.T) {
	ctx := context.Background()
	u := &Upgrader{Client: k8sClient}

	// 0.3.0 installed, with objects.
	for _, crd := range readCRDs(t, filepath.Join("testdata", "crds-0.3.0")) {
		if err := k8sClient.Create(ctx, crd); err != nil {
			t.Fatal(err)
		}
	}
	before := map[string]*unstructured.Unstructured{}
	for _, f := range fixtures {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(gvk("v1alpha1", f.kind))
		obj.SetName(f.name)
		obj.SetNamespace(f.namespace)
		if err := unstructured.SetNestedField(obj.Object, f.spec, "spec"); err != nil {
			t.Fatal(err)
		}
		eventually(t, "creating "+f.kind, func() error { return k8sClient.Create(ctx, obj) })
		if err := unstructured.SetNestedField(obj.Object, f.status, "status"); err != nil {
			t.Fatal(err)
		}
		if err := k8sClient.Status().Update(ctx, obj); err != nil {
			t.Fatal(err)
		}
		before[f.kind] = obj
	}

	// The operator of this release started before its CRDs were applied (helm upgrade alone):
	// it says what to do and changes nothing.
	_, err := u.MigrateStorage(ctx)
	if err == nil || !strings.Contains(err.Error(), "apply the CRDs of this release first") {
		t.Fatalf("migration with the old CRDs: got %v", err)
	}
	for _, k := range Kinds {
		if got := storedVersionsOf(ctx, t, k); !slices.Equal(got, []string{"v1alpha1"}) {
			t.Errorf("%s: storedVersions %v changed before the CRDs were upgraded", k.Kind, got)
		}
	}

	// The CRDs of this release, as the upgrade guide applies them.
	for _, crd := range readCRDs(t, filepath.Join("..", "..", "config", "crd", "bases")) {
		eventually(t, "updating "+crd.Name, func() error {
			current := &apiextensionsv1.CustomResourceDefinition{}
			if err := k8sClient.Get(ctx, client.ObjectKey{Name: crd.Name}, current); err != nil {
				return err
			}
			current.Spec = crd.Spec
			return k8sClient.Update(ctx, current)
		})
	}
	for _, f := range fixtures {
		eventually(t, "reading "+f.kind+" at v1", func() error {
			_, err := get(ctx, "v1", f.kind, f.namespace, f.name)
			return err
		})
	}
	for _, k := range Kinds {
		if got := storedVersionsOf(ctx, t, k); !slices.Equal(got, []string{"v1alpha1", "v1"}) {
			t.Fatalf("%s: storedVersions %v after the CRD upgrade, want [v1alpha1 v1]", k.Kind, got)
		}
	}

	results, err := u.MigrateStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.Rewritten != 1 || !r.Trimmed || !slices.Equal(r.StoredVersions, []string{"v1"}) {
			t.Errorf("%s: %+v, want one object rewritten and storedVersions [v1]", r.Kind.Kind, r)
		}
	}
	for _, k := range Kinds {
		if got := storedVersionsOf(ctx, t, k); !slices.Equal(got, []string{"v1"}) {
			t.Errorf("%s: storedVersions %v, want [v1]", k.Kind, got)
		}
	}

	// The objects read as v1 with everything they had, and the spec was not touched.
	for _, f := range fixtures {
		old := before[f.kind]
		now, err := get(ctx, "v1", f.kind, f.namespace, f.name)
		if err != nil {
			t.Fatal(err)
		}
		if now.GetAPIVersion() != group+"/v1" {
			t.Errorf("%s read as %s", f.kind, now.GetAPIVersion())
		}
		if now.GetUID() != old.GetUID() || now.GetGeneration() != old.GetGeneration() {
			t.Errorf("%s: uid/generation %s/%d became %s/%d", f.kind, old.GetUID(), old.GetGeneration(),
				now.GetUID(), now.GetGeneration())
		}
		for _, field := range []string{"spec", "status"} {
			if !reflect.DeepEqual(old.Object[field], now.Object[field]) {
				t.Errorf("%s %s changed:\n was %v\n now %v", f.kind, field, old.Object[field], now.Object[field])
			}
		}
		// And still at the deprecated version, for manifests nobody has updated yet.
		if _, err := get(ctx, "v1alpha1", f.kind, f.namespace, f.name); err != nil {
			t.Errorf("%s at v1alpha1: %v", f.kind, err)
		}
	}

	// Every later start costs a read per CRD and writes nothing.
	results, err = u.MigrateStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.Rewritten != 0 || r.Trimmed {
			t.Errorf("%s: second run did something: %+v", r.Kind.Kind, r)
		}
	}

	// Start returns once the migration is done.
	done := make(chan error, 1)
	go func() { done <- u.Start(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Start did not return after a migration with nothing to do")
	}
}
