#!/usr/bin/env bash
# campaign.sh runs one fuzz campaign of at most 24 hours on a dedicated
# machine (Linux; any architecture Go runs on). It is the release gate of
# go-webp: before a release is tagged, one campaign over the final code of
# the release branch, covering every fuzz target, must end without a new
# failure. The Fuzz workflow (.github/workflows/fuzz.yml) has no schedule,
# as the Actions budget cannot carry one; it fuzzes by hand only.
#
# Usage:
#
#	.github/fuzz/campaign.sh -d duration -o dir [options]
#
#   -d duration  wall-clock time of the whole campaign: 24h, 90m, 1h30m,
#                3600s or 3600; at most 24h, anything longer is refused
#   -o dir       output directory, outside the checkout (created if need
#                be). Running the script again with the same directory
#                resumes the campaign
#   -C dir       the checkout to fuzz (default: the one this script is in)
#   -t tier      core or all (default all), as targets.sh defines them
#   -c percent   with -t all, the share of the time for the core targets
#                (default 75); the other targets share the rest
#   -p percent   the share of each target's time to fuzz with -tags purego
#                (default 0)
#   -f regexp    only the targets whose "<package>.<Target>" matches this
#                extended regexp
#   -j cores     cores to use (default: all that nproc counts)
#   -w workers   fuzzing workers per go test process, its -parallel
#                (default 4)
#   -s dir       start the corpora from those in dir: an earlier campaign's
#                output directory, or a fuzz cache, $(go env GOCACHE)/fuzz
#   -n           print the plan and exit, without writing anything
#
# The targets are those targets.sh lists for this machine's GOOS and
# GOARCH: the copy in the checkout being fuzzed, else the one next to this
# script (so a release branch cut before targets.sh existed can be fuzzed
# with -C). With -t all the core targets share 75% of the time equally and
# the others the rest; the time of a target is split between a run without
# tags and, with -p, a run with -tags purego.
#
# The script runs about cores/workers go test -fuzz processes at once, each
# with -parallel workers, so that the workers add up to the cores. It starts
# the core targets first, never runs one target in two processes at once,
# and gives each job its planned fuzzing time scaled to fit the time left,
# counting the time a job spends besides fuzzing (the build and the start:
# at first a guess of 30 s, less in a short campaign, then the average
# measured). At the end of the duration it
# stops whatever still runs: the campaign takes no more than the duration,
# however often it is resumed.
#
# A job that finds a failing input ends; the campaign goes on with the
# others. The new failing inputs (the files the fuzzer writes into
# <package>/testdata/fuzz/<Target>/) are moved into the output directory,
# so the checkout stays as it was.
#
# SIGINT (Ctrl-C), SIGTERM or SIGHUP stops the jobs gracefully (the fuzzer
# keeps what it found) and ends the campaign; running the same command, or
# just "campaign.sh -o dir", resumes it: the finished jobs are skipped and
# a stopped job runs for the rest of its time. Resuming refuses other
# options or another commit than those the campaign started with. Do not
# stop it with SIGKILL: its go test processes would go on running (the next
# run stops them).
#
# Exit status: 0 when every job fuzzed without a failure; 1 when a job
# found a failing input or failed (the gate fails); 3 when the time ran out
# before every job could run; 128 + the signal number when stopped by a
# signal; 2 for a usage or setup error.
#
# The output directory:
#
#   summary.md, summary.tsv  per job: class, tags, planned and fuzzed
#                            seconds, executions, runs, status and the
#                            number of new failing inputs; rewritten after
#                            every job
#   crashers/                the new failing inputs, in the layout of the
#                            module: <package>/testdata/fuzz/<Target>/<file>
#   logs/<job>.<run>.log     the output of each go test run
#   gocache/                 the GOCACHE of the campaign: the build cache,
#                            and the corpora in gocache/fuzz/<import
#                            path>/<Target>, kept across restarts
#   env.txt                  per session: the commit, Go version, CPU, SIMD
#                            flags, cores and memory
#   campaign.log             what the script did, as it printed it
#   campaign.conf, plan.tsv  the options and the plan; state/ the progress
#
# On the machine, in tmux or screen (the release branch may lack this
# script if it was cut before it existed; then fuzz it with -C):
#
#	git clone https://github.com/kolesa-team/go-webp.git && cd go-webp
#	git worktree add ../release origin/release/v2.2.0
#	.github/fuzz/campaign.sh -C ../release -d 24h -o ~/fuzz-v2.2.0 -p 10
#
# To reproduce a failure, copy the failing inputs into the checkout and run
# the target's seed corpus, which includes them:
#
#	cp -R ~/fuzz-v2.2.0/crashers/. ../release/
#	cd ../release && go test -run '^FuzzDecode$' ./decoder
#
# To replay failing inputs or a corpus through tools that read plain files
# (dwebp, webpinfo, the anim_raw oracle), convert them with fuzzraw first:
#
#	go run ./internal/cmd/fuzzraw -o /tmp/raw \
#	    ~/fuzz-v2.2.0/crashers/decoder/testdata/fuzz/FuzzDecode \
#	    ~/fuzz-v2.2.0/gocache/fuzz/github.com/kolesa-team/go-webp/v2/decoder/FuzzDecode
#	for f in /tmp/raw/*; do
#	    mkdir -p "/tmp/out/${f##*/}" && anim_raw "$f" "/tmp/out/${f##*/}"
#	done

# No set -e: the campaign runs for hours, and a command that fails in a
# harmless way (a grep that finds nothing, a process already gone) must not
# end it. The failures that matter are checked where they happen.
set -u -o pipefail

# The campaign's clock: seconds since this run started (bash's SECONDS, no
# clock to read in a subshell that a Ctrl-C could kill). The setup counts.
SECONDS=0

readonly MAX_SECONDS=86400 # 24 hours: the longest campaign allowed
readonly TICK=2            # seconds between two looks at the jobs
readonly MIN_FUZZ=5        # the shortest fuzzing time a job is started for
readonly OVERHEAD_GUESS=30 # seconds a job spends besides fuzzing, until measured;
#                            a twentieth of a shorter campaign, at least 5
readonly JOB_GRACE=900     # a job running this long past its fuzzing time is hung
readonly STOP_WAIT=30      # seconds a stopped job has to exit before it is killed

prog=${0##*/}
LOGFILE=

die() {
  printf '%s: %s\n' "${prog}" "$*" >&2
  exit 2
}

stamp() {
  date -u +%Y-%m-%dT%H:%M:%SZ
}

# say prints a line with the time and appends it to campaign.log.
say() {
  local line
  line="$(stamp) $*"
  printf '%s\n' "${line}"
  if [[ -n ${LOGFILE} ]]; then
    printf '%s\n' "${line}" >> "${LOGFILE}"
  fi
}

usage() {
  printf 'usage: %s -d duration -o dir [-C dir] [-t core|all] [-c percent] [-p percent]\n' "${prog}" >&2
  printf '       [-f regexp] [-j cores] [-w workers] [-s dir] [-n]\n' >&2
  printf 'See the comment at the top of %s.\n' "$0" >&2
  exit 2
}

# parse_duration prints the seconds of 24h, 90m, 1h30m, 3600s or 3600.
parse_duration() {
  local s=$1 total=0 n
  if [[ ${s} =~ ^[0-9]{1,6}$ ]]; then
    printf '%d\n' "$((10#${s}))"
    return 0
  fi
  if [[ -z ${s} ]] || ! [[ ${s} =~ ^([0-9]{1,6}h)?([0-9]{1,6}m)?([0-9]{1,6}s)?$ ]]; then
    return 1
  fi
  while [[ ${s} =~ ^([0-9]+)([hms])(.*)$ ]]; do
    n=$((10#${BASH_REMATCH[1]}))
    case ${BASH_REMATCH[2]} in
      h) total=$((total + n * 3600)) ;;
      m) total=$((total + n * 60)) ;;
      *) total=$((total + n)) ;;
    esac
    s=${BASH_REMATCH[3]}
  done
  printf '%d\n' "${total}"
}

is_percent() {
  [[ $1 =~ ^[0-9]{1,3}$ ]] && [[ $((10#$1)) -le 100 ]]
}

ncpu() {
  nproc 2> /dev/null || getconf _NPROCESSORS_ONLN 2> /dev/null || sysctl -n hw.ncpu 2> /dev/null || echo 1
}

cpu_model() {
  local m=
  if command -v lscpu > /dev/null 2>&1; then
    m=$(lscpu 2> /dev/null | sed -n 's/^Model name:[[:space:]]*//p' | head -n 1)
  fi
  if [[ -z ${m} && -r /proc/cpuinfo ]]; then
    m=$(sed -n 's/^model name[[:space:]]*:[[:space:]]*//p' /proc/cpuinfo | head -n 1)
  fi
  if [[ -z ${m} ]]; then
    m=$(sysctl -n machdep.cpu.brand_string 2> /dev/null)
  fi
  printf '%s\n' "${m:-unknown}"
}

# cpu_flags prints the CPU's feature flags: /proc/cpuinfo's flags (x86) or
# Features (arm64), or on macOS the hw.optional sysctls that are set.
cpu_flags() {
  if [[ -r /proc/cpuinfo ]]; then
    grep -m 1 -E '^(flags|Features)[[:space:]]*:' /proc/cpuinfo | sed 's/^[^:]*:[[:space:]]*//'
  else
    sysctl -a 2> /dev/null | sed -n 's/^hw\.optional\.\([^:]*\): 1$/\1/p' | tr '\n' ' '
    echo
  fi
}

memory() {
  local kb
  if [[ -r /proc/meminfo ]]; then
    kb=$(sed -n 's/^MemTotal:[[:space:]]*\([0-9]*\) kB/\1/p' /proc/meminfo)
    printf '%d MiB\n' "$((kb / 1024))"
  else
    kb=$(sysctl -n hw.memsize 2> /dev/null || echo 0)
    printf '%d MiB\n' "$((kb / 1048576))"
  fi
}

# parse_log prints the fuzzing time in seconds and the executions of a go
# test -fuzz log, from its last "fuzz: elapsed: 1h2m3s, execs: N" lines.
parse_log() {
  if ! [[ -f $1 ]]; then
    echo '0 0'
    return
  fi
  awk '
    function seconds(s,   t, n, u) {
      t = 0
      while (match(s, /^[0-9]+[hms]/)) {
        n = substr(s, 1, RLENGTH - 1)
        u = substr(s, RLENGTH, 1)
        t += n * (u == "h" ? 3600 : (u == "m" ? 60 : 1))
        s = substr(s, RLENGTH + 1)
      }
      return t
    }
    /^fuzz: elapsed: / { e = $3; sub(/,$/, "", e); el = seconds(e); seen = 1 }
    /^fuzz: elapsed: [0-9hms]+, execs: [0-9]+ / { x = $5 }
    END { printf "%d %d %d\n", el, x, seen }
  ' "$1"
}

# ---- Options.

opt_d='' opt_o='' opt_C='' opt_t='' opt_c='' opt_p='' opt_f='' opt_j='' opt_w='' opt_s=''
dry=false
while getopts ':d:o:C:t:c:p:f:j:w:s:nh' opt; do
  case ${opt} in
    d) opt_d=${OPTARG} ;;
    o) opt_o=${OPTARG} ;;
    C) opt_C=${OPTARG} ;;
    t) opt_t=${OPTARG} ;;
    c) opt_c=${OPTARG} ;;
    p) opt_p=${OPTARG} ;;
    f) opt_f=${OPTARG} ;;
    j) opt_j=${OPTARG} ;;
    w) opt_w=${OPTARG} ;;
    s) opt_s=${OPTARG} ;;
    n) dry=true ;;
    *) usage ;;
  esac
done
shift $((OPTIND - 1))
if [[ $# -gt 0 ]]; then
  usage
fi

command -v go > /dev/null 2>&1 || die 'no go command in PATH'

script_dir=$(cd "$(dirname "$0")" && pwd -P) || die "cannot find the directory of $0"

# The script changes to the checkout: make the paths given absolute.
absolute() {
  case $1 in
    '' | /*) printf '%s\n' "$1" ;;
    *) printf '%s/%s\n' "${PWD}" "$1" ;;
  esac
}
opt_o=$(absolute "${opt_o}")
opt_s=$(absolute "${opt_s}")
opt_C=$(absolute "${opt_C}")

# A number given as 075 is 75.
number() {
  if [[ $1 =~ ^[0-9]{1,6}$ ]]; then
    printf '%d\n' "$((10#$1))"
  else
    printf '%s\n' "$1"
  fi
}
opt_c=$(number "${opt_c}")
opt_p=$(number "${opt_p}")
opt_j=$(number "${opt_j}")
opt_w=$(number "${opt_w}")

OUT=
conf_exists=false
if [[ -n ${opt_o} ]]; then
  if [[ -f ${opt_o}/campaign.conf ]]; then
    conf_exists=true
  fi
elif [[ ${dry} == false ]]; then
  usage
fi

# conf_get KEY prints the value of KEY in campaign.conf.
conf_get() {
  sed -n "s/^$1=//p" "${OUT}/campaign.conf" | head -n 1
}

# check_same NAME GIVEN STORED: a resumed campaign keeps its options.
check_same() {
  if [[ -n $2 && $2 != "$3" ]]; then
    die "${OUT} holds a campaign started with ${1} ${3}, not ${2}: give the same options, or none, or use another directory"
  fi
}

if [[ ${conf_exists} == true && ${dry} == false ]]; then
  OUT=$(cd "${opt_o}" && pwd -P) || die "cannot enter ${opt_o}"
  DURATION=$(conf_get duration)
  TIER=$(conf_get tier)
  CORE_PCT=$(conf_get core)
  PUREGO_PCT=$(conf_get purego)
  FILTER=$(conf_get filter)
  CORES=$(conf_get cores)
  WORKERS=$(conf_get workers)
  MODULE=$(conf_get module)
  COMMIT=$(conf_get commit)
  if [[ -n ${opt_d} ]]; then
    d=$(parse_duration "${opt_d}") || die "invalid duration ${opt_d}"
    check_same -d "${d}s" "${DURATION}s"
  fi
  check_same -t "${opt_t}" "${TIER}"
  check_same -c "${opt_c}" "${CORE_PCT}"
  check_same -p "${opt_p}" "${PUREGO_PCT}"
  check_same -f "${opt_f}" "${FILTER}"
  check_same -j "${opt_j}" "${CORES}"
  check_same -w "${opt_w}" "${WORKERS}"
  if [[ -n ${opt_C} ]]; then
    c=$(cd "${opt_C}" && pwd -P) || die "cannot enter ${opt_C}"
    check_same -C "${c}" "${MODULE}"
  fi
  if [[ -n ${opt_s} ]]; then
    die "-s seeds a new campaign only; ${OUT} holds one already"
  fi
else
  [[ -n ${opt_d} ]] || die 'give the duration with -d (at most 24h)'
  DURATION=$(parse_duration "${opt_d}") || die "invalid duration ${opt_d} (examples: 24h, 90m, 1h30m, 3600)"
  if [[ ${DURATION} -gt ${MAX_SECONDS} ]]; then
    die "a campaign runs at most 24h (${MAX_SECONDS} s), not ${opt_d}: the dedicated machine is lent for a day at most"
  fi
  if [[ ${DURATION} -lt 10 ]]; then
    die "a duration of ${opt_d} is too short"
  fi
  TIER=${opt_t:-all}
  case ${TIER} in
    core | all) ;;
    *) die "unknown tier ${TIER} (core or all)" ;;
  esac
  CORE_PCT=${opt_c:-75}
  is_percent "${CORE_PCT}" || die "-c takes a percentage from 0 to 100, not ${CORE_PCT}"
  PUREGO_PCT=${opt_p:-0}
  is_percent "${PUREGO_PCT}" || die "-p takes a percentage from 0 to 100, not ${PUREGO_PCT}"
  FILTER=${opt_f}
  if [[ -z ${opt_j} ]]; then
    opt_j=$(ncpu)
  fi
  CORES=${opt_j}
  [[ ${CORES} =~ ^[1-9][0-9]{0,3}$ ]] || die "-j takes a number of cores, not ${CORES}"
  WORKERS=${opt_w:-4}
  [[ ${WORKERS} =~ ^[1-9][0-9]{0,3}$ ]] || die "-w takes a number of workers, not ${WORKERS}"
  if [[ -n ${opt_C} ]]; then
    MODULE=$(cd "${opt_C}" && pwd -P) || die "cannot enter ${opt_C}"
  else
    MODULE=$(cd "${script_dir}/../.." && pwd -P) || die "cannot find the checkout of ${script_dir}"
  fi
  COMMIT=
fi

[[ -f ${MODULE}/go.mod ]] || die "no go.mod in ${MODULE}: give the checkout to fuzz with -C"
cd "${MODULE}" || die "cannot enter ${MODULE}"

# The targets.sh of the code being fuzzed, else the one next to this script.
TARGETS=${MODULE}/.github/fuzz/targets.sh
if ! [[ -f ${TARGETS} ]]; then
  TARGETS=${script_dir}/targets.sh
fi
[[ -f ${TARGETS} ]] || die "no targets.sh in ${MODULE}/.github/fuzz or ${script_dir}"

GIT=false
if git -C "${MODULE}" rev-parse --is-inside-work-tree > /dev/null 2>&1; then
  GIT=true
fi
head_commit() {
  if [[ ${GIT} == true ]]; then
    git -C "${MODULE}" rev-parse HEAD 2> /dev/null || echo unknown
  else
    echo unknown
  fi
}

# ---- The plan.

# slots N prints how many go test processes run at once for N targets:
# cores/workers, at least one, and no more than there are targets (one
# target never runs in two processes at once).
slots() {
  local w=${WORKERS} s
  if [[ ${w} -gt ${CORES} ]]; then
    w=${CORES}
  fi
  s=$((CORES / w))
  if [[ ${s} -gt $1 ]]; then
    s=$1
  fi
  printf '%d\n' "${s}"
}

# make_plan writes the plan, one tab-separated line per job: name, class,
# package, target, tags (- for none) and planned fuzzing seconds.
make_plan() {
  local tmp list pure arch pkg target class slug n ncore nother usable each_core each_other t p_time name nslots
  local -a P_PKG P_TARGET P_CLASS
  tmp=$(mktemp -d) || die 'cannot make a temporary directory'
  list=${tmp}/list
  pure=${tmp}/purego
  local -a args=(-C "${MODULE}" -t "${TIER}")
  if [[ -n ${FILTER} ]]; then
    args+=(-f "${FILTER}")
  fi
  arch=$(go env GOARCH) || die 'go env GOARCH failed'
  if ! bash "${TARGETS}" "${args[@]}" -a "${arch}" > "${list}"; then
    rm -rf "${tmp}"
    die 'listing the fuzz targets failed'
  fi
  : > "${pure}"
  if [[ ${PUREGO_PCT} -gt 0 ]]; then
    if ! bash "${TARGETS}" "${args[@]}" -a "${arch}" -T purego > "${pure}"; then
      rm -rf "${tmp}"
      die 'listing the fuzz targets with -tags purego failed'
    fi
  fi

  n=0 ncore=0 nother=0
  while read -r _ pkg target class; do
    P_PKG[n]=${pkg}
    P_TARGET[n]=${target}
    P_CLASS[n]=${class}
    n=$((n + 1))
    if [[ ${class} == core ]]; then
      ncore=$((ncore + 1))
    else
      nother=$((nother + 1))
    fi
  done < "${list}"
  if [[ ${n} -eq 0 ]]; then
    rm -rf "${tmp}"
    die 'no fuzz target to run'
  fi
  nslots=$(slots "${n}")

  # The fuzzing time of all jobs: the slots for the whole duration, less
  # the stop margin and a guess of each job's build and start.
  local njobs=${n} npure
  if [[ ${PUREGO_PCT} -gt 0 ]]; then
    npure=$(wc -l < "${pure}")
    njobs=$((n + npure))
  fi
  usable=$((nslots * (DURATION - STOP_MARGIN) - njobs * GUESS))
  if [[ ${ncore} -gt 0 && ${nother} -gt 0 ]]; then
    each_core=$((usable * CORE_PCT / 100 / ncore))
    each_other=$((usable * (100 - CORE_PCT) / 100 / nother))
  else
    each_core=$((usable / n))
    each_other=${each_core}
  fi

  local -a lines_core lines_core_pure lines_other lines_other_pure
  local i d p
  for ((i = 0; i < n; i++)); do
    pkg=${P_PKG[i]}
    target=${P_TARGET[i]}
    class=${P_CLASS[i]}
    t=${each_other}
    if [[ ${class} == core ]]; then
      t=${each_core}
    fi
    slug=${pkg//\//_}
    if [[ ${pkg} == . ]]; then
      slug=root
    fi
    name=${slug}.${target}
    d=${t}
    p=0
    if [[ ${PUREGO_PCT} -gt 0 ]] && awk -v p="${pkg}" -v t="${target}" '$2 == p && $3 == t { f = 1 } END { exit !f }' "${pure}"; then
      p_time=$((t * PUREGO_PCT / 100))
      if [[ ${p_time} -ge ${MIN_FUZZ} ]]; then
        p=${p_time}
        d=$((t - p))
      fi
    fi
    if [[ ${class} == core ]]; then
      if [[ ${d} -gt 0 ]]; then
        lines_core+=("${name}	${class}	${pkg}	${target}	-	${d}")
      fi
      if [[ ${p} -gt 0 ]]; then
        lines_core_pure+=("${name}.purego	${class}	${pkg}	${target}	purego	${p}")
      fi
    else
      if [[ ${d} -gt 0 ]]; then
        lines_other+=("${name}	${class}	${pkg}	${target}	-	${d}")
      fi
      if [[ ${p} -gt 0 ]]; then
        lines_other_pure+=("${name}.purego	${class}	${pkg}	${target}	purego	${p}")
      fi
    fi
    if [[ ${d} -lt ${MIN_FUZZ} && ${d} -gt 0 ]] || [[ ${t} -lt ${MIN_FUZZ} ]]; then
      rm -rf "${tmp}"
      die "${DURATION} s is too short for ${njobs} jobs run ${nslots} at a time: give a longer -d, fewer targets (-t core, -f) or more cores"
    fi
  done
  rm -rf "${tmp}"
  # The core targets first, so that a campaign stopped early has spent its
  # time on them.
  if [[ ${#lines_core[@]} -gt 0 ]]; then printf '%s\n' "${lines_core[@]}"; fi
  if [[ ${#lines_core_pure[@]} -gt 0 ]]; then printf '%s\n' "${lines_core_pure[@]}"; fi
  if [[ ${#lines_other[@]} -gt 0 ]]; then printf '%s\n' "${lines_other[@]}"; fi
  if [[ ${#lines_other_pure[@]} -gt 0 ]]; then printf '%s\n' "${lines_other_pure[@]}"; fi
}

# The time kept free at the end of the campaign to stop the last jobs: a
# twentieth of it, from two looks at the jobs to STOP_WAIT.
STOP_MARGIN=$((DURATION / 20))
if [[ ${STOP_MARGIN} -gt ${STOP_WAIT} ]]; then
  STOP_MARGIN=${STOP_WAIT}
elif [[ ${STOP_MARGIN} -lt $((2 * TICK)) ]]; then
  STOP_MARGIN=$((2 * TICK))
fi
# The first guess of the time a job spends besides fuzzing.
GUESS=$((DURATION / 20))
if [[ ${GUESS} -gt ${OVERHEAD_GUESS} ]]; then
  GUESS=${OVERHEAD_GUESS}
elif [[ ${GUESS} -lt ${MIN_FUZZ} ]]; then
  GUESS=${MIN_FUZZ}
fi

# count_targets prints the number of targets of a plan on standard input.
count_targets() {
  awk -F '\t' '!seen[$3 "." $4]++ { n++ } END { print n + 0 }'
}

if [[ ${dry} == true ]]; then
  plan=$(make_plan) || exit 2
  ntargets=$(printf '%s\n' "${plan}" | count_targets)
  nslots=$(slots "${ntargets}")
  printf 'Plan for %s: %s s, tier %s (core %s%%), purego %s%%; %s targets, %s go test processes at once on %s cores\n' \
    "${MODULE}" "${DURATION}" "${TIER}" "${CORE_PCT}" "${PUREGO_PCT}" "${ntargets}" "${nslots}" "${CORES}"
  printf '%s\n' "${plan}" | awk -F '\t' '{ printf "%-48s %-5s %-6s %7d s\n", $1, $2, $5, $6; s += $6 } END { printf "%d jobs, %d s of fuzzing in all\n", NR, s }'
  exit 0
fi

# ---- The output directory.

# inside DIR: DIR is the checkout or in it (go would walk the cache).
inside() {
  case $1/ in
    "${MODULE}"/*) die "the output directory $1 is inside the checkout ${MODULE}: put it elsewhere" ;;
    *) ;;
  esac
}
if [[ ${conf_exists} == false ]]; then
  inside "${opt_o}"
  mkdir -p "${opt_o}" || die "cannot make ${opt_o}"
  OUT=$(cd "${opt_o}" && pwd -P) || die "cannot enter ${opt_o}"
fi
inside "${OUT}"
mkdir -p "${OUT}/state/jobs" "${OUT}/logs" "${OUT}/crashers" "${OUT}/gocache" || die "cannot write to ${OUT}"
LOGFILE=${OUT}/campaign.log
export GOCACHE=${OUT}/gocache

# One campaign per directory at a time.
LOCK=${OUT}/state/lock
if ! mkdir "${LOCK}" 2> /dev/null; then
  other=$(cat "${LOCK}/pid" 2> /dev/null || true)
  if [[ -n ${other} ]] && kill -0 "${other}" 2> /dev/null; then
    die "another campaign (pid ${other}) is running in ${OUT}"
  fi
fi
echo "$$" > "${LOCK}/pid" || die "cannot write ${LOCK}/pid"

HEAD=$(head_commit)
if [[ ${conf_exists} == false ]]; then
  if ! plan=$(make_plan); then
    rm -rf "${LOCK}"
    exit 2
  fi
  printf '%s\n' "${plan}" > "${OUT}/plan.tsv"
  started=$(stamp)
  {
    echo "duration=${DURATION}"
    echo "tier=${TIER}"
    echo "core=${CORE_PCT}"
    echo "purego=${PUREGO_PCT}"
    echo "filter=${FILTER}"
    echo "cores=${CORES}"
    echo "workers=${WORKERS}"
    echo "module=${MODULE}"
    echo "commit=${HEAD}"
    echo "started=${started}"
  } > "${OUT}/campaign.conf.tmp" || die "cannot write ${OUT}/campaign.conf"
  mv "${OUT}/campaign.conf.tmp" "${OUT}/campaign.conf" || die "cannot write ${OUT}/campaign.conf"
  COMMIT=${HEAD}
  echo 0 > "${OUT}/state/consumed"
  if [[ -n ${opt_s} ]]; then
    src=${opt_s}
    if [[ -d ${opt_s}/gocache/fuzz ]]; then
      src=${opt_s}/gocache/fuzz
    fi
    [[ -d ${src} ]] || die "no corpus in ${opt_s}"
    mkdir -p "${GOCACHE}/fuzz" || die "cannot make ${GOCACHE}/fuzz"
    cp -R "${src}/." "${GOCACHE}/fuzz/" || die "cannot copy the corpora of ${src}"
    say "corpora copied from ${src}"
  fi
elif [[ ${HEAD} != "${COMMIT}" ]]; then
  rm -rf "${LOCK}"
  die "the checkout is at ${HEAD}, the campaign in ${OUT} started at ${COMMIT}: one campaign fuzzes one commit; use another directory"
fi

# ---- The session.

modified=clean
if [[ ${GIT} == true ]]; then
  changes=$(git -C "${MODULE}" status --porcelain --untracked-files=no 2> /dev/null || true)
  if [[ -n ${changes} ]]; then
    modified='modified (uncommitted changes)'
  fi
fi
branch=$(git -C "${MODULE}" rev-parse --abbrev-ref HEAD 2> /dev/null || echo unknown)
gover=$(go version)
goenv=$(go env GOOS GOARCH GOAMD64 GOARM64 CGO_ENABLED |
  awk 'BEGIN { split("GOOS GOARCH GOAMD64 GOARM64 CGO_ENABLED", k) } $0 != "" { printf "%s%s=%s", (n++ ? " " : ""), k[NR], $0 }')
cpu=$(cpu_model)
flags=$(cpu_flags)
# The flags that choose go-webp's kernels: x86 SSE4.1, AVX2 and AVX-512
# (BW, VL, VBMI); arm64 NEON (asimd).
simd=$(printf '%s\n' "${flags}" | tr ' ' '\n' | grep -x -E 'sse4_1|avx2|avx512f|avx512bw|avx512vl|avx512vbmi|asimd|sve|sve2|neon|AdvSIMD|avx2_0|avx512vbmi' | sort -u | tr '\n' ' ')
mem=$(memory)
allcpu=$(ncpu)
session_stamp=$(stamp)
{
  echo "## session ${session_stamp}, pid $$"
  echo "commit: ${HEAD} (${branch}), ${modified}"
  echo "go: ${gover}; ${goenv}"
  echo "GODEBUG=${GODEBUG:-} GOFLAGS=${GOFLAGS:-}"
  echo "cpu: ${cpu}; ${allcpu} cores online, ${CORES} used; memory ${mem}"
  echo "simd: ${simd}"
  echo "cpu flags: ${flags}"
  echo
} >> "${OUT}/env.txt"

# The jobs, from plan.tsv, and their state.
NJ=0
declare -a J_NAME J_CLASS J_PKG J_TARGET J_TAGS J_PLAN
declare -a J_STATUS J_WALL J_FUZZ J_EXECS J_RUNS J_CRASH J_PID
declare -a J_START J_FZ J_LIMIT J_REASON J_KILLAT J_TRIED
while IFS=$'\t' read -r name class pkg target tags planned; do
  J_NAME[NJ]=${name}
  J_CLASS[NJ]=${class}
  J_PKG[NJ]=${pkg}
  J_TARGET[NJ]=${target}
  J_TAGS[NJ]=${tags}
  J_PLAN[NJ]=${planned}
  J_STATUS[NJ]=pending
  J_WALL[NJ]=0
  J_FUZZ[NJ]=0
  J_EXECS[NJ]=0
  J_RUNS[NJ]=0
  J_CRASH[NJ]=0
  J_PID[NJ]=0
  if [[ -f ${OUT}/state/jobs/${name} ]]; then
    read -r st wall fuzz execs runs crashers pid < "${OUT}/state/jobs/${name}"
    J_STATUS[NJ]=${st:-pending}
    J_WALL[NJ]=${wall:-0}
    J_FUZZ[NJ]=${fuzz:-0}
    J_EXECS[NJ]=${execs:-0}
    J_RUNS[NJ]=${runs:-0}
    J_CRASH[NJ]=${crashers:-0}
    J_PID[NJ]=${pid:-0}
  fi
  J_START[NJ]=0
  J_FZ[NJ]=0
  J_LIMIT[NJ]=0
  J_REASON[NJ]=
  J_KILLAT[NJ]=0
  J_TRIED[NJ]=false
  NJ=$((NJ + 1))
done < "${OUT}/plan.tsv"
[[ ${NJ} -gt 0 ]] || die "${OUT}/plan.tsv has no jobs"
ntargets=$(count_targets < "${OUT}/plan.tsv")
SLOTS=$(slots "${ntargets}")
# The cores, spread over the slots: the workers of the processes running
# at once add up to them.
declare -a S_JOB S_PAR
for ((k = 0; k < SLOTS; k++)); do
  S_JOB[k]=-1
  S_PAR[k]=$((CORES / SLOTS + (k < CORES % SLOTS ? 1 : 0)))
done

save_job() {
  local j=$1 f=${OUT}/state/jobs/${J_NAME[$1]}
  printf '%s %d %d %d %d %d %d\n' "${J_STATUS[j]}" "${J_WALL[j]}" "${J_FUZZ[j]}" "${J_EXECS[j]}" \
    "${J_RUNS[j]}" "${J_CRASH[j]}" "${J_PID[j]}" > "${f}.tmp" && mv "${f}.tmp" "${f}"
}

corpus_dir() {
  printf '%s/testdata/fuzz/%s\n' "${MODULE}/${J_PKG[$1]}" "${J_TARGET[$1]}"
}

# collect_crashers J moves the failing inputs J's last run wrote (files of
# testdata/fuzz/<Target> not there before it started) into crashers/ and
# prints their number.
collect_crashers() {
  local j=$1 dir dest before f c=0
  dir=$(corpus_dir "${j}")
  before=${OUT}/state/jobs/${J_NAME[j]}.before
  dest=${OUT}/crashers/${J_PKG[j]}/testdata/fuzz/${J_TARGET[j]}
  if [[ -d ${dir} ]]; then
    for f in "${dir}"/*; do
      [[ -f ${f} ]] || continue
      if [[ -f ${before} ]] && grep -Fqx -- "${f##*/}" "${before}"; then
        continue
      fi
      mkdir -p "${dest}" && cp -p "${f}" "${dest}/" && rm -f "${f}" && c=$((c + 1))
    done
    # The directories the fuzzer made, if empty now.
    rmdir "${dir}" "${dir%/*}" "${dir%/*/*}" 2> /dev/null
  fi
  printf '%d\n' "${c}"
}

# finish_job J STATUS_CODE WALL records the end of J's run.
finish_job() {
  local j=$1 rc=$2 wall=$3 log parsed el ex seen c status
  log=${OUT}/logs/${J_NAME[j]}.${J_RUNS[j]}.log
  parsed=$(parse_log "${log}")
  read -r el ex seen <<< "${parsed}"
  c=$(collect_crashers "${j}")
  if [[ ${c} -gt 0 ]]; then
    status=crash
  else
    case ${J_REASON[j]} in
      timeout) status=timeout ;;
      stop | recovered) status=stopped ;;
      deadline) status='cut' ;;
      *)
        if [[ ${rc} -eq 0 && ${seen} -eq 1 ]]; then
          status=ok
        else
          status=fail
        fi
        ;;
    esac
  fi
  J_WALL[j]=$((J_WALL[j] + wall))
  J_FUZZ[j]=$((J_FUZZ[j] + el))
  J_EXECS[j]=$((J_EXECS[j] + ex))
  J_CRASH[j]=$((J_CRASH[j] + c))
  # Stopped before it fuzzed at all: it has not run.
  if [[ (${status} == cut || ${status} == stopped) && ${J_FUZZ[j]} -eq 0 ]]; then
    status=pending
  fi
  J_STATUS[j]=${status}
  J_PID[j]=0
  save_job "${j}"
  local msg="${J_NAME[j]}: ${status} (exit ${rc}) after ${wall} s, fuzzed ${el} s, ${ex} execs"
  if [[ ${c} -gt 0 ]]; then
    msg="${msg}; ${c} new failing inputs in crashers/${J_PKG[j]}/testdata/fuzz/${J_TARGET[j]}"
  fi
  if [[ ${status} == fail || ${status} == crash || ${status} == timeout ]]; then
    msg="${msg}; log: logs/${J_NAME[j]}.${J_RUNS[j]}.log"
  fi
  say "${msg}"
  # The time a job spends besides fuzzing, for the jobs still to start.
  if [[ ${status} == ok && ${wall} -ge ${el} ]]; then
    OV_SUM=$((OV_SUM + wall - el))
    OV_N=$((OV_N + 1))
    set_overhead
    echo "${OV_SUM} ${OV_N}" > "${OUT}/state/overhead"
  fi
}

# launch_job J SLOT FUZZTIME starts J in a process group of its own.
launch_job() {
  local j=$1 k=$2 fz=$3 log dir t
  J_RUNS[j]=$((J_RUNS[j] + 1))
  log=${OUT}/logs/${J_NAME[j]}.${J_RUNS[j]}.log
  dir=$(corpus_dir "${j}")
  if [[ -d ${dir} ]]; then
    ls -1 "${dir}" > "${OUT}/state/jobs/${J_NAME[j]}.before"
  else
    : > "${OUT}/state/jobs/${J_NAME[j]}.before"
  fi
  local -a cmd=(go test -run '^$' -fuzz "^${J_TARGET[j]}\$" -fuzztime "${fz}s" -parallel "${S_PAR[k]}" -timeout 30m)
  if [[ ${J_TAGS[j]} != - ]]; then
    cmd+=(-tags "${J_TAGS[j]}")
  fi
  cmd+=("./${J_PKG[j]}")
  t=$(stamp)
  printf '# %s: %s (run %d, started %s)\n' "${J_NAME[j]}" "${cmd[*]}" "${J_RUNS[j]}" "${t}" > "${log}"
  # With job control on, the job gets a process group of its own: a stop
  # signals the group (go, the test binary and its fuzzing workers), and
  # a Ctrl-C at the terminal reaches only this script.
  set -m
  "${cmd[@]}" >> "${log}" 2>&1 < /dev/null &
  J_PID[j]=$!
  set +m
  t=${SECONDS}
  J_START[j]=${t}
  J_FZ[j]=${fz}
  J_LIMIT[j]=$((t + fz + JOB_GRACE))
  J_REASON[j]=
  J_KILLAT[j]=0
  J_TRIED[j]=true
  J_STATUS[j]=running
  S_JOB[k]=${j}
  save_job "${j}"
  say "${J_NAME[j]}: started, ${fz} s of fuzzing with -parallel ${S_PAR[k]} (run ${J_RUNS[j]}, pid ${J_PID[j]})"
}

# stop_job J REASON asks J's process group to stop.
stop_job() {
  local j=$1
  if [[ -n ${J_REASON[j]} ]]; then
    return
  fi
  J_REASON[j]=$2
  J_KILLAT[j]=$((SECONDS + STOP_WAIT))
  kill -INT -- "-${J_PID[j]}" 2> /dev/null || kill -INT "${J_PID[j]}" 2> /dev/null || true
}

# A job left "running" by a session that ended without stopping it (the
# script killed, the machine restarted): stop what may remain of it and
# count what its log shows.
# The time a job spends besides fuzzing (the build, the start, the end):
# the average over the jobs that ran their time, in all sessions.
OV_SUM=0
OV_N=0
OVERHEAD=${GUESS}
set_overhead() {
  if [[ ${OV_N} -gt 0 ]]; then
    OVERHEAD=$((OV_SUM / OV_N))
  fi
  if [[ ${OVERHEAD} -lt ${MIN_FUZZ} ]]; then
    OVERHEAD=${MIN_FUZZ}
  fi
}
if [[ -f ${OUT}/state/overhead ]]; then
  read -r OV_SUM OV_N < "${OUT}/state/overhead"
  [[ ${OV_SUM} =~ ^[0-9]+$ && ${OV_N} =~ ^[0-9]+$ ]] || OV_SUM=0 OV_N=0
fi
set_overhead

# ours J: J's process group still exists and runs its fuzz target (after
# a restart of the machine, the number may belong to another program).
ours() {
  local pid=${J_PID[$1]}
  [[ ${pid} -gt 0 ]] || return 1
  ps -ax -o pgid= -o command= 2> /dev/null |
    awk -v g="${pid}" -v t="${J_TARGET[$1]}" '$1 == g && index($0, "fuzz") && index($0, t) { f = 1 } END { exit !f }'
}

for ((j = 0; j < NJ; j++)); do
  if [[ ${J_STATUS[j]} == running ]]; then
    if ours "${j}"; then
      say "${J_NAME[j]}: stopping the go test left running by an earlier session (process group ${J_PID[j]})"
      kill -INT -- "-${J_PID[j]}" 2> /dev/null || true
      sleep 5
      if ours "${j}"; then
        kill -KILL -- "-${J_PID[j]}" 2> /dev/null || true
      fi
    fi
    J_REASON[j]=recovered
    parsed=$(parse_log "${OUT}/logs/${J_NAME[j]}.${J_RUNS[j]}.log")
    read -r el _ _ <<< "${parsed}"
    finish_job "${j}" 1 "${el}"
  fi
done

# write_summary rewrites summary.tsv and summary.md.
write_summary() {
  local j st tsv=${OUT}/summary.tsv md=${OUT}/summary.md used total_fuzz=0 total_execs=0
  local n_ok=0 n_fail=0 n_open=0 verdict
  used=$(cat "${OUT}/state/consumed" 2> /dev/null || echo 0)
  {
    printf 'job\tclass\ttags\tplanned_s\twall_s\tfuzz_s\texecs\truns\tstatus\tcrashers\n'
    for ((j = 0; j < NJ; j++)); do
      printf '%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%s\t%d\n' "${J_NAME[j]}" "${J_CLASS[j]}" "${J_TAGS[j]}" \
        "${J_PLAN[j]}" "${J_WALL[j]}" "${J_FUZZ[j]}" "${J_EXECS[j]}" "${J_RUNS[j]}" "${J_STATUS[j]}" "${J_CRASH[j]}"
    done
  } > "${tsv}.tmp" && mv "${tsv}.tmp" "${tsv}"
  for ((j = 0; j < NJ; j++)); do
    st=${J_STATUS[j]}
    total_fuzz=$((total_fuzz + J_FUZZ[j]))
    total_execs=$((total_execs + J_EXECS[j]))
    case ${st} in
      ok | cut) n_ok=$((n_ok + 1)) ;;
      crash | fail | timeout) n_fail=$((n_fail + 1)) ;;
      *) n_open=$((n_open + 1)) ;;
    esac
  done
  if [[ ${n_fail} -gt 0 ]]; then
    verdict="FAILED: ${n_fail} of ${NJ} jobs found a failing input or failed"
  elif [[ ${n_open} -gt 0 ]]; then
    verdict="INCOMPLETE: ${n_open} of ${NJ} jobs have not run their time (resume, or start a longer campaign)"
  else
    verdict="PASSED: all ${NJ} jobs fuzzed without a failure"
  fi
  {
    echo "# Fuzz campaign"
    echo
    echo "- Directory: \`${OUT}\`"
    echo "- Commit: ${COMMIT} (${branch}), ${modified}"
    echo "- Go: ${gover}; ${goenv}"
    echo "- CPU: ${cpu}; ${CORES} of ${allcpu} cores, ${SLOTS} go test processes at once; memory ${mem}"
    echo "- SIMD: ${simd}"
    echo "- Plan: tier ${TIER} (core ${CORE_PCT}%), purego ${PUREGO_PCT}%${FILTER:+, targets matching \`${FILTER}\`}; ${DURATION} s"
    echo "- Time used: ${used} s of ${DURATION} s; fuzzed ${total_fuzz} s in all jobs, ${total_execs} executions"
    echo "- Result: **${verdict}**"
    echo
    echo "| Job | Class | Tags | Planned s | Fuzzed s | Execs | Runs | Status | New failing inputs |"
    echo "|---|---|---|---:|---:|---:|---:|---|---:|"
    for ((j = 0; j < NJ; j++)); do
      printf '| %s | %s | %s | %d | %d | %d | %d | %s | %d |\n' "${J_NAME[j]}" "${J_CLASS[j]}" "${J_TAGS[j]}" \
        "${J_PLAN[j]}" "${J_FUZZ[j]}" "${J_EXECS[j]}" "${J_RUNS[j]}" "${J_STATUS[j]}" "${J_CRASH[j]}"
    done
    if [[ ${n_fail} -gt 0 ]]; then
      echo
      echo "The new failing inputs are in \`crashers/\`, in the layout of the module, and each job's"
      echo "output in \`logs/\`. To reproduce: \`cp -R ${OUT}/crashers/. <checkout>\`, then"
      echo "\`go test -run '^<Target>\$' ./<package>\` in the checkout."
    fi
    echo
    echo "Statuses: ok, fuzzed its time; cut, stopped at the end of the campaign's time; crash, found"
    echo "failing inputs; fail, failed without one (a build error, a failing seed; see its log);"
    echo "timeout, ran ${JOB_GRACE} s past its fuzzing time; stopped, stopped by a signal (resumes);"
    echo "pending, not run yet."
  } > "${md}.tmp" && mv "${md}.tmp" "${md}"
  RESULT_FAIL=${n_fail}
  RESULT_OPEN=${n_open}
  VERDICT=${verdict}
}

# The end of this session, on the clock of SECONDS, which started with the
# script: the time left of the campaign.
consumed0=$(cat "${OUT}/state/consumed" 2> /dev/null || echo 0)
[[ ${consumed0} =~ ^[0-9]+$ ]] || consumed0=0
remaining=$((DURATION - consumed0))
END_AT=${remaining}
STOP_AT=$((END_AT - STOP_MARGIN))

# A signal makes the loop below stop the jobs and end the session.
SIGNALED=''
trap 'SIGNALED=${SIGNALED:-INT}' INT
trap 'SIGNALED=${SIGNALED:-TERM}' TERM
trap 'SIGNALED=${SIGNALED:-HUP}' HUP
# Output to a closed pipe (a tee that died) must not kill the campaign. A
# handler rather than an ignored signal, which the jobs would inherit.
trap ':' PIPE

# On any exit, leave no go test running and free the directory.
# shellcheck disable=SC2329 # run by the EXIT trap
cleanup() {
  local j any=false
  for ((j = 0; j < NJ; j++)); do
    if [[ ${J_STATUS[j]} == running && ${J_PID[j]} -gt 0 ]]; then
      kill -INT -- "-${J_PID[j]}" 2> /dev/null || true
      any=true
    fi
  done
  if [[ ${any} == true ]]; then
    sleep 3
    for ((j = 0; j < NJ; j++)); do
      if [[ ${J_STATUS[j]} == running && ${J_PID[j]} -gt 0 ]]; then
        kill -KILL -- "-${J_PID[j]}" 2> /dev/null || true
      fi
    done
  fi
  rm -rf "${LOCK}"
}
trap cleanup EXIT

say "campaign in ${OUT}: ${MODULE} at ${COMMIT}, ${NJ} jobs, ${SLOTS} at once on ${CORES} cores; ${remaining} s left of ${DURATION} s"

# resumable J: J has fuzzing time left to run.
resumable() {
  case ${J_STATUS[$1]} in
    pending | stopped | cut) [[ $((J_PLAN[$1] - J_FUZZ[$1])) -ge ${MIN_FUZZ} ]] ;;
    *) return 1 ;;
  esac
}

# A stopped job that has fuzzed nearly all its time is done.
for ((j = 0; j < NJ; j++)); do
  case ${J_STATUS[j]} in
    stopped | cut)
      if ! resumable "${j}"; then
        J_STATUS[j]=ok
        save_job "${j}"
      fi
      ;;
    *) ;;
  esac
done

out_of_time=false
if [[ $((STOP_AT - SECONDS)) -lt $((MIN_FUZZ + OVERHEAD)) ]]; then
  say "the campaign's time is used up: ${consumed0} s of ${DURATION} s, too little left to start a job"
  out_of_time=true
fi

while :; do
  t=${SECONDS}
  echo "$((consumed0 + t))" > "${OUT}/state/consumed.tmp" && mv "${OUT}/state/consumed.tmp" "${OUT}/state/consumed"

  # Collect the jobs that ended.
  running=0
  for ((k = 0; k < SLOTS; k++)); do
    j=${S_JOB[k]}
    if [[ ${j} -lt 0 ]]; then
      continue
    fi
    if kill -0 "${J_PID[j]}" 2> /dev/null; then
      running=$((running + 1))
      continue
    fi
    rc=0
    wait "${J_PID[j]}" || rc=$?
    if [[ -n ${J_REASON[j]} ]]; then
      # Whatever of the group outlived its leader.
      kill -KILL -- "-${J_PID[j]}" 2> /dev/null || true
    fi
    finish_job "${j}" "${rc}" "$((t - J_START[j]))"
    S_JOB[k]=-1
    write_summary
  done

  # Stop on a signal, at the end of the time, or a job that hangs; kill
  # what does not stop in time.
  for ((k = 0; k < SLOTS; k++)); do
    j=${S_JOB[k]}
    if [[ ${j} -lt 0 ]]; then
      continue
    fi
    if [[ -n ${SIGNALED} ]]; then
      stop_job "${j}" stop
    elif [[ ${t} -ge ${STOP_AT} ]]; then
      stop_job "${j}" deadline
    elif [[ ${t} -ge ${J_LIMIT[j]} ]]; then
      say "${J_NAME[j]}: still running ${JOB_GRACE} s after its fuzzing time: stopping it"
      stop_job "${j}" timeout
    fi
    if [[ -n ${J_REASON[j]} ]] && { [[ ${t} -ge ${J_KILLAT[j]} ]] || [[ ${t} -ge ${END_AT} ]]; }; then
      kill -KILL -- "-${J_PID[j]}" 2> /dev/null || kill -KILL "${J_PID[j]}" 2> /dev/null || true
    fi
  done
  if [[ ${t} -ge ${STOP_AT} ]]; then
    out_of_time=true
  fi

  # Start jobs on the free slots.
  if [[ -z ${SIGNALED} && ${out_of_time} == false ]]; then
    for ((k = 0; k < SLOTS; k++)); do
      if [[ ${S_JOB[k]} -ge 0 ]]; then
        continue
      fi
      # The first job, in plan order, with time left and whose target is
      # not running in another process.
      pick=-1
      for ((j = 0; j < NJ; j++)); do
        if [[ ${J_TRIED[j]} == true ]] || ! resumable "${j}"; then
          continue
        fi
        busy=false
        for ((m = 0; m < SLOTS; m++)); do
          i=${S_JOB[m]}
          if [[ ${i} -ge 0 && ${J_PKG[i]} == "${J_PKG[j]}" && ${J_TARGET[i]} == "${J_TARGET[j]}" ]]; then
            busy=true
          fi
        done
        if [[ ${busy} == false ]]; then
          pick=${j}
          break
        fi
      done
      if [[ ${pick} -lt 0 ]]; then
        break
      fi
      # Its planned time, scaled down when the jobs still to run would not
      # fit in the time left (the slots' remaining time, less what the
      # running jobs still need and each job's overhead).
      left=$((STOP_AT - t))
      need=0
      npend=0
      for ((j = 0; j < NJ; j++)); do
        if [[ ${J_TRIED[j]} == false ]] && resumable "${j}"; then
          need=$((need + J_PLAN[j] - J_FUZZ[j]))
          npend=$((npend + 1))
        fi
      done
      busy_left=0
      for ((m = 0; m < SLOTS; m++)); do
        i=${S_JOB[m]}
        if [[ ${i} -ge 0 ]]; then
          r=$((J_START[i] + J_FZ[i] + OVERHEAD - t))
          if [[ ${r} -gt 0 ]]; then
            busy_left=$((busy_left + r))
          fi
        fi
      done
      capacity=$((SLOTS * left - busy_left - npend * OVERHEAD))
      want=$((J_PLAN[pick] - J_FUZZ[pick]))
      fz=${want}
      if [[ ${need} -gt 0 && ${capacity} -lt ${need} ]]; then
        fz=$((want * capacity / need))
      fi
      if [[ ${fz} -gt $((left - OVERHEAD)) ]]; then
        fz=$((left - OVERHEAD))
      fi
      # Every target is worth a short run rather than none.
      if [[ ${fz} -lt ${MIN_FUZZ} ]]; then
        fz=${MIN_FUZZ}
      fi
      if [[ ${left} -lt $((MIN_FUZZ + OVERHEAD)) ]]; then
        out_of_time=true
        break
      fi
      launch_job "${pick}" "${k}" "${fz}"
      running=$((running + 1))
    done
  fi

  if [[ ${running} -eq 0 ]]; then
    if [[ -n ${SIGNALED} || ${out_of_time} == true ]]; then
      break
    fi
    any=false
    for ((j = 0; j < NJ; j++)); do
      if [[ ${J_TRIED[j]} == false ]] && resumable "${j}"; then
        any=true
        break
      fi
    done
    if [[ ${any} == false ]]; then
      break
    fi
  fi
  sleep "${TICK}"
done

echo "$((consumed0 + SECONDS))" > "${OUT}/state/consumed.tmp" && mv "${OUT}/state/consumed.tmp" "${OUT}/state/consumed"
RESULT_FAIL=0
RESULT_OPEN=0
VERDICT=
write_summary
if [[ -n ${SIGNALED} ]]; then
  say "stopped by SIG${SIGNALED}; run the same command again to resume. ${VERDICT}"
else
  say "${VERDICT}"
fi
say "summary: ${OUT}/summary.md"

if [[ ${RESULT_FAIL} -gt 0 ]]; then
  exit 1
fi
case ${SIGNALED} in
  INT) exit 130 ;;
  TERM) exit 143 ;;
  HUP) exit 129 ;;
  *) ;;
esac
if [[ ${RESULT_OPEN} -gt 0 ]]; then
  exit 3
fi
exit 0
