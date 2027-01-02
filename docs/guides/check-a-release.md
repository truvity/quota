# Check what you install

How to check that the release workflow of quota's repository published the image and the chart you are about to run. Do it before you install or update. You need the [GitHub CLI](https://cli.github.com) and Docker.

## 1. Read the digests

The image's tag has no `v`. The digest to check is that of the multi-architecture index, the one a deployment pins, not that of one platform's image.

```sh
docker buildx imagetools inspect \
  ghcr.io/truvity/quota/images/quota-service:0.9.0
docker buildx imagetools inspect \
  ghcr.io/truvity/quota/charts/quota-service:0.9.0
```

## 2. Verify them

```sh
gh attestation verify \
  oci://ghcr.io/truvity/quota/images/quota-service@sha256:<digest> \
  --repo truvity/quota \
  --signer-workflow truvity/ci-workflows/.github/workflows/sign-images.yaml
gh attestation verify \
  oci://ghcr.io/truvity/quota/charts/quota-service@sha256:<digest> \
  --repo truvity/quota \
  --signer-workflow truvity/ci-workflows/.github/workflows/sign-images.yaml
```

A release archive that you downloaded is checked like this:

```sh
gh attestation verify quota_0.9.0_linux_amd64.tar.gz --repo truvity/quota
```

A check that passes proves that the release workflow of the repository published this digest or this file. For an image or the chart, the signing step is the shared workflow that the command names. It does not prove that the code is free of faults. Releases from v0.8.0 have these attestations for the service and its chart.

## 3. Pin what you checked

Put the image's digest in your values, so that the cluster runs what you checked:

```yaml
image:
  digest: sha256:<digest>
```

atoom's store driver is not part of quota's releases: these commands do not check it.

## The sidecar, an older way

Releases after v0.7.0 have attestations for the sidecar's image and for the two release archives. v0.7.0 and older have none. Up to v0.7.1 the image is `ghcr.io/truvity/quota/quota-sidecar`.

```sh
docker buildx imagetools inspect \
  ghcr.io/truvity/quota/images/quota-sidecar:0.9.0
gh attestation verify \
  oci://ghcr.io/truvity/quota/images/quota-sidecar@sha256:<digest> \
  --repo truvity/quota \
  --signer-workflow truvity/ci-workflows/.github/workflows/sign-images.yaml
```

**Next:** [older ways](older-ways.md). To go on installing, go back to [install](install.md).
