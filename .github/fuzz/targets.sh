#!/usr/bin/env bash
# targets.sh lists the fuzz targets of a Go module, one line per target and
# architecture:
#
#	<arch> <package> <Target> <class>
#
# <package> is the import path relative to the module ("." for its root
# package) and <class> is core or other. The Fuzz workflow
# (.github/workflows/fuzz.yml) and the fuzz campaign (campaign.sh, next to
# this file) both take their targets from here, so they agree on the list
# and on the tiers.
#
# Usage: targets.sh [-C dir] [-t core|all] [-a archs] [-T tags] [-f regexp]
#
#   -C dir     the module's root directory (default: the current directory)
#   -t tier    core (the default): the core targets only; all: every target
#   -a archs   GOARCH values, separated by spaces or commas, or "both" for
#              amd64 and arm64 (default: go env GOARCH). GOOS is that of the
#              environment, so GOOS=linux lists what a Linux machine fuzzes.
#   -T tags    build tags, as for go list -tags (for example purego)
#   -f regexp  only the targets whose "<package>.<Target>" matches this
#              extended regexp, for example '^decoder\.FuzzDecode$'
#
# A target is a top-level func FuzzXxx(f *testing.F) in a test file that go
# list selects for the GOOS, GOARCH and tags, so build constraints apply:
# FuzzEncodeLevelsMatchGo is listed for amd64 only, FuzzEncodeNEONMatchesGo
# for arm64 only, and neither with the purego tag. Files that need cgo count
# unless CGO_ENABLED=0 is set: listing another architecture than the
# machine's would otherwise drop them, though the CI runners of both build
# with cgo.
#
# Without -f, the listing fails (exit status 1, a message on standard
# error) when it selects no target, or when a package of CORE_PACKAGES has
# no core target on one of the architectures: a renamed or moved package
# would otherwise drop out of the fuzzing unnoticed. With -f, an empty
# selection is only a warning. Usage errors exit with status 2.

set -euo pipefail

# The core tier, an extended regexp over "<package>.<Target>": the decoding
# path of untrusted input and the animation work of v2.2.0 (stages 1 to 4
# of the animation design). Every target of decoder and internal/container,
# the bitstream decoders of internal/vp8, internal/vp8l and internal/alpha,
# and the animation targets (FuzzAnim*, FuzzDemux*) in whatever package.
readonly CORE='^(decoder|internal/container)\.Fuzz|^internal/vp8\.FuzzDecode$|^internal/vp8l\.FuzzDecode|^internal/alpha\.FuzzAlpha$|\.FuzzAnim|\.FuzzDemux'

# Each of these packages must have a core target on every architecture.
readonly CORE_PACKAGES='decoder internal/container internal/vp8 internal/vp8l internal/alpha'

prog=${0##*/}

# On GitHub Actions the messages become annotations of the run.
error() {
  if [[ ${GITHUB_ACTIONS:-} == true ]]; then
    printf '::error::%s\n' "$*" >&2
  else
    printf '%s: %s\n' "${prog}" "$*" >&2
  fi
}

warning() {
  if [[ ${GITHUB_ACTIONS:-} == true ]]; then
    printf '::warning::%s\n' "$*" >&2
  else
    printf '%s: warning: %s\n' "${prog}" "$*" >&2
  fi
}

usage() {
  printf 'usage: %s [-C dir] [-t core|all] [-a archs] [-T tags] [-f regexp]\n' "${prog}" >&2
  printf 'See the comment at the top of %s.\n' "$0" >&2
  exit 2
}

dir=.
tier=core
archs=
tags=
filter=
while getopts ':C:t:a:T:f:h' opt; do
  case ${opt} in
    C) dir=${OPTARG} ;;
    t) tier=${OPTARG} ;;
    a) archs=${OPTARG} ;;
    T) tags=${OPTARG} ;;
    f) filter=${OPTARG} ;;
    *) usage ;;
  esac
done
shift $((OPTIND - 1))
if [[ $# -gt 0 ]]; then
  usage
fi

case ${tier} in
  core | all) ;;
  *)
    error "unknown tier ${tier} (core or all)"
    exit 2
    ;;
esac

if [[ -z ${archs} ]]; then
  archs=$(go env GOARCH)
fi
archs=${archs//,/ }
if [[ ${archs} == both ]]; then
  archs='amd64 arm64'
fi
for arch in ${archs}; do
  if ! [[ ${arch} =~ ^[a-z0-9]+$ ]]; then
    error "invalid architecture ${arch}"
    exit 2
  fi
done
if [[ -z ${archs// /} ]]; then
  error 'no architecture'
  exit 2
fi

if [[ -n ${filter} ]]; then
  case ${filter} in
    [\'\"]* | *[\'\"])
      error "extended regexp in quotes: ${filter} (give it without the quotes)"
      exit 2
      ;;
    *) ;;
  esac
  rc=0
  grep -Eq -- "${filter}" < /dev/null || rc=$?
  if [[ ${rc} -gt 1 ]]; then
    error "invalid extended regexp: ${filter}"
    exit 2
  fi
fi

cd "${dir}" || exit 2
if ! [[ -f go.mod ]]; then
  error "no go.mod in ${dir}: give the module's root directory"
  exit 2
fi

list=$(mktemp)
trap 'rm -f "${list}"' EXIT

# "<arch> <package> <Target> <class>" for every fuzz target of the module.
module=$(go list -m)
for arch in ${archs}; do
  # One "<import path><tab><test file>" line per test file.
  GOARCH=${arch} CGO_ENABLED=${CGO_ENABLED:-1} go list ${tags:+-tags "${tags}"} \
    -f '{{range .TestGoFiles}}{{$.ImportPath}}{{"\t"}}{{$.Dir}}/{{.}}{{"\n"}}{{end}}{{range .XTestGoFiles}}{{$.ImportPath}}{{"\t"}}{{$.Dir}}/{{.}}{{"\n"}}{{end}}' \
    ./... |
    while IFS=$'\t' read -r importpath file; do
      pkg=${importpath#"${module}"}
      pkg=${pkg#/}
      pkg=${pkg:-.}
      sed -n -E 's/^func (Fuzz[A-Za-z0-9_]*)\([A-Za-z_][A-Za-z0-9_]* \*testing\.F\).*/\1/p' "${file}" |
        while read -r target; do
          class=other
          if grep -Eq -- "${CORE}" <<< "${pkg}.${target}"; then
            class=core
          fi
          printf '%s %s %s %s\n' "${arch}" "${pkg}" "${target}" "${class}"
        done
    done >> "${list}"
done
sort -u -o "${list}" "${list}"

# A tier that lost a package of the decoding path would look like a clean
# run: fail it, unless -f narrows the selection on purpose.
if [[ -z ${filter} ]]; then
  for arch in ${archs}; do
    for p in ${CORE_PACKAGES}; do
      if ! awk -v a="${arch}" -v p="${p}" '$1 == a && $2 == p && $4 == "core" { f = 1 } END { exit !f }' "${list}"; then
        error "no core fuzz target of ${p} on ${arch} (see CORE and CORE_PACKAGES in .github/fuzz/targets.sh)"
        exit 1
      fi
    done
  done
fi

n=0
while read -r arch pkg target class; do
  if [[ ${tier} == core && ${class} != core ]]; then
    continue
  fi
  if [[ -n ${filter} ]] && ! grep -Eq -- "${filter}" <<< "${pkg}.${target}"; then
    continue
  fi
  printf '%s %s %s %s\n' "${arch}" "${pkg}" "${target}" "${class}"
  n=$((n + 1))
done < "${list}"

if [[ ${n} -eq 0 ]]; then
  if [[ -n ${filter} ]]; then
    warning "no fuzz target of the ${tier} tier matches ${filter}"
  else
    error "the ${tier} tier has no fuzz targets"
    exit 1
  fi
fi
