# Kubescape exceptions

`exceptions.json` lists the kubescape findings this repository accepts. JSON has no comments, so the reason for each
entry lives here, under a heading per entry name. Every entry is a design decision or a scanner limitation, not a fix
put off for later.

`mise run lint-helm` (`.mise/common/scripts/lint-helm.sh`) runs `helm lint` and `kubescape scan` on `helm/tldr`,
rendered with its default values, passing `--exceptions .kubescape/exceptions.json` and failing on findings at or above
`KUBESCAPE_SEVERITY` (default `high`). Each entry matches resources by `kind` and `name`; `name` is a regex whose
leading `.*` covers the release-name prefix kubescape renders (`release-name-tldr`).

## workloads-c0211-selinux-options-are-host-specific (C-0211)

The server Deployment and the cleanup CronJob already set a full security context: `runAsNonRoot`, uid/gid/fsGroup
65532, the `RuntimeDefault` seccomp profile, no privilege escalation, a read-only root filesystem and every capability
dropped, which is Pod Security `restricted`. What C-0211 still wants is `seLinuxOptions`, whose labels are specific to
the node's SELinux policy: a chart cannot pick values that are right on every cluster, and wrong ones stop the pod from
starting. A cluster that wants them sets them through `podSecurityContext`.

## images-c0236-c0237-signed-but-scanner-cannot-see-it (C-0236, C-0237)

Every `ghcr.io/bitwise-media-group/tldr` image is cosign-signed: releases keyless by the org's reusable release workflow
(goreleaser `docker_signs`), edge builds keyless by this repository's `release.yaml`. Kubescape checks signatures
against a cluster it is not connected to here, so it reports every image unsigned. Clusters verify the signature at
admission (an `ImageValidatingPolicy` in the manifests repository).
