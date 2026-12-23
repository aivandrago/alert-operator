# alert-operator

[![CI](https://github.com/aivandrago/alert-operator/actions/workflows/ci.yml/badge.svg)](https://github.com/aivandrago/alert-operator/actions/workflows/ci.yml)
[![Security](https://github.com/aivandrago/alert-operator/actions/workflows/security.yml/badge.svg)](https://github.com/aivandrago/alert-operator/actions/workflows/security.yml)
[![CodeQL](https://github.com/aivandrago/alert-operator/actions/workflows/codeql.yml/badge.svg)](https://github.com/aivandrago/alert-operator/actions/workflows/codeql.yml)
[![gitleaks](https://github.com/aivandrago/alert-operator/actions/workflows/gitleaks.yml/badge.svg)](https://github.com/aivandrago/alert-operator/actions/workflows/gitleaks.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/aivandrago/alert-operator/badge)](https://scorecard.dev/viewer/?uri=github.com/aivandrago/alert-operator)

A Kubernetes operator that keeps an always-current **inventory of your Prometheus alert rules
with an owner and a quality verdict for each one**: which rules never loaded, which can never
fire, which are noisy, flapping or permanently silenced, and which nobody owns.

Part of the hypersurgery family, next to
[subnet-operator](https://hypersurgery.dev). API group `alerts.hypersurgery.dev`, metrics
`hs_alert_...`.

## Status

**The latest release is v1.0.1** (1.0 with dependency security fixes), stable: the API is `alerts.hypersurgery.dev/v1`, and what 1.x
keeps is in [docs/compatibility.md](docs/compatibility.md). Install it with Helm
([docs/install.md](docs/install.md)) or through OLM ([docs/olm.md](docs/olm.md)); upgrade from
0.x with [docs/upgrade.md](docs/upgrade.md). What it does:

- Joins the alerting rules of `PrometheusRule` objects with what Prometheus actually loaded and
  publishes one read-only `AlertRule` per rule, in the rule's namespace, with its team.
- Findings: `NotLoaded` (with the selector that is to blame), `LoadError`, `DeadQuery`, `Noisy`,
  `Flapping`, `AlwaysSilenced`, `NeverFired`, `Unowned`, `NoRunbook`, `NoSeverity`
  ([docs/findings.md](docs/findings.md)).
- Per-scope and per-team counts in the `AlertScope` status, `hs_alert_*` metrics
  ([docs/metrics.md](docs/metrics.md)), Events when a rule gains or loses a finding, a Grafana
  dashboard, a Helm chart ([docs/install.md](docs/install.md)).
- Changes nothing it did not create ([docs/safety.md](docs/safety.md)).
- From 0.2: the same checks at the door, as an opt-in validating webhook for `PrometheusRule`
  (warn mode, enforce per namespace; [docs/validation.md](docs/validation.md)), and in CI with
  the `hsalert lint` CLI ([docs/cli.md](docs/cli.md)).
- From 0.3: silences as code. An `AlertSilence` object with an owner, a reason and a mandatory
  end becomes an Alertmanager silence, limited to the namespace's own alerts; opt-in writes,
  propose mode, and never a silence the operator did not create
  ([docs/silences.md](docs/silences.md)).
- From 1.0: the stable API `alerts.hypersurgery.dev/v1` (`v1alpha1` still served, deprecated),
  with written compatibility rules held by tests ([docs/compatibility.md](docs/compatibility.md)),
  a tested in-place upgrade from 0.3 ([docs/upgrade.md](docs/upgrade.md)), and an OLM bundle
  ([docs/olm.md](docs/olm.md)).

What is proven and how:

| Check | Command | Where it ran |
|---|---|---|
| Unit and envtest (API validation, admission policy, reconciler lifecycle, analyzers against a real Prometheus with backfilled history, chart RBAC) | `make test` | CI |
| The whole operator against a real kube-apiserver, Prometheus and Alertmanager | `make test-integration` | CI |
| Install with the chart next to kube-prometheus-stack in Kind; the webhook denies and warns; `hsalert lint` exit codes | `make test-e2e` | CI |
| Upgrade from the published 0.3.0 to this build: objects, silences and findings kept, storage migrated to `v1` | `make test-e2e` (`TestUpgrade`) | CI |
| The OLM bundle validates, installs through OLM, its webhook works with OLM's certificate, scorecard passes | `make bundle-validate test-olm` | CI |
| The 1.0 API, metrics, finding codes, Helm values and `hsalert` flags and exit codes only grow | `make test` (test/crd, test/compat, cmd/hsalert) | CI |
| Lint, Semgrep, govulncheck | `make lint semgrep govulncheck` | CI |

Not yet: team routing (1.1), several clusters (1.2), and a run on a real, non-Kind cluster.
The roadmap is in [docs/design.md](docs/design.md#8-roadmap) and in the milestones of this
repository.

## In one paragraph

`PrometheusRule` objects are accepted by `kubectl apply` even when Prometheus will never load
them; rules keep querying metrics that were renamed long ago; a handful of noisy rules train
everyone to ignore pages. The operator reads what Prometheus actually loaded, joins it with
the `PrometheusRule` objects that should have been loaded, grades every rule from Prometheus'
own history, and publishes one read-only `AlertRule` object per rule, Prometheus metrics and
a per-team summary. It never changes a rule or a route; the only thing it writes outside its
own objects are the Alertmanager silences of `AlertSilence` objects, when writes are turned on.

## License

Apache-2.0, see [LICENSE](LICENSE).
