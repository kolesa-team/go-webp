# Security policy

go-webp decodes pictures that often come from untrusted sources, so a bug
that an input can trigger may be a vulnerability in the services that use
it. Please report such bugs privately, as described below, rather than in
a public issue.

## Supported versions

Security fixes are made in the latest minor release of v2 and published as
a new patch release of it. Older v2 minor releases do not get fixes: v2
keeps its API backward compatible, so update to the latest one.

| Version | Security fixes |
|---|---|
| latest v2 minor release ([releases](https://github.com/kolesa-team/go-webp/releases)) | yes |
| older v2 minor releases | no, update to the latest |
| v1 (cgo binding of libwebp, last release v1.0.6) | no |

v1 is a binding of the C library libwebp: report problems of libwebp itself
to libwebp, at [issues.webmproject.org](https://issues.webmproject.org)
(template "Security report").

## Reporting a vulnerability

Use GitHub's private vulnerability reporting:
[open a report](https://github.com/kolesa-team/go-webp/security/advisories/new)
(the "Report a vulnerability" button on the repository's Security tab). Only
the maintainers see it. Please do not open a public issue, pull request or
discussion about it until a fix is released.

Include what you can of:

- the go-webp version (tag or commit) and the Go version;
- GOOS/GOARCH and the CPU; whether the problem remains when built with
  `-tags purego` (which tells the assembly kernels apart from the Go code),
  and on amd64 whether it remains with `GODEBUG=cpu.avx512f=off` or
  `GODEBUG=cpu.avx2=off` (which lower the level of the kernels, see
  [Assembly and the `purego` tag](README.md#assembly-and-the-purego-tag));
- the input that triggers it (attach the file, or a fuzz corpus file), and
  the call that reads it, with its options;
- what happens: the panic and its stack trace, the memory or time used, or
  what else is wrong;
- whether libwebp 1.6 (`dwebp`) handles the same input correctly. Much of
  the codec is a port of libwebp, so a problem may be in both; we then report
  it to libwebp too, with you in copy if you wish.

## What to expect

go-webp has a single maintainer, so the following are aims, not
guarantees:

- an acknowledgement within 7 days;
- an assessment (is it a vulnerability, which versions are affected) within
  30 days;
- for a confirmed problem, a fix released as a patch of the latest v2 minor
  release, with a GitHub security advisory that credits you unless you
  prefer otherwise. We would like to agree the disclosure date with you, and
  ask you to keep the problem private until then.

## Scope

In scope: any input, however malformed, given to the decoder (the
`decoder` package; `webp.Decode`, `webp.DecodeConfig`, `webp.GetFeatures`
and their variants; `image.Decode` and `image.DecodeConfig` in a program
that imports the `webp` package) that makes it

- panic, or crash the process in any other way;
- read or write memory outside its buffers (for example in an assembly
  kernel), or return pixels left over from an earlier call through the
  library's buffer pools;
- allocate memory out of proportion to the picture the input declares, or
  before checking the sizes it declares;
- run for a time out of proportion to the size of the input or of the
  picture, or never return.

Data races inside the library under its documented concurrency rules, and
the same kinds of failure in the encoder given a valid `image.Image` and
valid options, are in scope too.

Out of scope:

- the memory and time a large but valid picture needs (4 bytes per pixel of
  output, for example): bounding the size of accepted pictures and inputs is
  up to the service; see [Running on a server](README.md#running-on-a-server);
- inputs read without a bound on their size, such as a request body without
  `http.MaxBytesReader`;
- output that differs from libwebp's on a valid input: that is an ordinary
  bug, please open an issue;
- problems of libwebp itself (see above), of the Go toolchain or of the
  standard library.

Crashes found by the project's own fuzzing are handled like other reports.
That fuzzing is a campaign before each release on a dedicated Linux,
macOS or Windows machine ([campaign.sh](.github/fuzz/campaign.sh)), plus
runs started by hand ([fuzz.yml](.github/workflows/fuzz.yml)), which file
the issues themselves.
