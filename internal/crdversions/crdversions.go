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

// Package crdversions moves the operator's objects from alerts.hypersurgery.dev/v1alpha1 to v1
// storage after an upgrade to 1.0.
//
// Applying the 1.0 CRDs makes v1 the storage version, but the objects 0.x wrote stay encoded as
// v1alpha1 in etcd until something writes them again, and the CRDs' status.storedVersions keeps
// listing v1alpha1. A version listed there cannot be removed from a CRD, so the release that
// stops serving v1alpha1 needs every object rewritten and the list trimmed first (Kubernetes
// documentation, "Versions in CustomResourceDefinitions"). The operator does that itself, once,
// at start (MigrateStorage), instead of leaving it as a manual step in the upgrade guide.
//
// The two versions have the same fields and the CRDs convert with the None strategy (see
// docs/design.md, "API v1"), so the rewrite changes nothing but the encoding.
package crdversions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kevents "k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	alertsv1 "hypersurgery.dev/alert-operator/api/v1"
)

// StorageVersion is the version every object is rewritten at, and the only one left in
// status.storedVersions afterwards.
const StorageVersion = "v1"

// Kind is one of the operator's CRDs.
type Kind struct {
	// Kind is the object kind, e.g. AlertScope.
	Kind string
	// Plural is the resource name, e.g. alertscopes.
	Plural string
}

// CRDName is the CRD's name, e.g. alertscopes.alerts.hypersurgery.dev.
func (k Kind) CRDName() string {
	return k.Plural + "." + alertsv1.GroupVersion.Group
}

// Kinds are all the operator's CRDs.
var Kinds = []Kind{
	{Kind: "AlertScope", Plural: "alertscopes"},
	{Kind: "AlertRule", Plural: "alertrules"},
	{Kind: "AlertSilence", Plural: "alertsilences"},
}

// The operator reads its own CRDs and trims their status.storedVersions, and touches nothing
// else of that API. Rewriting the objects goes through their status subresource, which the
// operator may already write.
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,verbs=get,resourceNames=alertscopes.alerts.hypersurgery.dev;alertrules.alerts.hypersurgery.dev;alertsilences.alerts.hypersurgery.dev
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions/status,verbs=get;update,resourceNames=alertscopes.alerts.hypersurgery.dev;alertrules.alerts.hypersurgery.dev;alertsilences.alerts.hypersurgery.dev
// +kubebuilder:rbac:groups=alerts.hypersurgery.dev,resources=alertscopes;alertsilences,verbs=list
// +kubebuilder:rbac:groups=alerts.hypersurgery.dev,resources=alertscopes/status;alertrules/status;alertsilences/status,verbs=update

// labelKind is the metrics' label for the kind of object.
const labelKind = "kind"

var (
	storedVersions = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "hs_alert_crd_stored_versions",
		Help: "1 for each version the CRD's status.storedVersions lists, by kind and version. After an upgrade " +
			"from 0.x it lists v1alpha1 until the operator has rewritten every object at v1.",
	}, []string{labelKind, "version"})
	rewritten = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "hs_alert_storage_migration_rewritten_objects_total",
		Help: "Objects the operator rewrote so that they are stored at the CRD's storage version, by kind.",
	}, []string{labelKind})
)

func init() {
	ctrlmetrics.Registry.MustRegister(storedVersions, rewritten)
}

// EventStorageMigrated is recorded on a CRD whose objects were rewritten at v1.
const EventStorageMigrated = "StorageVersionMigrated"

// Upgrader is a leader-only runnable: it migrates the storage version once, retrying until it
// succeeds, and then has nothing more to do.
type Upgrader struct {
	// Client reads the CRDs and writes objects and CRDs. Reads must not come from a cache: the
	// operator watches neither the CRDs nor, at every version, the objects.
	Client client.Client
	// Recorder records an Event on a CRD whose storage was migrated. Nil records none.
	Recorder kevents.EventRecorder
	// Interval is how often a failed migration is retried. Zero means a minute.
	Interval time.Duration
}

// NeedLeaderElection makes only the leader rewrite objects and change CRDs.
func (u *Upgrader) NeedLeaderElection() bool {
	return true
}

// Start migrates the storage version, retrying until it succeeds or the context ends. It never
// returns an error: a migration that cannot finish yet must not stop the operator, whose own
// reads and writes work at either storage version.
func (u *Upgrader) Start(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("crd-versions")
	interval := u.Interval
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		results, err := u.MigrateStorage(ctx)
		for _, r := range results {
			if r.Rewritten > 0 || r.Trimmed {
				log.Info("Migrated the storage version", "crd", r.Kind.CRDName(), "rewritten", r.Rewritten,
					"storedVersions", r.StoredVersions, "was", r.Before)
			}
		}
		if err == nil {
			return nil
		}
		log.Error(err, "Could not migrate the stored objects to v1 yet; trying again", "in", interval)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Result is what MigrateStorage did with one CRD.
type Result struct {
	Kind Kind
	// Before is status.storedVersions as it was found.
	Before []string
	// StoredVersions is status.storedVersions afterwards.
	StoredVersions []string
	// Rewritten is the number of objects written again.
	Rewritten int
	// Trimmed is true when storedVersions was changed.
	Trimmed bool
}

// MigrateStorage rewrites every object of every CRD whose status.storedVersions lists anything
// but v1, and then trims the list to [v1]. It is idempotent: a CRD whose list is already [v1]
// is not touched, so every start after the first costs one read per CRD.
//
// Each object is written back unchanged through its status subresource. The API server stores
// it encoded at the storage version, and nothing about it changes but its resourceVersion (and
// its managedFields): the spec, and with it the generation, stays as it was, the operator's
// controllers see an update they ignore, and admission webhooks for the main resource are not
// called.
func (u *Upgrader) MigrateStorage(ctx context.Context) ([]Result, error) {
	var results []Result
	var errs []error
	for _, k := range Kinds {
		r, err := u.migrateKind(ctx, k)
		if r != nil {
			results = append(results, *r)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k.CRDName(), err))
		}
	}
	return results, errors.Join(errs...)
}

func (u *Upgrader) migrateKind(ctx context.Context, k Kind) (*Result, error) {
	crd := &apiextensionsv1.CustomResourceDefinition{}
	if err := u.Client.Get(ctx, client.ObjectKey{Name: k.CRDName()}, crd); err != nil {
		return nil, err
	}
	record(k, crd.Status.StoredVersions)
	r := &Result{Kind: k, Before: slices.Clone(crd.Status.StoredVersions), StoredVersions: crd.Status.StoredVersions}
	if slices.Equal(crd.Status.StoredVersions, []string{StorageVersion}) {
		return r, nil
	}
	if storage := storageVersion(crd); storage != StorageVersion {
		// The operator was upgraded, but not its CRDs (Helm does not upgrade CRDs): objects
		// written now are still stored at the old version, so rewriting them changes nothing.
		return r, fmt.Errorf("the CRD stores %s, not %s: apply the CRDs of this release first "+
			"(kubectl apply --server-side -f the chart's crds/ directory, docs/upgrade.md)", storage, StorageVersion)
	}

	n, err := u.rewriteAll(ctx, k)
	r.Rewritten = n
	rewritten.WithLabelValues(k.Kind).Add(float64(n))
	if err != nil {
		return r, err
	}

	// Every object that existed when the list was taken is stored at v1 now, and every object
	// written since was stored at v1 anyway, because v1 was already the storage version.
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := u.Client.Get(ctx, client.ObjectKey{Name: k.CRDName()}, crd); err != nil {
			return err
		}
		if storage := storageVersion(crd); storage != StorageVersion {
			return fmt.Errorf("the CRD's storage version changed to %s while its objects were rewritten", storage)
		}
		crd.Status.StoredVersions = []string{StorageVersion}
		return u.Client.Status().Update(ctx, crd)
	})
	if err != nil {
		return r, fmt.Errorf("trimming status.storedVersions: %w", err)
	}
	r.StoredVersions, r.Trimmed = crd.Status.StoredVersions, true
	record(k, r.StoredVersions)
	if u.Recorder != nil {
		u.Recorder.Eventf(crd, nil, corev1.EventTypeNormal, EventStorageMigrated, "MigrateStorage",
			"Rewrote %d object(s) at %s and trimmed status.storedVersions from %v to %v, so %v can be removed "+
				"from the CRD in a later release", n, StorageVersion, r.Before, r.StoredVersions,
			without(r.Before, StorageVersion))
	}
	return r, nil
}

// rewriteAll writes every object of a kind back unchanged, a page at a time, and returns how
// many it wrote.
func (u *Upgrader) rewriteAll(ctx context.Context, k Kind) (int, error) {
	gv := alertsv1.GroupVersion
	n := 0
	cont := ""
	for {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(gv.WithKind(k.Kind + "List"))
		if err := u.Client.List(ctx, list, client.Limit(500), client.Continue(cont)); err != nil {
			return n, fmt.Errorf("listing: %w", err)
		}
		for i := range list.Items {
			obj := &list.Items[i]
			err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
				err := u.Client.Status().Update(ctx, obj)
				if apierrors.IsConflict(err) {
					// Written by somebody else since the list: at v1, like anything written
					// now, but writing it again costs nothing and keeps the count honest.
					if getErr := u.Client.Get(ctx, client.ObjectKeyFromObject(obj), obj); getErr != nil {
						return getErr
					}
				}
				return err
			})
			switch {
			case apierrors.IsNotFound(err):
				// Deleted since the list: nothing left to rewrite.
			case err != nil:
				return n, fmt.Errorf("rewriting %s: %w", client.ObjectKeyFromObject(obj), err)
			default:
				n++
			}
		}
		cont = list.GetContinue()
		if cont == "" {
			return n, nil
		}
	}
}

func storageVersion(crd *apiextensionsv1.CustomResourceDefinition) string {
	for _, v := range crd.Spec.Versions {
		if v.Storage {
			return v.Name
		}
	}
	return ""
}

func record(k Kind, versions []string) {
	storedVersions.DeletePartialMatch(prometheus.Labels{labelKind: k.Kind})
	for _, v := range versions {
		storedVersions.WithLabelValues(k.Kind, v).Set(1)
	}
}

func without(list []string, drop string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == drop })
}

// Collectors lists this package's metrics, for the test that holds the metric names and labels
// to the 1.0 promise (test/compat).
func Collectors() []prometheus.Collector { return []prometheus.Collector{storedVersions, rewritten} }
