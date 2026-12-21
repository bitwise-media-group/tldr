# Deploy with Helm

The chart, `oci://ghcr.io/bitwise-media-group/tldr/charts/tldr`, installs the server Deployment (two replicas of
`tldr serve`), its Service and PodDisruptionBudget, the cleanup CronJob, one ServiceAccount for each, and, optionally,
an HTTPRoute or Ingress, a dex `DexClient`, a GKE `HealthCheckPolicy` and a `CiliumNetworkPolicy`. The chart version is
the app version, and the image tag defaults to `v<appVersion>`, so `--version X.Y.Z` pins both.

## Before you install

The chart creates no cloud resources. Three things come first.

### A bucket

GCS or S3, private. Versioning, with noncurrent versions expiring after a week or so, makes an overwritten `site.json`
or a pruned deploy recoverable.

### Bucket access for the two ServiceAccounts

The chart creates `<fullname>` for the server and `<fullname>-cleanup` for the CronJob (`tldr` and `tldr-cleanup` for a
release named `tldr`), so each can get only what it needs:

| Workload | GCS                          | S3                                                 |
| -------- | ---------------------------- | -------------------------------------------------- |
| server   | `roles/storage.objectViewer` | `s3:ListBucket`, `s3:GetObject`                    |
| cleanup  | `roles/storage.objectUser`   | `s3:ListBucket`, `s3:GetObject`, `s3:DeleteObject` |

On GKE, grant the KSAs' direct Workload Identity principals
(`principal://iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/<project>.svc.id.goog/subject/ns/<namespace>/sa/<name>`),
or annotate them with `iam.gke.io/gcp-service-account`. On EKS, create a Pod Identity association per ServiceAccount, or
annotate them with `eks.amazonaws.com/role-arn` for IRSA. The annotations go in `server.serviceAccount.annotations` and
`cleanup.serviceAccount.annotations`.

### An OIDC client

Readers sign in through an OIDC provider unless you set `server.auth.mode: none`, which serves every site to anyone who
can reach it, with no client and no sign-in: only for a deployment where network access already controls who can
connect, such as one behind a zero-trust proxy. With `optional`, anyone reads and signing in is offered. See
[Sign-in](../concepts/serving.md#sign-in).

Its redirect URI is `<server.externalURL>/_/auth/callback`. tldr requests the `openid`, `email`, `profile` and `groups`
scopes, and `server.allowedGroups` matches the ID token's `groups` claim. The server reads the client from a Secret with
three keys, `issuer`, `clientID` and `clientSecret`:

=== "dex (dex-client-controller)"

    Set `dexClient.enabled=true`. The chart's `DexClient` registers tldr with dex, and the controller writes the
    Secret, `<fullname>-dex-client`, which the server mounts by default. The pods wait in `ContainerCreating` until it
    exists.

=== "Any other provider"

    Register a confidential client with the provider, then create the Secret yourself and name it in
    `server.oidc.secretName`:

    ```sh
    kubectl create namespace tldr
    kubectl -n tldr create secret generic tldr-oidc \
      --from-literal=issuer=https://login.example.com \
      --from-literal=clientID=tldr \
      --from-literal=clientSecret="$CLIENT_SECRET"
    ```

The session cookie is sealed with a key derived from `clientSecret`, so rotating the secret signs everyone out.

## Install

```yaml title="values.yaml"
bucket: gs://my-docs # or s3://my-docs?region=eu-west-2

server:
  externalURL: https://docs.example.com
  allowedGroups: [engineering] # empty admits every signed-in user
  oidc:
    secretName: tldr-oidc # omit with dexClient.enabled

httpRoute:
  enabled: true
  parentRefs:
    - name: platform
      namespace: gateway
```

```sh
helm install tldr oci://ghcr.io/bitwise-media-group/tldr/charts/tldr \
  --version X.Y.Z --namespace tldr --create-namespace -f values.yaml
```

`bucket` and `server.externalURL` are the two values every install sets. The route's hostname defaults to
`externalURL`'s host; use `ingress` instead of `httpRoute` on a cluster without the Gateway API. Every value is listed
in [Helm chart values](../reference/helm-values.md).

Cloud-specific extras:

- **GKE Gateway**: set `gke.healthCheckPolicy.enabled=true`. The load balancer's default health check is `GET /`, which
  tldr answers with a sign-in redirect (in the default `required` mode), so every endpoint would look unhealthy; the
  policy points it at `/_/readyz`.
- **Cilium**: set `cilium.networkPolicy.enabled=true` to admit the cluster's Cilium ingress (Gateway or Ingress) to the
  server pods on port 8080.

## Check it came up

```sh
kubectl -n tldr rollout status deploy/tldr
kubectl -n tldr get deploy,svc,cronjob,httproute
curl -fsS https://docs.example.com/_/healthz
```

`https://docs.example.com/` then asks you to sign in (with `server.auth.mode: required`, the default), and lists nothing
until the first publish.

## Verify the chart before installing

The chart is signed keyless by this repository's `helm.yaml` workflow and carries a build-provenance attestation:

```sh
cosign verify ghcr.io/bitwise-media-group/tldr/charts/tldr:X.Y.Z \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github.com/bitwise-media-group/tldr/\.github/workflows/helm\.yaml@'

gh attestation verify oci://ghcr.io/bitwise-media-group/tldr/charts/tldr:X.Y.Z --owner bitwise-media-group
```

The image it deploys is verified as in [Releases & channels](../concepts/releases.md#verifying).

## Upgrading and removing

```sh
helm upgrade tldr oci://ghcr.io/bitwise-media-group/tldr/charts/tldr --version X.Y.Z -n tldr -f values.yaml
helm uninstall tldr -n tldr
```

Uninstalling removes the workloads and leaves the bucket, and every published site in it, untouched.

!!! tip "GitOps"

    A Flux `HelmRelease` over an `OCIRepository` of the chart works the same way, and the `OCIRepository` can verify the
    chart's signature with `verify.provider: cosign` and a `matchOIDCIdentity` of the identity above.
    [technical-docs-app-manifests](https://github.com/bitwise-media-group/technical-docs-app-manifests) is a worked
    example.

Next: [Publish a site](publish.md).
