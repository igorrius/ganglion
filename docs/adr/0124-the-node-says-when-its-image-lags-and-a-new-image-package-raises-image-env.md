# ADR-0124: The node says when its image lags, and a release that adds an image package raises `image-env`

- **Status:** Accepted
- **Date:** 2026-12-12
- **Deciders:** Igor Artasevych
- **Spec:** [7.15](../spec.md#715-updating-the-node) (R-UPD-1, R-UPD-2, R-UPD-3, R-UPD-10); [ADR-0081](0081-update-the-node-from-signed-releases-at-the-owners-command.md), [ADR-0102](0102-the-images-binary-runs-when-it-is-not-older-than-the-active-release.md), [ADR-0122](0122-read-a-sent-pdf-with-pdftotext-in-the-sandbox-and-look-at-a-scanned-page.md); [#403](https://github.com/igorrius/ganglion/issues/403)

## Context

`/update install` replaces the node's binary only (ADR-0081); the image's
own packages stay as they were. A release states the image environment it
needs as `env` in `release.json`, the image carries its level in
`update/image-env`, and a node refuses a release whose `env` is above its
image's (R-UPD-3).

v0.12.0 added `poppler-utils` to the image for PDFs (ADR-0122) without
raising `image-env`, since a node without it answers that PDFs cannot be
read. On 2026-12-12 a live node turned out to run the v0.12.1 binary in
the 0.7.8 image: PDFs would not have worked, and nothing in the chat said
the image was behind. The owner expected the container to update itself.

Facts:

- The image's binary starts first and execs the active release
  (ADR-0102); it knows its own version, the release does not.
- The programs a release needs from its image are few and known in code
  (`pdftotext`, `pdftoppm`); `host.stats` already looks them up.
- An image older than this decision carries no version of its own for the
  release to read.

## Options

### A. Say it: `/update` and `/status` report a lagging image

The image's binary hands its version to the release it starts. `/update`
and `/status` say when the image is older than the running release and
which programs the node misses, and name the image to move to.

### B. Block it: a release that adds an image package raises `image-env`

The release process raises `update/image-env` whenever the image gains a
package a release relies on; a test keeps the level and the Dockerfile's
package list in step. `/update` then refuses the release on an older image
and says how to move the image.

### C. The node moves its own image

On Railway the node calls the platform's API with a token the owner gives
it and switches its service to the release's image.

## Comparison

| Criterion | A | B | C |
|---|---|---|---|
| The owner learns the image lags | yes, in `/update` and `/status` | yes, when a release needs it | no need: it moves |
| A release that needs a package lands on an old image | yes, with a warning | no | no |
| A release that does not need one still installs by `/update` | yes | yes | yes, by a redeploy |
| New secret and security boundary | none | none | a platform token that can redeploy the node |
| Works off Railway | yes | yes | no |

## Decision

**A and B** (owner, 2026-12-12). B keeps a release that needs a new
package off an old image; A covers what B cannot see: an image older than
this rule, a program removed by hand, a node run from source.

With it:

- The image's binary passes its version to the release it starts in the
  environment variable `GANGLION_IMAGE_VERSION`. A release run without it
  from a stored release reads its image as older than this decision.
- `/update` and `/status` say, when the node runs in an image:
  - the image is older than the running release, when it is;
  - which programs the node needs are missing and what for;
  - the image to move to: `ghcr.io/igorrius/ganglion:<running version>`,
    and on Railway, that the service's source image is changed.
- `update/image-env` is raised by every release whose image gains a
  package a release relies on; level 2 is `poppler-utils`. A test fails
  when the Dockerfile's runtime packages change without the level.
- A refused release names the image that carries its level.

## Security

- **Trust boundaries.** None new: the environment variable is set by the
  image's own binary when it execs the release, and only changes what the
  owner is told.
- **What an attacker controls.** Nothing here: a process that could set
  the node's environment already runs as the node.
- **Abuse cases:** a forged `GANGLION_IMAGE_VERSION` only changes a
  warning; the check that refuses a release reads the image's
  `image-env` file, which commands and modules cannot write.

## Consequences

- A node on an image older than level 2 refuses the next release until
  its image moves, once; images 0.12.0 and 0.12.1 carry poppler but level
  1, so they move too.
- The owner sees a lagging image in the chat without reading logs.
- Revisit C when moving images by hand becomes a burden.
