# Installing with OLM and publishing on OperatorHub

Status: the bundle is built, validated and installed through OLM in CI on every change; from
1.0.0 the release workflow publishes it as a signed image,
`ghcr.io/aivandrago/alert-operator-bundle:vX.Y.Z`. The OperatorHub.io listing follows the
first pull request to community-operators (below).

The Helm chart ([install.md](install.md)) stays the primary way to install. The
[Operator Lifecycle Manager](https://olm.operatorframework.io) (OLM) bundle is for clusters that
install operators through OLM, OpenShift and OKD among them.

## What the bundle contains

`make bundle` generates it into `bundle/` (not committed):

- the ClusterServiceVersion: the manager Deployment, its RBAC (the same rules as the chart's
  ClusterRole, from the code's RBAC markers), the PrometheusRule validating webhook, the
  description, icon and the CRD descriptors from the `+operator-sdk` markers in api/v1;
- the three CRDs (`v1` stored, `v1alpha1` served and deprecated, conversion `None`);
- the metrics Service and the per-kind admin/editor/viewer ClusterRoles;
- the scorecard configuration (`tests/scorecard`).

Its source is [config/manifests](../config/manifests): the CSV base
(`bases/alert-operator.clusterserviceversion.yaml`, kept in step by `operator-sdk generate
kustomize manifests`, which CI checks), config/default and [config/webhook](../config/webhook).

## Decisions

- **Install mode AllNamespaces only.** The operator watches `PrometheusRule` objects and
  namespaces cluster-wide and writes `AlertRule` objects into the namespaces of their rules;
  scoping it to some namespaces is done with the `AlertScope`'s `namespaceSelector`, not with
  OLM.
- **Channels.** `stable` from 1.0.0, `alpha` for pre-releases (`-rc`, `-beta`). Every bundle
  `replaces` the previous published one and has `olm.skipRange: <X.Y.Z`, so OLM upgrades any
  earlier version straight to the newest. 1.0.0 is the first bundle and replaces nothing.
- **Capability level Basic Install.** Upgrades of the operator are handled (the storage
  migration of 1.0 runs by itself), but the bundle does not manage Prometheus or Alertmanager.
- **The webhook is on, in warn mode.** OLM issues and rotates its serving certificate, mounts it
  at `/tmp/k8s-webhook-server/serving-certs` and injects the CA; no cert-manager is needed. A
  bundle cannot set a webhook's `namespaceSelector` (OLM sets it), so namespaces labelled
  `alerts.hypersurgery.dev/validation=off` reach the webhook too and are admitted without checks
  by the operator itself. `failurePolicy` is `Ignore`, as in the chart.
- **No conversion webhook.** v1 and v1alpha1 have the same fields ([design §12](design.md#12-api-v1)).
- **What the chart has and the bundle does not:** the ValidatingAdmissionPolicy that lets only
  the operator write `AlertRule` objects (OLM cannot install that kind; apply
  [config/policy/alertrule-protection.yaml](../config/policy/alertrule-protection.yaml) yourself,
  with the service account `alert-operator-controller-manager` of the namespace you installed
  into), two replicas with a PodDisruptionBudget, NetworkPolicies, the ServiceMonitor, the
  operator's own PrometheusRule and the Grafana dashboard.
- **prometheus-operator is not a declared dependency.** Its CRDs come from kube-prometheus-stack
  as often as from an OLM package; declaring them as required would make OLM refuse installs
  where Helm put them. The operator needs them installed first.

## Installing through OLM

OLM must be installed. OpenShift and OKD have it; elsewhere `operator-sdk olm install`. The
operator also needs prometheus-operator's CRDs (`PrometheusRule`, `Prometheus`).

### From OperatorHub.io (once listed)

```sh
kubectl create namespace alert-operator-system
kubectl apply -f - <<'EOF'
apiVersion: operators.coreos.com/v1
kind: OperatorGroup
metadata:
  name: alert-operator
  namespace: alert-operator-system
spec: {}          # no targetNamespaces: AllNamespaces
---
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: alert-operator
  namespace: alert-operator-system
spec:
  name: alert-operator
  channel: stable
  source: operatorhubio-catalog
  sourceNamespace: olm
EOF
kubectl get csv -n alert-operator-system -w
```

### From the bundle image

Before the listing, or to try a specific release:

```sh
cosign verify ghcr.io/aivandrago/alert-operator-bundle:v1.0.0 \
  --certificate-identity-regexp '^https://github.com/aivandrago/alert-operator/\.github/workflows/release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
kubectl create namespace alert-operator-system
operator-sdk run bundle ghcr.io/aivandrago/alert-operator-bundle:v1.0.0 \
  --namespace alert-operator-system --install-mode AllNamespaces
```

`operator-sdk cleanup alert-operator -n alert-operator-system` removes it again.

### Settings through the Subscription

OLM passes a Subscription's `spec.config.env` to the manager, but no command-line arguments.
Every flag of the manager can therefore also be set by an environment variable,
`ALERT_OPERATOR_` and the flag's name in capitals with `_` for `-`; a flag given on the command
line wins. The manager logs each one it took from the environment ("Setting from the
environment"). For example, writes to Alertmanager for AlertSilence objects
([silences.md](silences.md)) and enforce mode for unlabelled namespaces:

```yaml
spec:
  config:
    env:
      - name: ALERT_OPERATOR_ENABLE_WRITES
        value: "true"
      - name: ALERT_OPERATOR_WEBHOOK_DEFAULT_MODE
        value: enforce
```

The CI test below sets exactly these two and checks the manager took them.

## Development

```sh
make bundle VERSION=1.0.0                     # bundle/ and bundle.Dockerfile
make bundle-validate VERSION=1.0.0            # plus the operatorframework validation suite
make bundle-build BUNDLE_IMG=<registry>/alert-operator-bundle:v1.0.0
make test-olm                                  # everything below, in Kind (needs Docker)
```

`make test-olm` ([hack/olm/test.sh](../hack/olm/test.sh)) is the CI job `olm`, run on every
change: it builds the operator image and the bundle into a registry on the Kind network,
installs OLM (pinned release, checksums verified) and prometheus-operator's CRDs, installs the
bundle with `operator-sdk run bundle` in AllNamespaces mode, and checks that the CSV succeeds,
the CRDs store v1 and convert with None, the webhook carries OLM's CA and denies a bad
`PrometheusRule` in an enforce namespace, a v1alpha1 `AlertScope` applies with the deprecation
warning and reads back as v1, the Subscription's environment reaches the manager, and that
scorecard's basic and OLM suites pass. The `lint` job also runs `make bundle-validate` and
fails if the committed CSV base is out of date.

## Publishing on OperatorHub.io

OperatorHub.io is built from
[k8s-operatorhub/community-operators](https://github.com/k8s-operatorhub/community-operators).
Each release is one pull request there that adds a directory for the version. The first one is
reviewed by hand; later ones merge automatically once their checks pass, when opened by a
reviewer listed in `ci.yaml`.

For each release, after the release workflow has finished:

1. **Get the bundle.** The release has `alert-operator-olm-bundle-<version>.tar.gz` attached,
   generated with the image digest, the channel and the `replaces` of that release: the same
   files as the bundle image. Verify the bundle image (above), then unpack it:

   ```sh
   gh release download v<version> -R aivandrago/alert-operator -p 'alert-operator-olm-bundle-*.tar.gz'
   tar -xzf alert-operator-olm-bundle-<version>.tar.gz     # bundle/ and bundle.Dockerfile
   ```

   Check `bundle/manifests/alert-operator.clusterserviceversion.yaml`: `spec.version`, the image
   digest in the Deployment and `relatedImages`, `spec.replaces` (absent for 1.0.0) and
   `metadata/annotations.yaml` (channel `stable`).

2. **Fork and branch** `k8s-operatorhub/community-operators`, and copy the bundle in:

   ```sh
   mkdir -p operators/alert-operator/<version>
   cp -R bundle/manifests bundle/metadata bundle/tests operators/alert-operator/<version>/
   ```

3. **First pull request only: `operators/alert-operator/ci.yaml`:**

   ```yaml
   ---
   updateGraph: replaces-mode
   reviewers:
     - aivandrago
   ```

4. **One commit, signed off** (the repository requires the DCO sign-off), titled
   `operator alert-operator (<version>)`, and a pull request with the same title.

5. **After the merge** the version appears on OperatorHub.io within a few hours. Then point the
   README and the site's install page at OperatorHub.io, and update the status line at the top
   of this page.

The package name `alert-operator` is taken with the first pull request and cannot be renamed
afterwards.
