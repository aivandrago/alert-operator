# Upgrading

## From 0.x to 1.0

1.0 serves the API at `alerts.hypersurgery.dev/v1` and stores it there. `v1alpha1` is still
served, with a deprecation warning, and has exactly the same fields, so nothing you have
applied stops working ([design §12](design.md#12-api-v1)). The upgrade takes two commands, in
this order:

```sh
# 1. The CRDs of 1.0. Helm installs a chart's CRDs once and never upgrades them, so this is yours
#    to do (with Argo CD or Flux, their CRD handling does it).
helm pull hypersurgery/alert-operator --version 1.0.0 --untar --untardir /tmp/ao
kubectl apply --server-side --force-conflicts -f /tmp/ao/alert-operator/crds/

# 2. The operator.
helm upgrade alert-operator hypersurgery/alert-operator --version 1.0.0 \
  --namespace alert-operator --reuse-values
```

What happens then:

- The new operator's leader rewrites every `AlertScope`, `AlertRule` and `AlertSilence` that 0.x
  stored as `v1alpha1`, unchanged, so it is stored as `v1`, and trims each CRD's
  `status.storedVersions` to `[v1]`. An Event `StorageVersionMigrated` on each CRD says how many
  objects it rewrote. Check:

  ```sh
  kubectl get crd alertscopes.alerts.hypersurgery.dev alertrules.alerts.hypersurgery.dev \
    alertsilences.alerts.hypersurgery.dev -o custom-columns=NAME:.metadata.name,STORED:.status.storedVersions
  ```

  The order matters: the 1.0 operator reads and writes `v1`, which the 0.x CRDs do not serve.
  If you upgraded the chart first, apply the CRDs now; the storage migration logs "apply the CRDs
  of this release first" until they are there and retries every minute.
- Nothing is recreated: `AlertRule` objects keep their names, UIDs and identities, findings
  carry on, and silences the operator created stay in Alertmanager, once, under the same ID.
- `kubectl get alertrules` and friends read `v1`. A manifest still at `v1alpha1` applies, and
  `kubectl` prints `Warning: alerts.hypersurgery.dev/v1alpha1 AlertScope is deprecated; use
  alerts.hypersurgery.dev/v1 AlertScope`. Change `apiVersion` in your manifests at your pace;
  no field changes.

This exact sequence, from the published 0.3.0 chart to the chart under test with an
`AlertScope`, the e2e fixtures and an `AlertSilence` written to Alertmanager, is the e2e test
`TestUpgrade` ([test/e2e/upgrade_test.go](../test/e2e/upgrade_test.go)), run in CI on every
change.

Only the upgrade from 0.3.0 is tested. From 0.1 or 0.2, upgrade to 0.3.0 first, then to 1.0.

## Within 1.x

Every 1.x release keeps the promises of [compatibility.md](compatibility.md): the API only
grows, so the same two steps (CRDs, then `helm upgrade`) upgrade any 1.x to a later one, with no
migration. CI upgrades from the release named by `UPGRADE_FROM` in the Makefile, which each
release moves to itself ([release.md](release.md#5-after-publishing)).

With OLM, the bundle of each release replaces the previous one and skips everything older, and
OLM applies the CRDs itself ([olm.md](olm.md)).

## No downgrade below 1.0

Once the storage is `v1`, going back to 0.x is not supported: the 0.x CRDs do not serve `v1`,
and the API server could no longer read the objects stored in etcd. To go back, uninstall
(`kubectl delete alertscopes --all`, `helm uninstall`, delete the CRDs, see
[install.md](install.md#uninstall)) and install 0.x again; the `AlertRule` inventory is rebuilt
on the first sync, and `AlertSilence` objects have to be applied again.
