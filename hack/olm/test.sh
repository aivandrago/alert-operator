#!/usr/bin/env bash
# Installs the OLM bundle into a Kind cluster the way an OperatorHub user gets it, through OLM,
# and checks what the bundle is responsible for:
#   - the ClusterServiceVersion installs (OLM accepts the CSV, its permissions and the webhook);
#   - the PrometheusRule webhook answers with the certificate OLM issued and injected;
#   - the CRDs serve v1 (stored) and v1alpha1 (deprecated) with the None conversion;
#   - a Subscription's environment reaches the manager's flags (ALERT_OPERATOR_*);
#   - scorecard's basic and OLM suites pass.
#
# Run it through `make test-olm`, which creates the Kind cluster first and deletes it after.
# The operator and bundle images go to a registry container on the Kind network: OLM pulls the
# bundle image itself (it is not enough to load it into the node), and the image references in
# the bundle must resolve inside the cluster.
set -euo pipefail

: "${KIND:?}" "${KUBECTL:?}" "${OPERATOR_SDK:?}" "${KIND_CLUSTER:?}" "${VERSION:?}"
: "${OLM_VERSION:?}" "${OLM_CRDS_SHA256:?}" "${OLM_SHA256:?}" "${REGISTRY_IMAGE:?}" "${OPM_IMAGE:?}"

ns=alert-operator-system
deploy=alert-operator-controller-manager
registry="${KIND_CLUSTER}-registry"
work="$(mktemp -d)"
kubectl() { "$KUBECTL" "$@"; }
step() { printf '\n=== %s\n' "$*"; }

cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		step "Diagnostics"
		kubectl get csv,subscription,installplan,catalogsource,pods -n "$ns" -o wide || true
		kubectl describe csv -n "$ns" || true
		kubectl logs -n "$ns" "deployment/$deploy" --tail=100 || true
		kubectl get events -n "$ns" --sort-by=.lastTimestamp | tail -40 || true
		kubectl logs -n olm deployment/olm-operator --tail=60 || true
		kubectl logs -n olm deployment/catalog-operator --tail=60 || true
	fi
	docker rm -f "$registry" >/dev/null 2>&1 || true
	[ -n "${operator_local:-}" ] && docker rmi "$operator_local" >/dev/null 2>&1 || true
	[ -n "${bundle_local:-}" ] && docker rmi "$bundle_local" >/dev/null 2>&1 || true
	rm -rf "$work"
	exit "$status"
}
trap cleanup EXIT

step "Starting a registry on the Kind network"
docker rm -f "$registry" >/dev/null 2>&1 || true
docker run -d --name "$registry" --network kind -p 127.0.0.1::5000 "$REGISTRY_IMAGE" >/dev/null
# Pushed from here through the published port, pulled in the cluster by the container's IP.
host="$(docker port "$registry" 5000/tcp | head -1)"
ip="$(docker inspect -f '{{(index .NetworkSettings.Networks "kind").IPAddress}}' "$registry")"
in_cluster="$ip:5000"
# containerd pulls from it over plain HTTP (Kind node images read /etc/containerd/certs.d).
for node in $("$KIND" get nodes --name "$KIND_CLUSTER"); do
	docker exec "$node" mkdir -p "/etc/containerd/certs.d/$in_cluster"
	printf 'server = "http://%s"\n\n[host."http://%s"]\n  capabilities = ["pull", "resolve"]\n' \
		"$in_cluster" "$in_cluster" |
		docker exec -i "$node" cp /dev/stdin "/etc/containerd/certs.d/$in_cluster/hosts.toml"
done
for _ in $(seq 30); do
	curl -fsS -o /dev/null "http://$host/v2/" && break
	sleep 1
done

step "Building and pushing the operator image"
operator_local="$host/alert-operator:olm-$KIND_CLUSTER"
make docker-build IMG="$operator_local"
docker push "$operator_local"
digest="$(docker inspect --format '{{index .RepoDigests 0}}' "$operator_local")"
digest="${digest##*@}"
# By digest, as a release does: the bundle then pins it and lists it in relatedImages.
operator_image="$in_cluster/alert-operator@$digest"

step "Generating, validating, building and pushing the bundle"
make bundle-validate VERSION="$VERSION" BUNDLE_OPERATOR_IMG="$operator_image"
grep -q "image: $operator_image" bundle/manifests/alert-operator.clusterserviceversion.yaml
bundle_local="$host/alert-operator-bundle:v$VERSION-$KIND_CLUSTER"
make bundle-build BUNDLE_IMG="$bundle_local"
docker push "$bundle_local"
bundle_image="$in_cluster/alert-operator-bundle:v$VERSION-$KIND_CLUSTER"

step "Installing OLM $OLM_VERSION"
base="https://github.com/operator-framework/operator-lifecycle-manager/releases/download/$OLM_VERSION"
for f in crds.yaml:"$OLM_CRDS_SHA256" olm.yaml:"$OLM_SHA256"; do
	name="${f%%:*}" want="${f#*:}"
	curl -fsSL --retry 5 --retry-all-errors -o "$work/$name" "$base/$name"
	got="$( { sha256sum "$work/$name" 2>/dev/null || shasum -a 256 "$work/$name"; } | cut -d' ' -f1)"
	[ "$want" = "$got" ] || { echo "checksum mismatch for OLM $name: $got"; exit 1; }
done
# The OLM CRDs are too large for the last-applied annotation of a client-side apply.
kubectl create -f "$work/crds.yaml"
kubectl wait --for=condition=Established -f "$work/crds.yaml" --timeout=120s
kubectl create -f "$work/olm.yaml"
# OLM's manifest also subscribes the cluster to the whole OperatorHub.io catalog, which this
# test does not use and which would only pull a large image.
kubectl delete catalogsource -n olm operatorhubio-catalog --ignore-not-found
kubectl rollout status -n olm deployment/olm-operator --timeout=300s
kubectl rollout status -n olm deployment/catalog-operator --timeout=300s
for _ in $(seq 60); do
	[ "$(kubectl get csv -n olm packageserver -o jsonpath='{.status.phase}' 2>/dev/null)" = Succeeded ] && break
	sleep 5
done
[ "$(kubectl get csv -n olm packageserver -o jsonpath='{.status.phase}')" = Succeeded ]

step "prometheus-operator's CRDs, which the operator watches (OLM does not install them)"
kubectl create -f test/testdata/crds/
kubectl wait --for=condition=Established -f test/testdata/crds/ --timeout=120s

step "Installing the bundle through OLM (AllNamespaces)"
kubectl create namespace "$ns"
"$OPERATOR_SDK" run bundle "$bundle_image" --namespace "$ns" --install-mode AllNamespaces \
	--use-http --index-image "$OPM_IMAGE" --security-context-config restricted --timeout 8m
csv="alert-operator.v$VERSION"
[ "$(kubectl get csv -n "$ns" "$csv" -o jsonpath='{.status.phase}')" = Succeeded ]
kubectl rollout status -n "$ns" "deployment/$deploy" --timeout=180s

step "The CRDs store v1, serve v1alpha1 deprecated, and convert with None"
for crd in alertscopes alertrules alertsilences; do
	crd="$crd.alerts.hypersurgery.dev"
	got="$(kubectl get crd "$crd" -o jsonpath='{.spec.conversion.strategy} {.status.storedVersions}')"
	echo "$crd: $got"
	[ "$got" = 'None ["v1"]' ] || { echo "$crd: want conversion None and storedVersions [v1]"; exit 1; }
done

step "The webhook is OLM's, with its CA"
names="$(kubectl get validatingwebhookconfiguration -l olm.owner="$csv" -o name)"
echo "$names"
[ "$(echo "$names" | grep -c .)" -eq 1 ]
[ -n "$(kubectl get "$names" -o jsonpath='{.webhooks[0].clientConfig.caBundle}')" ]

step "A namespace in enforce mode: a bad PrometheusRule is denied"
kubectl create namespace olm-enforce
kubectl label namespace olm-enforce alerts.hypersurgery.dev/validation=enforce
# failurePolicy is Ignore, so until the webhook answers the object would get in: retry until it
# is refused, removing what slipped through.
denied=""
for _ in $(seq 60); do
	if out="$(kubectl apply -n olm-enforce -f test/e2e/testdata/bad-rule.yaml 2>&1)"; then
		kubectl delete prometheusrule bad -n olm-enforce --ignore-not-found >/dev/null
		sleep 3
		continue
	fi
	denied="$out"
	break
done
echo "$denied"
grep -qF 'denied the request' <<<"$denied"
grep -qF 'bad/DemoBroken: LoadError' <<<"$denied"

step "A scope applies at v1, and at v1alpha1 with the deprecation warning"
for i in $(seq 30); do
	kubectl apply -f config/samples/alerts_v1_alertscope.yaml && break
	[ "$i" -lt 30 ] || exit 1
	sleep 2
done
out="$(sed 's#alerts.hypersurgery.dev/v1$#alerts.hypersurgery.dev/v1alpha1#; s#name: main#name: legacy#' \
	config/samples/alerts_v1_alertscope.yaml | kubectl apply -f - 2>&1)"
echo "$out"
grep -qF 'alerts.hypersurgery.dev/v1alpha1 AlertScope is deprecated; use alerts.hypersurgery.dev/v1 AlertScope' <<<"$out"
[ "$(kubectl get alertscope legacy -o jsonpath='{.apiVersion}')" = alerts.hypersurgery.dev/v1 ]
kubectl delete alertscope legacy main --wait=true --timeout=60s

step "A Subscription turns writes on through the environment"
# OLM passes spec.config.env to the manager, but no arguments.
sub="$(kubectl get subscription -n "$ns" -o name | head -1)"
[ -n "$sub" ] || { echo "no Subscription in $ns"; exit 1; }
kubectl patch -n "$ns" "$sub" --type merge -p '{"spec":{"config":{"env":[
  {"name":"ALERT_OPERATOR_ENABLE_WRITES","value":"true"},
  {"name":"ALERT_OPERATOR_WEBHOOK_DEFAULT_MODE","value":"enforce"}]}}}'
for i in $(seq 60); do
	kubectl get deployment -n "$ns" "$deploy" -o jsonpath='{.spec.template.spec.containers[0].env[*].name}' |
		grep -qw ALERT_OPERATOR_ENABLE_WRITES && break
	[ "$i" -lt 60 ] || { echo "OLM did not apply the Subscription's env to the Deployment"; exit 1; }
	sleep 5
done
kubectl rollout status -n "$ns" "deployment/$deploy" --timeout=180s
want=(
	'"flag":"--enable-writes","env":"ALERT_OPERATOR_ENABLE_WRITES","value":"true"'
	'"flag":"--webhook-default-mode","env":"ALERT_OPERATOR_WEBHOOK_DEFAULT_MODE","value":"enforce"'
	'Writes enabled'
	'"defaultMode":"enforce"'
)
# The pod that was replaced can still answer for the Deployment for a moment.
for i in $(seq 30); do
	logs="$(kubectl logs -n "$ns" "deployment/$deploy" 2>/dev/null || true)"
	missing=""
	for w in "${want[@]}"; do
		grep -qF -- "$w" <<<"$logs" || missing="$missing
  $w"
	done
	[ -z "$missing" ] && break
	[ "$i" -lt 30 ] || { echo "the manager's log lacks:$missing"; echo "$logs" | head -40; exit 1; }
	sleep 2
done
grep -E 'Setting from the environment|Writes enabled' <<<"$logs"

step "Scorecard"
"$OPERATOR_SDK" scorecard ./bundle --namespace "$ns" --wait-time 5m --output text

step "Removing the operator through OLM"
"$OPERATOR_SDK" cleanup alert-operator --namespace "$ns" --timeout 3m
echo "OLM install test passed"
