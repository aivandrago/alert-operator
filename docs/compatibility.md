# Compatibility

What 1.0 promises to keep for every 1.x release, and what checks each promise. A promise
without a check is not on this page.

## The promises

| Interface | Within 1.x | Checked by |
|---|---|---|
| **API** `alerts.hypersurgery.dev/v1`: `AlertScope`, `AlertRule`, `AlertSilence` | No field is removed, renamed or retyped; no optional field becomes required; no enum value is dropped; no default changes; no limit (`minimum`, `maxLength`, `maxItems`, ...) tightens; list types and keys stay. New optional fields and new enum values may appear. Every manifest valid for 1.0 stays valid. | `TestV1OnlyGrowsFromTheBaseline` (test/crd/compat_test.go) compares the CRDs with the 1.0 snapshot in test/crd/testdata/crds-1.0, on every change (`make test`) |
| **`v1alpha1`** | Served, deprecated (the API server warns on every request), with the same schema as `v1` and conversion `None`, for all of 1.x. It may be removed in 2.0. | `TestV1alpha1IsV1`, `TestV1alpha1ManifestsStillApply` (test/crd) |
| **Finding codes** (`NotLoaded`, `LoadError`, `DeadQuery`, `NeverFired`, `Noisy`, `Flapping`, `AlwaysSilenced`, `Unowned`, `NoRunbook`, `NoSeverity`) | None is removed or renamed. New codes may appear: tools that read `status.findings` or the `finding` label must ignore codes they do not know. | `TestFindingsOfOneZeroStay` (test/compat) and the CRD enum check above |
| **Metrics** (the table in [metrics.md](metrics.md)) | No metric is removed or renamed; no label is removed, renamed or added to an existing metric. New metrics may appear. Label values documented as a closed list (`result`, `action`, `state`, `mode`) may gain values. | `TestMetricsOfOneZeroStay` (the names and labels the manager registers against the 1.0 list) and `TestMetricsDocMatchesTheCode` (test/compat) |
| **Helm values** of `charts/alert-operator` | Every value of the 1.0 chart stays a value with the same meaning; `helm upgrade --reuse-values` keeps working. New values may appear, with defaults that keep the 1.0 behaviour. | `TestValuesOfOneZeroStay` (test/compat, against the 1.0 values.yaml in test/compat/testdata); the render snapshot of the defaults (test/chart) |
| **`hsalert lint`** | Its flags stay; exit codes keep their meaning: **0** no blocking problem, **1** a blocking problem (any problem with `--strict`), **2** usage or read error. Output formats `text`, `json`, `github` stay; new fields may appear in `json`. | `TestLintFlagsAndExitCodesOfOneZero` (cmd/hsalert); the e2e runs the built binary against a live cluster's Prometheus |
| **Manager flags** the chart passes and the `ALERT_OPERATOR_*` variables of [olm.md](olm.md) | Not removed or renamed. | The e2e starts the manager with the chart's flags; the OLM test sets `ALERT_OPERATOR_ENABLE_WRITES` and `ALERT_OPERATOR_WEBHOOK_DEFAULT_MODE` through a Subscription and checks the manager took them; `TestFlagsFromEnv` (cmd) |
| **Upgrades** | Every 1.x upgrades in place from the previous release, the CRDs applied first ([upgrade.md](upgrade.md)); 0.3.0 upgrades to 1.0 with its objects, silences and findings kept. No downgrade below 1.0. | `TestUpgrade` (test/e2e), in CI on every change, from the release named by `UPGRADE_FROM` |

Not promised: the content of messages (finding messages, Events, webhook denials, logs), the
names of objects the chart creates, the dashboard's panels, and anything under `internal/`.

## Tested versions

What CI runs on every change (`.gitea/workflows/ci.yml`, [ci.md](ci.md)):

| Component | Version | Where |
|---|---|---|
| Kubernetes API server | the minor of `k8s.io/api` in go.mod (envtest, 1.37) | `make test`, `make test-integration` |
| Kubernetes in Kind | Kind v0.33.0's default node image | `make test-e2e`, `make test-olm` |
| kube-prometheus-stack (prometheus-operator, Prometheus, Alertmanager) | chart 93.4.0 | `make test-e2e` |
| Prometheus | 3.14.0 | `make test-integration` |
| Alertmanager | 0.35.0 | `make test-integration` |
| Helm | v4.3.0 | `make test-e2e` |
| OLM | v0.46.0, operator-sdk v1.42.3 | `make test-olm` ([olm.md](olm.md)) |
| Upgrade from | the published chart and image 0.3.0 | `TestUpgrade` |

Declared but not run in CI: Kubernetes 1.30 as the minimum (the chart's `kubeVersion`; the
ValidatingAdmissionPolicy that protects `AlertRule` objects is GA since 1.30), and any
Prometheus HTTP API other than Prometheus itself (Thanos Query, Mimir). A run against a real,
non-Kind cluster is planned after 1.0 ([design §8](design.md#8-roadmap)).
