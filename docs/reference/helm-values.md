# Helm chart values

Every value of `oci://ghcr.io/bitwise-media-group/tldr/charts/tldr`, from `helm/tldr/values.yaml`. Print the defaults of
a given version with:

```sh
helm show values oci://ghcr.io/bitwise-media-group/tldr/charts/tldr --version X.Y.Z
```

Names below use `<fullname>`: the release name if it contains `tldr`, else `<release>-tldr`, unless `fullnameOverride`
or `nameOverride` changes it.

## Required

| Value                | Default | Description                                                                                                                                                                     |
| -------------------- | ------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `bucket`             | `""`    | The bucket every workload reads: `gs://<bucket>` or `s3://<bucket>?region=<region>`.                                                                                            |
| `server.externalURL` | `""`    | The origin users reach tldr at, e.g. `https://docs.example.com`. The OIDC redirect URI is `<externalURL>/_/auth/callback`, and the route and ingress hosts default to its host. |

## Image and naming

| Value              | Default                            | Description                                                                     |
| ------------------ | ---------------------------------- | ------------------------------------------------------------------------------- |
| `image.repository` | `ghcr.io/bitwise-media-group/tldr` | The image repository.                                                           |
| `image.tag`        | `""`                               | The image tag; empty means `v<appVersion>`, the chart's own release.            |
| `image.digest`     | `""`                               | A digest (`sha256:…`) to pin instead of a tag; wins over `image.tag`.           |
| `image.pullPolicy` | `IfNotPresent`                     | The image pull policy.                                                          |
| `imagePullSecrets` | `[]`                               | Pull secrets for both workloads.                                                |
| `nameOverride`     | `""`                               | Replaces the chart name in `<fullname>` and the `app.kubernetes.io/name` label. |
| `fullnameOverride` | `""`                               | Replaces `<fullname>` outright.                                                 |

## Security context

Both workloads run with these. The defaults satisfy Pod Security `restricted`: the image is distroless static, runs as
`nonroot` and writes nothing to disk.

| Value                                      | Default                  |
| ------------------------------------------ | ------------------------ |
| `podSecurityContext.runAsNonRoot`          | `true`                   |
| `podSecurityContext.runAsUser`             | `65532`                  |
| `podSecurityContext.runAsGroup`            | `65532`                  |
| `podSecurityContext.fsGroup`               | `65532`                  |
| `podSecurityContext.seccompProfile`        | `{type: RuntimeDefault}` |
| `securityContext.allowPrivilegeEscalation` | `false`                  |
| `securityContext.readOnlyRootFilesystem`   | `true`                   |
| `securityContext.capabilities`             | `{drop: [ALL]}`          |

## Server

The `tldr serve` Deployment, its Service and its PodDisruptionBudget, all named `<fullname>`.

| Value                                                          | Default                                      | Description                                                                                                                                                                                                                                                                                                                         |
| -------------------------------------------------------------- | -------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `server.replicas`                                              | `2`                                          | Replicas. The server is stateless, so any number serve any request.                                                                                                                                                                                                                                                                 |
| `server.auth.mode`                                             | `required`                                   | Who can read (`--auth`): `required`, every page needs a sign-in; `optional`, anyone reads and the index offers a sign-in; `none`, no OIDC client and no sign-in, only for deployments where network access already controls who can connect. See [Sign-in](../concepts/serving.md#sign-in).                                         |
| `server.allowedGroups`                                         | `[]`                                         | Groups (the ID token's `groups` claim) allowed to sign in, as a list or a comma-separated string; empty admits every signed-in user. With `optional` they decide who may sign in, not who may read. Refused with `server.auth.mode: none`.                                                                                          |
| `server.oidc.secretName`                                       | `""`                                         | The Secret holding the OIDC client's `issuer`, `clientID` and `clientSecret` keys, mounted at `/etc/tldr/oidc`. Empty means `<fullname>-dex-client`, the Secret the `DexClient` produces. Unused with `server.auth.mode: none`, which mounts no Secret.                                                                             |
| `server.logLevel`                                              | `info`                                       | `debug`, `info`, `warn` or `error`.                                                                                                                                                                                                                                                                                                 |
| `server.gzipCacheMiB`                                          | `32`                                         | Memory per replica, in MiB, for site files kept gzipped (`--gzip-cache`): each is compressed once and then served from memory, at one bucket call per request rather than two. `0` serves site files as stored. Raise `server.resources.limits.memory` by as much. See [Capacity & cost](../concepts/capacity.md#sizing-a-replica). |
| `server.extraArgs`                                             | `[]`                                         | Appended to `tldr serve`, e.g. `--pointer-ttl=1m`, `--session-ttl=8h`.                                                                                                                                                                                                                                                              |
| `server.env`                                                   | `[]`                                         | Extra container env, after the telemetry env so it wins on a clash: any `OTEL_*` variable, for instance.                                                                                                                                                                                                                            |
| `server.serviceAccount.create`                                 | `true`                                       | Create the server's ServiceAccount.                                                                                                                                                                                                                                                                                                 |
| `server.serviceAccount.name`                                   | `""`                                         | Its name; empty means `<fullname>`. The cloud identity binding keys on it.                                                                                                                                                                                                                                                          |
| `server.serviceAccount.annotations`                            | `{}`                                         | E.g. `iam.gke.io/gcp-service-account` (GKE) or `eks.amazonaws.com/role-arn` (IRSA).                                                                                                                                                                                                                                                 |
| `server.automountServiceAccountToken`                          | `false`                                      | Mount the Kubernetes API token; tldr never calls the API.                                                                                                                                                                                                                                                                           |
| `server.service.type`                                          | `ClusterIP`                                  | The Service type.                                                                                                                                                                                                                                                                                                                   |
| `server.service.port`                                          | `8080`                                       | The Service port; the container always listens on 8080.                                                                                                                                                                                                                                                                             |
| `server.service.annotations`                                   | `{}`                                         | Service annotations.                                                                                                                                                                                                                                                                                                                |
| `server.resources`                                             | `50m`/`64Mi` requests, `500m`/`256Mi` limits | Container resources.                                                                                                                                                                                                                                                                                                                |
| `server.podDisruptionBudget.enabled`                           | `true`                                       | Create the PodDisruptionBudget.                                                                                                                                                                                                                                                                                                     |
| `server.podDisruptionBudget.minAvailable`                      | `1`                                          | Replicas kept through a drain.                                                                                                                                                                                                                                                                                                      |
| `server.topologySpread`                                        | `true`                                       | Spread replicas across nodes, best effort.                                                                                                                                                                                                                                                                                          |
| `server.podAnnotations`, `server.podLabels`                    | `{}`                                         | Extra pod metadata.                                                                                                                                                                                                                                                                                                                 |
| `server.nodeSelector`, `server.tolerations`, `server.affinity` | `{}`, `[]`, `{}`                             | Scheduling.                                                                                                                                                                                                                                                                                                                         |

## Cleanup

The `tldr cleanup` CronJob, `<fullname>-cleanup`. See [Publishing & cleanup](../concepts/publishing.md#cleanup).

| Value                                                             | Default                                      | Description                                                   |
| ----------------------------------------------------------------- | -------------------------------------------- | ------------------------------------------------------------- |
| `cleanup.enabled`                                                 | `true`                                       | Create the CronJob (and its ServiceAccount).                  |
| `cleanup.schedule`                                                | `17 3 * * *`                                 | The cron schedule.                                            |
| `cleanup.keep`                                                    | `3`                                          | Deploys to keep per site beside the live one.                 |
| `cleanup.logLevel`                                                | `info`                                       | `debug`, `info`, `warn` or `error`.                           |
| `cleanup.extraArgs`                                               | `[]`                                         | Appended to `tldr cleanup`, e.g. `--min-age=2h`, `--dry-run`. |
| `cleanup.env`                                                     | `[]`                                         | Extra container env, after the telemetry env.                 |
| `cleanup.serviceAccount.create`                                   | `true`                                       | Create the job's ServiceAccount.                              |
| `cleanup.serviceAccount.name`                                     | `""`                                         | Its name; empty means `<fullname>-cleanup`.                   |
| `cleanup.serviceAccount.annotations`                              | `{}`                                         | As for the server; this identity also needs delete access.    |
| `cleanup.automountServiceAccountToken`                            | `false`                                      | Mount the Kubernetes API token.                               |
| `cleanup.resources`                                               | `50m`/`64Mi` requests, `500m`/`256Mi` limits | Container resources.                                          |
| `cleanup.podAnnotations`, `cleanup.podLabels`                     | `{}`                                         | Extra pod metadata.                                           |
| `cleanup.nodeSelector`, `cleanup.tolerations`, `cleanup.affinity` | `{}`, `[]`, `{}`                             | Scheduling.                                                   |

## Routing

Enable one of the two, or route to the `<fullname>` Service yourself.

| Value                   | Default | Description                                       |
| ----------------------- | ------- | ------------------------------------------------- |
| `httpRoute.enabled`     | `false` | Create a Gateway API `HTTPRoute` to the Service.  |
| `httpRoute.parentRefs`  | `[]`    | The Gateways to attach to; required when enabled. |
| `httpRoute.hostnames`   | `[]`    | Empty means `server.externalURL`'s host.          |
| `httpRoute.annotations` | `{}`    | Route annotations.                                |
| `ingress.enabled`       | `false` | Create an `Ingress` to the Service.               |
| `ingress.className`     | `""`    | The IngressClass.                                 |
| `ingress.host`          | `""`    | Empty means `server.externalURL`'s host.          |
| `ingress.tls`           | `[]`    | The Ingress `tls` block, verbatim.                |
| `ingress.annotations`   | `{}`    | Ingress annotations.                              |

## Telemetry

OpenTelemetry for both workloads, written as the standard `OTEL_*` environment. Off by default: with no endpoint and no
Prometheus, logs go to stderr only. See [Observability](../concepts/observability.md).

| Value                                                     | Default         | Description                                                                                                                                                                  |
| --------------------------------------------------------- | --------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `telemetry.otlpEndpoint`                                  | `""`            | The OTLP collector, e.g. `http://otel-collector.observability:4318`. Empty exports nothing over OTLP.                                                                        |
| `telemetry.otlpProtocol`                                  | `http/protobuf` | `http/protobuf` or `grpc`.                                                                                                                                                   |
| `telemetry.traces`, `telemetry.metrics`, `telemetry.logs` | `true`          | Which signals go to the collector.                                                                                                                                           |
| `telemetry.sampleRatio`                                   | `1`             | The share of traces kept when the caller didn't decide (`parentbased_traceidratio`).                                                                                         |
| `telemetry.resourceAttributes`                            | `{}`            | Added to `OTEL_RESOURCE_ATTRIBUTES` beside `k8s.pod.name`, `k8s.namespace.name` and `k8s.node.name`, e.g. `deployment.environment.name`.                                     |
| `telemetry.prometheus.enabled`                            | `false`         | Serve the server's metrics for scraping on a container port named `metrics` instead of pushing them. Traces and logs still go to `otlpEndpoint`; the cleanup job keeps OTLP. |
| `telemetry.prometheus.port`                               | `9464`          | That port.                                                                                                                                                                   |

With telemetry on, the server's `service.name` is `<fullname>` and the job's `<fullname>-cleanup`.

## Integrations

| Value                           | Default         | Description                                                                                                                                                                                                                          |
| ------------------------------- | --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `dexClient.enabled`             | `false`         | Create a `dex.bitwisemedia.uk/v1alpha1` `DexClient` that registers tldr with dex, redirecting to `<externalURL>/_/auth/callback`; dex-client-controller writes the `<fullname>-dex-client` Secret. Leave off for any other provider. |
| `dexClient.displayName`         | `Documentation` | The client name dex shows at sign-in.                                                                                                                                                                                                |
| `gke.healthCheckPolicy.enabled` | `false`         | Create a `networking.gke.io/v1` `HealthCheckPolicy` so the GKE Gateway health-checks `/_/readyz` on port 8080 instead of `/`, which tldr answers with a sign-in redirect.                                                            |
| `cilium.networkPolicy.enabled`  | `false`         | Create a `CiliumNetworkPolicy` admitting the cluster's Cilium ingress (Gateway or Ingress, the `ingress` entity) to the server pods on port 8080.                                                                                    |

## The values file

```yaml
--8<-- "helm/tldr/values.yaml"
```
