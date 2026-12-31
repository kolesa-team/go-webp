#!/usr/bin/env bash
# campaign.sh runs one fuzz campaign on a dedicated machine, for at most
# the time the machine is lent for (24 hours unless -m says more), on
# Linux, macOS, or Windows in Git Bash, the bash of Git for Windows, and
# any architecture Go runs on. It is the release gate of go-webp: before
# a release is tagged, one campaign over the final code of the release
# branch, covering every fuzz target that builds on the machine, must end
# without a new failure. A target that does not build there is fuzzed by
# a run of the Fuzz workflow (.github/workflows/fuzz.yml) by hand, which
# must find no new failure either. On a Windows/amd64 machine those are
# FuzzKernelsGuarded (Linux and macOS only) and FuzzEncodeNEONMatchesGo
# (arm64 only), with the inputs tier all, targets
# ^internal/(resample\.FuzzKernelsGuarded|vp8enc\.FuzzEncodeNEONMatchesGo)$,
# arch both and minutes 30. That workflow has no schedule; it fuzzes by
# hand only.
#
# Usage:
#
#	.github/fuzz/campaign.sh -d duration -o dir [options]
#
#   -d duration  wall-clock time of the whole campaign: 21h, 90m, 1h30m,
#                3600s or 3600; at most the machine's time (-m), anything
#                longer is refused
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
#   -w workers   fuzzing workers per go test process, its -parallel, at
#                least (default 4)
#   -s dir       start the corpora from those in dir: an earlier campaign's
#                output directory, or a fuzz cache, $(go env GOCACHE)/fuzz
#   -m duration  the time the machine is lent for (default 24h), which
#                bounds this campaign and the ones it continues together
#   -n           print the plan and exit, without writing anything
#
# The machine is lent for a time, 24 hours unless -m gives another, and
# that time bounds every campaign on it together. A campaign started with
# -s from an earlier campaign's output directory counts the duration of
# that campaign, and of the ones it continued, in full (they can still be
# resumed), keeps their -m unless given one, and refuses a -d that would
# take the sum past the machine's time. The gate needs one campaign of
# 21 to 24 hours; a machine lent for longer (-m 72h) can run a longer one,
# or more after it.
#
# The targets are those targets.sh lists for this machine's GOOS, GOARCH
# and cgo setting: the copy in the checkout being fuzzed, else the one next
# to this script (so a release branch cut before targets.sh existed can be
# fuzzed with -C). With -t all the core targets share 75% of the time
# equally and the others the rest; the time of a target is split between a
# run without tags and, with -p, a run with -tags purego.
#
# The script runs about cores/workers go test -fuzz processes at once, each
# with -parallel workers, so that the workers add up to the cores; when the
# core targets do not fill whole rounds of processes, it runs fewer, wider
# processes, so that they do. It starts the core targets first and never
# runs one target in two processes at once. The plan gives each target the
# time that lets every job finish within the duration when the jobs are
# started in that order, counting the time a job spends besides fuzzing
# (the build and the start: at first a guess of 30 s, less in a short
# campaign); a core target that would get more than that has its time cut,
# and the other targets get what this frees. Each job then starts with its
# planned time, scaled down as little as possible when the jobs still to
# run would no longer fit in the time left (the measured average of that
# other time replaces the guess). At the end of the duration it stops
# whatever still runs: the campaign takes no more than the duration,
# however often it is resumed.
#
# A job that finds a failing input ends; the campaign goes on with the
# others. The new failing inputs (the files the fuzzer writes into
# <package>/testdata/fuzz/<Target>/) are moved into the output directory,
# so the checkout stays as it was. Each one is first replayed once, as go
# test runs a seed (go test -run '^<Target>$/^<file>$'). An input counts as
# a failure when it fails again, when the run that wrote it ended on its
# own, or when the run's log shows the target failing on it. One that
# passes, from a run the campaign stopped or did not see end (the machine
# restarted, the script was killed), and whose log shows no such failure
# (the fuzzer reported none, or, on Windows only, reported that a fuzzing
# process "hung or terminated unexpectedly" with an exit status other than
# 2) is a suspect: it goes to suspect/, does not fail the gate, and the job
# resumes. The fuzzer can write such inputs when its worker processes end
# before it: on Windows, where it cannot tell a worker killed from outside
# from one that crashed, a restart of the machine does that. Exit status 2
# is Go's own, for a panic, a fatal error or a hang, and on Linux and
# macOS the fuzzer writes no input for a worker that a signal from outside
# ends, so there that message is a failure of the target. A replay that
# ends without a result (a fatal error, a hang) counts as a failure too,
# unless the session is stopping by then: the next one replays it again.
# A session that is stopping ends the replay that runs and starts no
# other; the next session replays those inputs too. A run that fails on
# its own counts only after a few seconds, so that a machine going down
# ends this script first; from then on the state says that it ended on its
# own, so that a session that dies during the replays leaves it counted
# the same.
#
# SIGINT (Ctrl-C), SIGTERM or SIGHUP stops the jobs gracefully (the fuzzer
# keeps what it found; on Windows see below) and ends the campaign, and so
# does a file named STOP in the output directory (touch dir/STOP), which
# needs no terminal or process id; the script removes it. A STOP that is
# there when a session starts is left from an earlier one and goes; one
# written later, as soon as the script runs, stops the session. Running the same
# command, or just "campaign.sh -o dir", resumes the campaign: the
# finished jobs are skipped and a stopped job runs for the rest of its
# time.
# Resuming refuses other options or another commit than those the campaign
# started with. Do not stop it with SIGKILL: its go test processes would go
# on running (the next run stops them).
#
# Exit status: 0 when every job fuzzed at least 90% of its planned time
# without a failure; 1 when a job found a failing input or failed (the gate
# fails); 3 when some job did not get 90% of its time (the gate does not
# pass either); 128 + the signal number when stopped by a signal; 2 for a
# usage or setup error.
#
# The output directory:
#
#   summary.md, summary.tsv  per job: class, tags, planned and fuzzed
#                            seconds, executions, runs, status and the
#                            number of new failing inputs; rewritten after
#                            every job
#   crashers/                the new failing inputs, in the layout of the
#                            module: <package>/testdata/fuzz/<Target>/<file>
#   suspect/                 the suspects, in the same layout
#   logs/<job>.<run>.log     the output of each go test run, and of the
#                            replays in <job>.<run>.replay.log
#   gocache/                 the GOCACHE of the campaign: the build cache,
#                            and the corpora in gocache/fuzz/<import
#                            path>/<Target>, kept across restarts
#   env.txt                  per session: the commit, Go version, CPU, SIMD
#                            flags, cores and memory
#   campaign.log             what the script did, as it printed it
#   campaign.conf, plan.tsv  the options and the plan; state/ the progress
#                            (on Windows also state/tmp, see below)
#
# On Windows, run the script in Git Bash, on a clone made with
# core.autocrlf off, so that the tree is that of the commit byte for byte
# (.gitattributes keeps the scripts' LF line ends in any case):
#
#	git clone -c core.autocrlf=false https://github.com/kolesa-team/go-webp.git
#
# The targets there are those that build for windows: a target behind a
# linux or darwin build constraint (FuzzKernelsGuarded, which needs guard
# pages) is fuzzed on those systems only. go and the test binaries are
# native Windows programs, which no signal from bash stops gracefully: go
# ignores SIGINT and waits for the test binary, which gets no Ctrl-C, and
# SIGTERM (coreutils' timeout too) ends the fuzzing workers before the test
# binary, which then reports the worker it lost as a failing input. So
# there a stop terminates the test binary (the fuzzing coordinator) first,
# then its workers, then go, through PowerShell. The corpus loses nothing,
# as the fuzzer writes each new input when it finds it; only the seconds
# since the log's last progress line are not counted. Replay the corpus
# (below) on Linux or macOS, where anim_raw builds against libwebp: copy
# gocache/fuzz and crashers/ there. A campaign started detached, without
# a console (through Win32_Process from an ssh session), survives the
# session; stop it with the STOP file or with SIGTERM from Git Bash. A
# terminated test binary leaves its workers' shared memory files (100 MB
# each) and go its build directory behind, so the script points TMP, TEMP
# and GOTMPDIR at state/tmp, and removes what is left there when a session
# starts and when it ends. A restart of the machine during the campaign
# (Windows Update) costs only time, and the suspects of the runs it ended;
# pause the updates for the campaign anyway.
#
# First check the script on the machine: campaign_test.sh, next to it,
# runs it with a fake go (a few minutes, no fuzzing) and must pass.
#
# On the machine, in tmux or screen. Fuzz a git checkout of the release
# commit, so that the summary can say it is that commit, unchanged (a tree
# unpacked from git archive is reported as "not a git checkout"). The
# release branch may lack this script if it was cut before it existed;
# then fuzz it with -C:
#
#	git clone https://github.com/kolesa-team/go-webp.git && cd go-webp
#	git worktree add ../release origin/release/v2.2.0
#	.github/fuzz/campaign.sh -C ../release -n -d 21h -o ~/fuzz-v2.3.0 -p 10
#	.github/fuzz/campaign.sh -C ../release -d 21h -o ~/fuzz-v2.3.0 -p 10
#
# 21h, not 24h: on a machine lent for 24 hours in all, the rest of the day
# is for the setup, the replay of the corpus and a re-run of the targets a
# fix touches. Keep the corpus for the next campaigns:
#
#	tar -C ~/fuzz-v2.3.0/gocache -czf ~/corpus-v2.3.0.tgz fuzz
#
# After a fix of something the campaign found, fuzz the affected targets
# again on the new commit, from the corpus of the first campaign, in a new
# directory and in the time left of the 24 hours (here 3h at most):
#
#	.github/fuzz/campaign.sh -C ../release -d 2h -o ~/fuzz-v2.3.0-fix1 \
#	    -s ~/fuzz-v2.3.0 -f '^(decoder|internal/vp8l)\.'
#
# To reproduce a failure, copy the failing inputs into the checkout and run
# the target's seed corpus, which includes them:
#
#	cp -R ~/fuzz-v2.3.0/crashers/. ../release/
#	cd ../release && go test -run '^FuzzDecode$' ./decoder
#
# The suspects can be checked the same way, from suspect/.
#
# To compare the corpora with libwebp, replay them through
# TestInteropReplayCorpus: it reads the corpus files as they are and
# compares the verdicts, the frame tables and the posters of both
# decoders. It needs anim_raw (decoder/testdata/anim/anim_raw.c built
# against libwebp 1.6.0, as ci.yml builds it) and the directories to
# replay in REPLAY_CORPUS, a list like PATH. The campaign's corpora are in
# <out>/gocache/fuzz, not in $(go env GOCACHE). The test fails unless each
# directory listed exists and gives at least one input (a []byte or string
# value of a corpus file, or a raw file): a target that found nothing new
# has no directory in the cache, crashers/ is empty when the campaign
# found nothing, and the crashers of a target that takes numbers only
# give no input. So list the directories that exist, here
# those of the six targets that read WebP files, in the cache and in
# crashers/:
#
#	C=~/fuzz-v2.3.0/gocache/fuzz/github.com/kolesa-team/go-webp/v2 X=~/fuzz-v2.3.0/crashers R=
#	for t in decoder/FuzzDecode decoder/FuzzNewDecoderStream decoder/FuzzNewDecoderBytes \
#	    decoder/FuzzAnimDecode internal/container/FuzzDemux internal/container/FuzzParse; do
#	    for d in "$C/$t" "$X/${t%/*}/testdata/fuzz/${t##*/}"; do
#	        if [ -d "$d" ]; then R=$R${R:+:}$d; fi
#	    done
#	done
#	cd ../release && CI=true ANIM_RAW=/path/to/anim_raw REPLAY_CORPUS=$R \
#	    go test -count=1 -tags interop -run '^TestInteropReplayCorpus$' -v ./decoder
#
# REPLAY_CORPUS=$C, the whole module, works too and replays the byte
# inputs of every other target as well. For tools that read plain files
# (dwebp, webpinfo), convert corpus files to raw inputs with fuzzraw, then
# run the tool on each file of /tmp/raw:
#
#	go run ./internal/cmd/fuzzraw -o /tmp/raw \
#	    ~/fuzz-v2.3.0/gocache/fuzz/github.com/kolesa-team/go-webp/v2/decoder/FuzzDecode

# No set -e: the campaign runs for hours, and a command that fails in a
# harmless way (a grep that finds nothing, a process already gone) must not
# end it. The failures that matter are checked where they happen.
set -u -o pipefail

# The campaign's clock: seconds since this run started (bash's SECONDS, no
# clock to read in a subshell that a Ctrl-C could kill). The setup counts.
SECONDS=0

readonly MACHINE_DEFAULT=86400 # 24 hours: the machine's time without -m
readonly TICK=2            # seconds between two looks at the jobs
readonly MIN_FUZZ=5        # the shortest fuzzing time a job is started for
readonly OVERHEAD_GUESS=30 # seconds a job spends besides fuzzing, until measured;
#                            a twentieth of a shorter campaign, at least 5
readonly JOB_GRACE=900     # a job running this long past its fuzzing time is hung
readonly STOP_WAIT=30      # seconds a stopped job has to exit before it is killed
readonly SETTLE=5          # seconds before a run that failed on its own counts
readonly REPLAY_TIMEOUT=10m # the -timeout of the replay of a new input
readonly REPLAY_STOP_WAIT=5 # seconds a replay the session stops has to exit before it is killed

prog=${0##*/}
LOGFILE=
# The signal that stops the session (INT, TERM or HUP), once one came;
# the stop file counts as TERM.
SIGNALED=''
# Whether a signal came that the jobs may have got as well: SIGTERM or
# SIGHUP (a shutdown sends them to every process), or SIGINT on Windows (a
# Ctrl-C in a console reaches every program in it). The stop file, and a
# SIGINT elsewhere, reach this script only: the jobs run in process groups
# of their own.
JOBS_SIGNALED=false
# The replay that runs (its process group), and the result of the last.
REPLAY_PID=0
REPLAY_RESULT=''

# Git Bash (MSYS2) or Cygwin: go is a native Windows program there, which
# changes how paths are handed to it and how its processes are stopped.
WINDOWS=false
case $(uname -s 2> /dev/null) in
  MINGW* | MSYS* | CYGWIN*) WINDOWS=true ;;
  *) ;;
esac

# native_path PATH prints the absolute PATH as go reads it: on Windows
# C:/dir/file rather than /c/dir/file.
native_path() {
  if [[ ${WINDOWS} == true ]]; then
    cygpath -m "$1"
  else
    printf '%s\n' "$1"
  fi
}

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
  printf '       [-f regexp] [-j cores] [-w workers] [-s dir] [-m duration] [-n]\n' >&2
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
  nproc 2> /dev/null || getconf _NPROCESSORS_ONLN 2> /dev/null || sysctl -n hw.ncpu 2> /dev/null ||
    echo "${NUMBER_OF_PROCESSORS:-1}"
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

opt_d='' opt_o='' opt_C='' opt_t='' opt_c='' opt_p='' opt_f='' opt_j='' opt_w='' opt_s='' opt_m=''
dry=false
while getopts ':d:o:C:t:c:p:f:j:w:s:m:nh' opt; do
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
    m) opt_m=${OPTARG} ;;
    n) dry=true ;;
    *) usage ;;
  esac
done
shift $((OPTIND - 1))
if [[ $# -gt 0 ]]; then
  usage
fi

# A stop file in the output directory now is left from before this
# session; one that comes later stops it (see STOPFILE below).
STOP_OLD=false
if [[ -n ${opt_o} && -e ${opt_o}/STOP ]]; then
  STOP_OLD=true
fi

command -v go > /dev/null 2>&1 || die 'no go command in PATH'

script_dir=$(cd "$(dirname "$0")" && pwd -P) || die "cannot find the directory of $0"

# The script changes to the checkout: make the paths given absolute (on
# Windows, C:\dir becomes /c/dir).
absolute() {
  case $1 in
    '' | /*) printf '%s\n' "$1" ;;
    [A-Za-z]:[\\/]*)
      if [[ ${WINDOWS} == true ]]; then
        cygpath -u "$1"
      else
        printf '%s/%s\n' "${PWD}" "$1"
      fi
      ;;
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
  PRIOR=$(conf_get prior)
  [[ ${PRIOR} =~ ^[0-9]+$ ]] || PRIOR=0
  MACHINE=$(conf_get machine)
  [[ ${MACHINE} =~ ^[0-9]+$ ]] || MACHINE=${MACHINE_DEFAULT}
  if [[ -n ${opt_d} ]]; then
    d=$(parse_duration "${opt_d}") || die "invalid duration ${opt_d}"
    check_same -d "${d}s" "${DURATION}s"
  fi
  if [[ -n ${opt_m} ]]; then
    m=$(parse_duration "${opt_m}") || die "invalid duration ${opt_m}"
    check_same -m "${m}s" "${MACHINE}s"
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
  [[ -n ${opt_d} ]] || die 'give the duration with -d (at most 24h, or the time given with -m)'
  DURATION=$(parse_duration "${opt_d}") || die "invalid duration ${opt_d} (examples: 24h, 90m, 1h30m, 3600)"
  if [[ ${DURATION} -lt 10 ]]; then
    die "a duration of ${opt_d} is too short"
  fi
  # The machine's time: -m, else that of the campaign continued, else 24h.
  MACHINE=
  if [[ -n ${opt_m} ]]; then
    MACHINE=$(parse_duration "${opt_m}") || die "invalid duration ${opt_m} for -m (examples: 24h, 72h, 3600)"
    [[ ${MACHINE} -gt 0 ]] || die "-m ${opt_m} gives the machine no time"
  elif [[ -n ${opt_s} && -f ${opt_s}/campaign.conf ]]; then
    MACHINE=$(sed -n 's/^machine=//p' "${opt_s}/campaign.conf" | head -n 1)
  fi
  [[ ${MACHINE} =~ ^[0-9]+$ ]] || MACHINE=${MACHINE_DEFAULT}
  if [[ ${DURATION} -gt ${MACHINE} ]]; then
    die "a campaign runs at most the time the machine is lent for, ${MACHINE} s (24h unless -m gives another), not ${opt_d}: give -m if it is lent for longer"
  fi
  # The corpora to start from: an earlier campaign's, or a fuzz cache.
  SEED=
  if [[ -n ${opt_s} ]]; then
    SEED=${opt_s}
    if [[ -f ${opt_s}/campaign.conf ]]; then
      SEED=${opt_s}/gocache/fuzz
    fi
    [[ -d ${SEED} ]] || die "no corpus in ${opt_s}"
  fi
  # The campaigns this one continues: their durations count against the
  # machine's time too.
  PRIOR=0
  if [[ -n ${opt_s} && -f ${opt_s}/campaign.conf ]]; then
    p_duration=$(sed -n 's/^duration=//p' "${opt_s}/campaign.conf" | head -n 1)
    p_prior=$(sed -n 's/^prior=//p' "${opt_s}/campaign.conf" | head -n 1)
    [[ ${p_duration} =~ ^[0-9]+$ ]] || die "cannot read the duration of the campaign in ${opt_s}"
    [[ ${p_prior} =~ ^[0-9]+$ ]] || p_prior=0
    PRIOR=$((p_prior + p_duration))
  fi
  if [[ $((PRIOR + DURATION)) -gt ${MACHINE} ]]; then
    if [[ ${PRIOR} -ge ${MACHINE} ]]; then
      die "${opt_s} and the campaigns it continues have planned all of the machine's ${MACHINE} s (${PRIOR} s): no time is left for another (-m gives the machine more)"
    fi
    die "${opt_s} and the campaigns it continues have planned ${PRIOR} s of the machine's ${MACHINE} s: -d may be at most $((MACHINE - PRIOR)) s, not ${opt_d}"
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

# Paths given to go and git (native programs on Windows) in their form.
MODULE_NATIVE=$(native_path "${MODULE}") || die "cannot convert the path ${MODULE}"
GIT=false
if git -C "${MODULE_NATIVE}" rev-parse --is-inside-work-tree > /dev/null 2>&1; then
  GIT=true
fi
head_commit() {
  if [[ ${GIT} == true ]]; then
    git -C "${MODULE_NATIVE}" rev-parse HEAD 2> /dev/null || echo unknown
  else
    echo unknown
  fi
}

# ---- The plan.

# slots N NCORE prints how many go test processes run at once for N
# targets of which NCORE are core targets: cores/workers, at least one, and
# no more than there are targets (one target never runs in two processes at
# once). When the core targets need more than one round of processes, fewer
# and wider processes run them, so that the last round is not left half
# empty: 14 core targets on 12 slots run as 2 rounds of 7, not 12 and then
# 2 while 10 slots idle. With other targets, these fill what the core
# rounds leave, and the number is the fewest that still run the core
# targets in as many rounds; with core targets only, it is the number that
# leaves the least of the rounds empty (14 on 4 slots: 7 rounds of 2).
slots() {
  local w=${WORKERS} s r c idle least
  if [[ ${w} -gt ${CORES} ]]; then
    w=${CORES}
  fi
  s=$((CORES / w))
  if [[ ${s} -gt $1 ]]; then
    s=$1
  fi
  if [[ $2 -gt ${s} && $2 -lt $1 ]]; then
    r=$((($2 + s - 1) / s))
    s=$((($2 + r - 1) / r))
  elif [[ $2 -gt ${s} ]]; then
    # The empty part of the rounds, in thousandths.
    least=1000
    for ((c = s; c >= 1; c--)); do
      r=$((($2 + c - 1) / c))
      idle=$(((c * r - $2) * 1000 / (c * r)))
      if [[ ${idle} -lt ${least} ]]; then
        least=${idle}
        s=${c}
      fi
    done
  fi
  printf '%d\n' "${s}"
}

# SIM_AWK simulates how the loop at the end of this script runs the jobs:
# a slot that frees takes the first job, in plan order, whose target is not
# running on another slot. makespan() returns the time at which the last
# of the jobs to start ends (the running ones end when they end), given
#   S                   the number of slots;
#   bfree[k], bkey[k]   slot k runs target bkey[k] for bfree[k] more
#                       seconds (0 and "" for a free slot);
#   nj, jk[i], jl[i]    the jobs to start, in plan order: their target and
#                       length, the time besides fuzzing included.
readonly SIM_AWK='
function makespan(   k, i, best, T, pick, nxt, key, first, left, mk) {
  split("", sfr); split("", sky); split("", until); split("", on); split("", done)
  mk = 0
  for (k = 0; k < S; k++) {
    sfr[k] = bfree[k] + 0
    sky[k] = bkey[k]
    if (sky[k] != "") { until[sky[k]] = sfr[k]; on[sky[k]] = k }
  }
  first = 1
  left = nj
  while (left > 0) {
    best = 0
    for (k = 1; k < S; k++) if (sfr[k] < sfr[best]) best = k
    T = sfr[best]
    pick = 0
    for (i = first; i <= nj; i++) {
      if (i in done) continue
      key = jk[i]
      if ((key in until) && until[key] > T && on[key] != best) continue
      pick = i
      break
    }
    if (!pick) {
      # Nothing it may start: the slot waits for the next one to free.
      nxt = -1
      for (k = 0; k < S; k++) if (sfr[k] > T && (nxt < 0 || sfr[k] < nxt)) nxt = sfr[k]
      if (nxt < 0) return 1e18
      sfr[best] = nxt
      continue
    }
    done[pick] = 1
    left--
    while (first <= nj && (first in done)) first++
    sfr[best] = T + jl[pick]
    sky[best] = jk[pick]
    until[jk[pick]] = sfr[best]
    on[jk[pick]] = best
    if (sfr[best] > mk) mk = sfr[best]
  }
  return mk
}'

# PLAN_AWK reads "<package>.<Target> <class> <has a purego run: 0 or 1>"
# per target and prints "<core seconds> <other seconds>", the fuzzing time
# of a core and of another target (its purego run included), or "short"
# when the duration is too short. The time of the slots (S slots of W
# seconds, less G per job) goes C% to the core targets and the rest to the
# others; then a core target gets at most what lets the core jobs, run
# first, end within W, and the other targets the most that lets all the
# jobs end within W, as SIM_AWK runs them.
# shellcheck disable=SC2016 # an awk program
readonly PLAN_AWK='
{ n++; tk[n] = $1; tcl[n] = $2; tpu[n] = $3; if ($2 == "core") nc++; else no++ }
function pure_part(t, pu,   p) {
  p = 0
  if (P > 0 && pu) { p = int(t * P / 100); if (p < MIN) p = 0 }
  return p
}
function build(tc, to, coreonly,   pass, cls, i, t, p) {
  nj = 0
  for (pass = 1; pass <= 4; pass++) {
    cls = (pass <= 2) ? "core" : "other"
    if (coreonly && cls == "other") break
    for (i = 1; i <= n; i++) {
      if (tcl[i] != cls) continue
      t = (cls == "core") ? tc : to
      p = pure_part(t, tpu[i])
      if (pass % 2 == 1) { if (t - p > 0) { nj++; jk[nj] = tk[i]; jl[nj] = t - p + G } }
      else if (p > 0) { nj++; jk[nj] = tk[i]; jl[nj] = p + G }
    }
  }
}
function fits(tc, to, coreonly) { build(tc, to, coreonly); return makespan() <= W }
# most_core(lo, hi, to, coreonly): the largest core time in [lo, hi] that
# fits, lo fitting; most_other likewise for the other time.
function most_core(lo, hi, to, coreonly,   mid) {
  if (fits(hi, to, coreonly)) return hi
  while (hi - lo > 1) { mid = int((lo + hi) / 2); if (fits(mid, to, coreonly)) lo = mid; else hi = mid }
  return lo
}
function most_other(lo, hi, tc,   mid) {
  if (fits(tc, hi, 0)) return hi
  while (hi - lo > 1) { mid = int((lo + hi) / 2); if (fits(tc, mid, 0)) lo = mid; else hi = mid }
  return lo
}
END {
  for (k = 0; k < S; k++) { bfree[k] = 0; bkey[k] = "" }
  npj = 0
  for (i = 1; i <= n; i++) if (P > 0 && tpu[i]) npj++
  usable = S * W - (n + npj) * G
  if (nc > 0 && no > 0) {
    tc = int(usable * C / 100 / nc)
    to = int(usable * (100 - C) / 100 / no)
  } else {
    tc = int(usable / n)
    to = tc
  }
  if (tc < MIN || to < MIN) { print "short"; exit }
  if (nc > 0) {
    if (!fits(MIN, MIN, 1)) { print "short"; exit }
    tc = most_core(MIN, tc, MIN, 1)
  }
  if (no > 0) {
    # At most the time the core jobs leave of the slots.
    build(tc, MIN, 1)
    load = 0
    for (i = 1; i <= nj; i++) load += jl[i]
    hi = int((S * W - load) / no)
    if (hi < to) hi = to
    if (fits(tc, MIN, 0)) to = most_other(MIN, hi, tc)
    else if (nc > 0 && fits(MIN, MIN, 0)) { tc = most_core(MIN, tc, MIN, 0); to = MIN }
    else { print "short"; exit }
  }
  print tc, to
}'

# FIT_AWK reads "busy <slot> <seconds> <package>.<Target>" per running job
# and "job <package>.<Target> <seconds>" per job to start, in plan order,
# and prints three numbers: the largest factor f, in ten-thousandths and
# at most 10000, such that the jobs fit in L seconds when each runs for f
# times its seconds (at least MIN) plus OV (-1 when not even MIN each
# fits); and at that factor, when the last job ends and the sum of the
# jobs' lengths.
# shellcheck disable=SC2016 # an awk program
readonly FIT_AWK='
$1 == "busy" { bfree[$2] = $3; bkey[$2] = $4; next }
$1 == "job" { nw++; wk[nw] = $2; ww[nw] = $3 }
function lengths(f,   i, t) {
  nj = nw
  for (i = 1; i <= nw; i++) { t = int(f * ww[i]); if (t < MIN) t = MIN; jk[i] = wk[i]; jl[i] = t + OV }
}
function fitsf(f) { lengths(f); return makespan() <= L }
END {
  for (k = 0; k < S; k++) if (!(k in bfree)) { bfree[k] = 0; bkey[k] = "" }
  if (fitsf(1)) f = 1
  else if (!fitsf(0)) f = -1
  else {
    lo = 0
    hi = 1
    for (it = 0; it < 14; it++) { mid = (lo + hi) / 2; if (fitsf(mid)) lo = mid; else hi = mid }
    f = lo
  }
  lengths((f < 0) ? 0 : f)
  mk = makespan()
  busy = 0
  for (i = 1; i <= nj; i++) busy += jl[i]
  printf "%d %d %d\n", ((f < 0) ? -1 : int(f * 10000)), mk, busy
}'

# make_plan writes the plan, one tab-separated line per job: name, class,
# package, target, tags (- for none) and planned fuzzing seconds.
make_plan() {
  local tmp list pure targets arch cgo pkg target class haspure slug n ncore times t p_time name nslots
  tmp=$(mktemp -d) || die 'cannot make a temporary directory'
  # A copy without carriage returns: a checkout made with git's
  # core.autocrlf (on by default in Git for Windows) has CRLF line ends,
  # which bash cannot run.
  if ! tr -d '\r' < "${TARGETS}" > "${tmp}/targets.sh"; then
    rm -rf "${tmp}"
    die "cannot read ${TARGETS}"
  fi
  list=${tmp}/list
  pure=${tmp}/purego
  targets=${tmp}/targets
  local -a args=(-C "${MODULE}" -t "${TIER}")
  if [[ -n ${FILTER} ]]; then
    args+=(-f "${FILTER}")
  fi
  arch=$(go env GOARCH) || die 'go env GOARCH failed'
  # The targets go test builds here: with this machine's cgo setting,
  # which targets.sh would otherwise set to 1, as on the CI runners.
  cgo=$(go env CGO_ENABLED) || die 'go env CGO_ENABLED failed'
  if ! CGO_ENABLED=${cgo} bash "${tmp}/targets.sh" "${args[@]}" -a "${arch}" > "${list}"; then
    rm -rf "${tmp}"
    die 'listing the fuzz targets failed'
  fi
  : > "${pure}"
  if [[ ${PUREGO_PCT} -gt 0 ]]; then
    if ! CGO_ENABLED=${cgo} bash "${tmp}/targets.sh" "${args[@]}" -a "${arch}" -T purego > "${pure}"; then
      rm -rf "${tmp}"
      die 'listing the fuzz targets with -tags purego failed'
    fi
  fi
  # "<package> <Target> <class> <1 if it has a purego run, else 0>"
  awk -v p="${PUREGO_PCT}" 'FILENAME == ARGV[1] { pure[$2 " " $3] = 1; next }
    { print $2, $3, $4, (p > 0 && (($2 " " $3) in pure)) ? 1 : 0 }' "${pure}" "${list}" > "${targets}"

  n=$(awk 'END { print NR }' "${targets}")
  ncore=$(awk '$3 == "core" { c++ } END { print c + 0 }' "${targets}")
  if [[ ${n} -eq 0 ]]; then
    rm -rf "${tmp}"
    die 'no fuzz target to run'
  fi
  nslots=$(slots "${n}" "${ncore}")

  # The fuzzing time of a core and of another target.
  times=$(awk '{ print $1 "." $2, $3, $4 }' "${targets}" |
    LC_ALL=C awk -v S="${nslots}" -v W="$((DURATION - STOP_MARGIN))" -v G="${GUESS}" -v MIN="${MIN_FUZZ}" \
      -v P="${PUREGO_PCT}" -v C="${CORE_PCT}" "${SIM_AWK} ${PLAN_AWK}")
  if [[ ${times} == short || -z ${times} ]]; then
    rm -rf "${tmp}"
    die "${DURATION} s is too short for ${n} targets run ${nslots} at a time: give a longer -d, fewer targets (-t core, -f) or more cores"
  fi
  local each_core=${times% *} each_other=${times#* }

  local -a lines_core=() lines_core_pure=() lines_other=() lines_other_pure=()
  local d p
  while read -r pkg target class haspure; do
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
    if [[ ${haspure} == 1 ]]; then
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
      die "${DURATION} s is too short for ${n} targets run ${nslots} at a time: give a longer -d, fewer targets (-t core, -f) or more cores"
    fi
  done < "${targets}"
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

# The GOOS and GOARCH of the jobs, for the plan.
PLATFORM=$(go env GOOS GOARCH | awk 'NR == 1 { os = $0 } NR == 2 { print os "/" $0 }') || die 'go env GOOS GOARCH failed'

# count_targets prints the number of targets of a plan on standard input,
# and with "core" as its argument the number of core targets.
count_targets() {
  awk -F '\t' -v c="${1:-}" '(c == "" || $2 == c) && !seen[$3 "." $4]++ { n++ } END { print n + 0 }'
}

# plan_fit prints how a plan on standard input fits the duration, as
# FIT_AWK simulates it with no job run yet: "<factor> <end> <busy>".
plan_fit() {
  awk -F '\t' '{ print "job", $3 "." $4, $6 }' |
    LC_ALL=C awk -v S="$1" -v L="$((DURATION - STOP_MARGIN))" -v OV="${GUESS}" -v MIN="${MIN_FUZZ}" "${SIM_AWK} ${FIT_AWK}"
}

# plan_report prints the plan's slots, end and idle time for the dry run
# and the log.
plan_report() {
  local plan=$1 nt nc ns fit f end busy
  nt=$(printf '%s\n' "${plan}" | count_targets)
  nc=$(printf '%s\n' "${plan}" | count_targets core)
  ns=$(slots "${nt}" "${nc}")
  fit=$(printf '%s\n' "${plan}" | plan_fit "${ns}")
  read -r f end busy <<< "${fit}"
  printf '%s targets (%s core) for %s, %s go test processes at once on %s cores (-parallel %s to %s); ' \
    "${nt}" "${nc}" "${PLATFORM}" "${ns}" "${CORES}" "$((CORES / ns))" "$(((CORES + ns - 1) / ns))"
  printf 'with %s s per job besides fuzzing the jobs end at %s s of %s, the processes busy %s%% of the time\n' \
    "${GUESS}" "${end}" "$((DURATION - STOP_MARGIN))" "$((busy * 100 / (ns * (DURATION - STOP_MARGIN))))"
  if [[ ${f} -lt 10000 ]]; then
    printf 'warning: the plan does not fit (factor %s/10000)\n' "${f}"
  fi
}

if [[ ${dry} == true ]]; then
  plan=$(make_plan) || exit 2
  printf 'Plan for %s: %s s, tier %s (core %s%%), purego %s%%\n' \
    "${MODULE}" "${DURATION}" "${TIER}" "${CORE_PCT}" "${PUREGO_PCT}"
  plan_report "${plan}"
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
  # And with the links resolved in the part of it that exists (/tmp is
  # /private/tmp on macOS), before making anything.
  o_dir=${opt_o%/} o_rest=''
  while [[ -n ${o_dir} && ! -d ${o_dir} ]]; do
    o_rest=/${o_dir##*/}${o_rest}
    o_dir=${o_dir%/*}
  done
  o_dir=$(cd "${o_dir:-/}" && pwd -P) || die "cannot enter ${o_dir:-/}"
  inside "${o_dir%/}${o_rest}"
  mkdir -p "${opt_o}" || die "cannot make ${opt_o}"
  OUT=$(cd "${opt_o}" && pwd -P) || die "cannot enter ${opt_o}"
fi
inside "${OUT}"
mkdir -p "${OUT}/state/jobs" "${OUT}/logs" "${OUT}/crashers" "${OUT}/gocache" || die "cannot write to ${OUT}"
LOGFILE=${OUT}/campaign.log
CACHE=${OUT}/gocache
GOCACHE=$(native_path "${CACHE}") || die "cannot convert the path ${CACHE}"
export GOCACHE

# One campaign per directory at a time. The lock holds the pid of the
# campaign and, on Linux, the id of the boot it runs in.
boot_id() {
  cat /proc/sys/kernel/random/boot_id 2> /dev/null || true
}
# proc_args PID prints the command line of process PID: from /proc where
# there is one (Linux, and Git Bash, whose ps has no -o), else from ps.
proc_args() {
  if [[ -r /proc/$1/cmdline ]]; then
    tr '\0' ' ' < "/proc/$1/cmdline" 2> /dev/null
    echo
  else
    ps -o args= -p "$1" 2> /dev/null
  fi
}
# lock_live PID BOOT: the campaign that took the lock still runs. After a
# restart, or once that script is gone, the number may belong to any other
# process (to this very script even): it counts only if it is this boot's
# and the process runs this script.
lock_live() {
  [[ $1 =~ ^[0-9]+$ && $1 != "$$" ]] || return 1
  local boot
  boot=$(boot_id)
  if [[ -n $2 && $2 != "${boot}" ]]; then
    return 1
  fi
  proc_args "$1" | grep -qF -- "${prog}"
}
LOCK=${OUT}/state/lock
if ! mkdir "${LOCK}" 2> /dev/null; then
  other=$(cat "${LOCK}/pid" 2> /dev/null || true)
  if lock_live "${other}" "$(cat "${LOCK}/boot" 2> /dev/null || true)"; then
    die "another campaign (pid ${other}) is running in ${OUT} (if it is not, remove ${LOCK})"
  fi
  say "taking over the lock of an earlier session (pid ${other:-unknown}), which no longer runs"
fi
echo "$$" > "${LOCK}/pid" || die "cannot write ${LOCK}/pid"
boot_id > "${LOCK}/boot"

# The stop file, which stops the session as SIGTERM does. One that was
# there when the script started is left from an earlier session and would
# stop this one at once: it goes, now that no other session can be
# waiting for it. One written since, during the setup too, stops this
# session.
STOPFILE=${OUT}/STOP
if [[ ${STOP_OLD} == true && -e ${STOPFILE} ]]; then
  rm -f "${STOPFILE}"
  say "removed the stop file ${STOPFILE} of an earlier session"
fi

# check_stop: a stop file stops the session as SIGTERM does; it goes.
check_stop() {
  if [[ -z ${SIGNALED} && -e ${STOPFILE} ]]; then
    rm -f "${STOPFILE}"
    say "found the stop file ${STOPFILE}: stopping as on SIGTERM"
    SIGNALED=TERM
  fi
}

# On Windows, go and the test binaries put their temporary files in TMP,
# TEMP and GOTMPDIR, which Git Bash points at the user's temporary
# directory. A test binary that is terminated leaves its fuzzing workers'
# shared memory files there (100 MB each), and go its build directory:
# keep them in state/tmp, where clean_tmp removes them.
TMPD=${OUT}/state/tmp
if [[ ${WINDOWS} == true ]]; then
  mkdir -p "${TMPD}" || die "cannot make ${TMPD}"
  TMP=$(cygpath -w "${TMPD}") || die "cannot convert the path ${TMPD}"
  TEMP=${TMP}
  GOTMPDIR=${TMP}
  export TMP TEMP GOTMPDIR
fi

# clean_tmp removes what stopped jobs left in state/tmp, when none of this
# campaign's go commands runs. A file still in use stays.
clean_tmp() {
  local f n=0
  [[ -d ${TMPD} ]] || return 0
  for f in "${TMPD}"/fuzz-* "${TMPD}"/go-build*; do
    [[ -e ${f} ]] || continue
    rm -rf "${f}" 2> /dev/null
    if ! [[ -e ${f} ]]; then
      n=$((n + 1))
    fi
  done
  if [[ ${n} -gt 0 ]]; then
    say "removed ${n} temporary files of stopped jobs from ${TMPD}"
  fi
}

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
    echo "prior=${PRIOR}"
    echo "machine=${MACHINE}"
    echo "started=${started}"
  } > "${OUT}/campaign.conf.tmp" || die "cannot write ${OUT}/campaign.conf"
  mv "${OUT}/campaign.conf.tmp" "${OUT}/campaign.conf" || die "cannot write ${OUT}/campaign.conf"
  COMMIT=${HEAD}
  echo 0 > "${OUT}/state/consumed"
  if [[ -n ${SEED} ]]; then
    mkdir -p "${CACHE}/fuzz" || die "cannot make ${CACHE}/fuzz"
    cp -R "${SEED}/." "${CACHE}/fuzz/" || die "cannot copy the corpora of ${SEED}"
    say "corpora copied from ${SEED}"
  fi
  report=$(plan_report "${plan}")
  say "plan: ${report//$'\n'/ }"
elif [[ ${HEAD} != "${COMMIT}" ]]; then
  rm -rf "${LOCK}"
  die "the checkout is at ${HEAD}, the campaign in ${OUT} started at ${COMMIT}: one campaign fuzzes one commit; use another directory"
fi

# ---- The session.

# Without git there is no commit to compare the tree with: say so rather
# than "clean", which the gate reads as "the release commit, unchanged".
modified='not a git checkout'
if [[ ${GIT} == true ]]; then
  modified=clean
  changes=$(git -C "${MODULE_NATIVE}" status --porcelain --untracked-files=no 2> /dev/null || true)
  if [[ -n ${changes} ]]; then
    modified='modified (uncommitted changes)'
  fi
fi
branch=$(git -C "${MODULE_NATIVE}" rev-parse --abbrev-ref HEAD 2> /dev/null || echo unknown)
gover=$(go version)
system="$(uname -srm 2> /dev/null), bash ${BASH_VERSION}"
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
  echo "system: ${system}"
  echo "GODEBUG=${GODEBUG:-} GOFLAGS=${GOFLAGS:-}"
  echo "cpu: ${cpu}; ${allcpu} cores online, ${CORES} used; memory ${mem}"
  echo "simd: ${simd}"
  echo "cpu flags: ${flags}"
  echo
} >> "${OUT}/env.txt"

# The jobs, from plan.tsv, and their state.
NJ=0
declare -a J_NAME J_CLASS J_PKG J_TARGET J_TAGS J_PLAN
declare -a J_STATUS J_WALL J_FUZZ J_EXECS J_RUNS J_CRASH J_PID J_SUSPECT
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
  J_SUSPECT[NJ]=0
  if [[ -f ${OUT}/state/jobs/${name} ]]; then
    suspects=''
    read -r st wall fuzz execs runs crashers pid suspects < "${OUT}/state/jobs/${name}"
    J_STATUS[NJ]=${st:-pending}
    J_WALL[NJ]=${wall:-0}
    J_FUZZ[NJ]=${fuzz:-0}
    J_EXECS[NJ]=${execs:-0}
    J_RUNS[NJ]=${runs:-0}
    J_CRASH[NJ]=${crashers:-0}
    J_PID[NJ]=${pid:-0}
    J_SUSPECT[NJ]=${suspects:-0}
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
ncoretargets=$(count_targets core < "${OUT}/plan.tsv")
SLOTS=$(slots "${ntargets}" "${ncoretargets}")
# The cores, spread over the slots: the workers of the processes running
# at once add up to them.
declare -a S_JOB S_PAR
for ((k = 0; k < SLOTS; k++)); do
  S_JOB[k]=-1
  S_PAR[k]=$((CORES / SLOTS + (k < CORES % SLOTS ? 1 : 0)))
done

save_job() {
  local j=$1 f=${OUT}/state/jobs/${J_NAME[$1]}
  printf '%s %d %d %d %d %d %d %d\n' "${J_STATUS[j]}" "${J_WALL[j]}" "${J_FUZZ[j]}" "${J_EXECS[j]}" \
    "${J_RUNS[j]}" "${J_CRASH[j]}" "${J_PID[j]}" "${J_SUSPECT[j]}" > "${f}.tmp" && mv "${f}.tmp" "${f}"
}

corpus_dir() {
  printf '%s/testdata/fuzz/%s\n' "${MODULE}/${J_PKG[$1]}" "${J_TARGET[$1]}"
}

# new_inputs J prints the names of the files J's last run wrote into its
# corpus directory, testdata/fuzz/<Target> of the checkout: those that were
# not there when it started.
new_inputs() {
  local j=$1 dir before f
  dir=$(corpus_dir "${j}")
  before=${OUT}/state/jobs/${J_NAME[j]}.before
  [[ -d ${dir} ]] || return 0
  for f in "${dir}"/*; do
    [[ -f ${f} ]] || continue
    if [[ -f ${before} ]] && grep -Fqx -- "${f##*/}" "${before}"; then
      continue
    fi
    printf '%s\n' "${f##*/}"
  done
}

# replay J FILE runs J's target on FILE of its corpus directory, as go test
# runs a seed, with J's tags and the campaign's environment, and sets
# REPLAY_RESULT to how it went: fails (the target fails on it again),
# passes, broken (it ran but ended without a result: a fatal error such as
# a stack overflow, a hang past the timeout, or the replay killed), or
# unknown (it did not run: a build error, the replay killed before). The
# output goes to logs/<job>.<run>.replay.log. The replay runs in a process
# group of its own, as a job does, and this shell looks at it every second:
# a signal or the stop file ends it then (it has no result), not when it is
# done, up to REPLAY_TIMEOUT later.
replay() {
  local j=$1 f=$2 log re name t rc=0 n
  log=${OUT}/logs/${J_NAME[j]}.${J_RUNS[j]}.replay.log
  re=$(printf '%s\n' "${f}" | sed 's/[][\.*^$+?(){}|]/\\&/g')
  local -a cmd=(go test -count=1 -v -run "^${J_TARGET[j]}\$/^${re}\$" -timeout "${REPLAY_TIMEOUT}")
  if [[ ${J_TAGS[j]} != - ]]; then
    cmd+=(-tags "${J_TAGS[j]}")
  fi
  cmd+=("./${J_PKG[j]}")
  t=$(stamp)
  printf '# %s: %s (%s)\n' "${J_NAME[j]}" "${cmd[*]}" "${t}" >> "${log}"
  set -m
  "${cmd[@]}" > "${log}.part" 2>&1 < /dev/null &
  REPLAY_PID=$!
  set +m
  while kill -0 "${REPLAY_PID}" 2> /dev/null; do
    check_stop
    if [[ -n ${SIGNALED} ]]; then
      job_stop "${REPLAY_PID}"
      n=0
      while [[ ${n} -lt ${REPLAY_STOP_WAIT} ]] && kill -0 "${REPLAY_PID}" 2> /dev/null; do
        sleep 1
        n=$((n + 1))
      done
      job_kill "${REPLAY_PID}"
      break
    fi
    sleep 1
  done
  wait "${REPLAY_PID}" || rc=$?
  REPLAY_PID=0
  cat "${log}.part" >> "${log}"
  echo "# exit ${rc}" >> "${log}"
  name=${J_TARGET[j]}/${f}
  if [[ ${rc} -eq 0 ]] && grep -qF -- "--- PASS: ${name} (" "${log}.part"; then
    REPLAY_RESULT=passes
  elif [[ ${rc} -ne 0 ]] && grep -qF -- "--- FAIL: ${name} (" "${log}.part"; then
    REPLAY_RESULT=fails
  elif [[ ${rc} -ne 0 ]] && grep -qF -- "=== RUN   ${name}" "${log}.part"; then
    REPLAY_RESULT=broken
  else
    REPLAY_RESULT=unknown
  fi
  rm -f "${log}.part"
}

# fuzz_report J prints what the log of J's last run says of the failing
# input the fuzzer wrote: none (no "Failing input written to" line: the
# fuzzer did not get to report one), lost or crash. Lost: on Windows, the
# message before that line is the fuzzer's "fuzzing process hung or
# terminated unexpectedly" with an exit status other than 2, all it can
# say there of a worker that ended before it, as one killed from outside
# does. Crash: any other message, the target failed on the input. Exit
# status 2 is Go's own, for a panic, a fatal error or a hang (the worker's
# own panic after 60 s on one input). On Linux and macOS the fuzzer
# records no input for a worker that a signal from outside ends ("no
# crash will be recorded"), so there the message is always a crash.
fuzz_report() {
  local log=${OUT}/logs/${J_NAME[$1]}.${J_RUNS[$1]}.log
  if ! [[ -f ${log} ]]; then
    echo none
    return
  fi
  # The message is the first line after the "--- FAIL: <Target> (" line
  # that is not blank: "    fuzzing process hung or terminated
  # unexpectedly: exit status 0xffffffff" (or "unexpectedly while
  # minimizing: ..."), or "    --- FAIL: <Target> (0.00s)" and the
  # target's own output.
  awk -v t="--- FAIL: ${J_TARGET[$1]} (" -v win="${WINDOWS}" '
    index($0, t) == 1 { after = 1; msg = ""; next }
    /^[[:space:]]*Failing input written to / {
      found = 1
      if (msg !~ /^[[:space:]]*fuzzing process hung or terminated unexpectedly/ || win != "true" ||
        msg ~ /exit status 2[[:space:]]*$/) crash = 1
      after = 0
      msg = ""
      next
    }
    after && NF > 0 { msg = $0; after = 0 }
    END { print (!found ? "none" : (crash ? "crash" : "lost")) }
  ' "${log}"
}

# keep_inputs DIR DEST LIST copies the files of DIR named in LIST (one per
# line) into DEST.
keep_inputs() {
  local f ok=0
  while IFS= read -r f; do
    if [[ -n ${f} ]] && ! { mkdir -p "$2" && cp -p "$1/${f}" "$2/"; }; then
      say "cannot copy $1/${f} to $2: it stays in the checkout"
      ok=1
    fi
  done <<< "$3"
  return "${ok}"
}

# had_time J: J has fuzzed at least 90% of its planned time.
had_time() {
  [[ $((J_FUZZ[$1] * 10)) -ge $((J_PLAN[$1] * 9)) ]]
}

# finish_job J STATUS_CODE WALL records the end of J's run. The new inputs
# of the run are replayed first. Until they are, the state file still says
# "running", so that a session that ends meanwhile leaves them to the next
# one; for a run that ended on its own (no J_REASON), state/jobs/<job>.ended
# says so first, so that the next session counts the run the same. A
# replay with a result counts whatever happens meanwhile; one without
# (which is what a replay that a shutdown ends looks like) waits SETTLE
# seconds, and if the session is stopping by then, the inputs are left to
# the next session. A session that is stopping starts no replay: it leaves
# the inputs to the next session as well.
finish_job() {
  local j=$1 rc=$2 wall=$3 log parsed el ex seen status ended=false
  local dir list f v i c=0 s=0 crashed='' suspects='' kept=true report=''
  local -a inputs=()
  # The run's go test has ended, or was stopped: its number is no longer
  # this session's to signal.
  J_PID[j]=0
  if [[ -z ${J_REASON[j]} ]]; then
    echo "${rc} ${wall}" > "${OUT}/state/jobs/${J_NAME[j]}.ended"
  fi
  log=${OUT}/logs/${J_NAME[j]}.${J_RUNS[j]}.log
  parsed=$(parse_log "${log}")
  read -r el ex seen <<< "${parsed}"
  dir=$(corpus_dir "${j}")
  list=$(new_inputs "${j}")
  while IFS= read -r f; do
    if [[ -n ${f} ]]; then
      inputs+=("${f}")
    fi
  done <<< "${list}"
  if [[ ${#inputs[@]} -gt 0 ]]; then
    report=$(fuzz_report "${j}")
  fi
  for ((i = 0; i < ${#inputs[@]}; i++)); do
    f=${inputs[i]}
    check_stop
    if [[ -n ${SIGNALED} ]]; then
      save_job "${j}"
      say "${J_NAME[j]}: the session stops (SIG${SIGNALED}) before input ${f} is replayed; the inputs of run ${J_RUNS[j]} stay in ${dir} for the next session to check"
      return
    fi
    replay "${j}" "${f}"
    v=${REPLAY_RESULT}
    if [[ ${v} != passes && ${v} != fails && -z ${SIGNALED} ]]; then
      settle
    fi
    if [[ ${v} != passes && ${v} != fails && -n ${SIGNALED} ]]; then
      save_job "${j}"
      say "${J_NAME[j]}: the replay of input ${f} ended without a result while the session stops (SIG${SIGNALED}); the inputs of run ${J_RUNS[j]} stay in ${dir} for the next session to check"
      return
    fi
    case ${v} in
      fails)
        c=$((c + 1))
        crashed=${crashed}${f}$'\n'
        say "${J_NAME[j]}: input ${f} fails again when replayed"
        ;;
      passes)
        if [[ -n ${J_REASON[j]} && ${report} != crash ]]; then
          s=$((s + 1))
          suspects=${suspects}${f}$'\n'
          say "${J_NAME[j]}: input ${f} passes when replayed, and the run did not end on its own (${J_REASON[j]}): a suspect, not a failure"
        elif [[ -n ${J_REASON[j]} ]]; then
          c=$((c + 1))
          crashed=${crashed}${f}$'\n'
          say "${J_NAME[j]}: input ${f} passes when replayed, and the run did not end on its own (${J_REASON[j]}), but its log shows the target failing on it (logs/${J_NAME[j]}.${J_RUNS[j]}.log): it counts as a failure"
        else
          c=$((c + 1))
          crashed=${crashed}${f}$'\n'
          say "${J_NAME[j]}: input ${f} passes when replayed, but the run failed on it on its own: it counts as a failure"
        fi
        ;;
      broken)
        c=$((c + 1))
        crashed=${crashed}${f}$'\n'
        say "${J_NAME[j]}: input ${f} ends the replay without a result (a fatal error or a hang; logs/${J_NAME[j]}.${J_RUNS[j]}.replay.log): it counts as a failure"
        ;;
      *)
        c=$((c + 1))
        crashed=${crashed}${f}$'\n'
        say "${J_NAME[j]}: input ${f} could not be replayed (logs/${J_NAME[j]}.${J_RUNS[j]}.replay.log): it counts as a failure"
        ;;
    esac
  done
  # Copied out before the state is saved and removed from the checkout
  # after, so that the inputs are always in one place or the other.
  keep_inputs "${dir}" "${OUT}/crashers/${J_PKG[j]}/testdata/fuzz/${J_TARGET[j]}" "${crashed}" || kept=false
  keep_inputs "${dir}" "${OUT}/suspect/${J_PKG[j]}/testdata/fuzz/${J_TARGET[j]}" "${suspects}" || kept=false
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
          ended=true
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
  J_SUSPECT[j]=$((J_SUSPECT[j] + s))
  # A job without a failure is ok once it has had its time (90% of the
  # plan), however its last run ended. Short: it ran all the time it was
  # given, but the campaign could give it no more.
  case ${status} in
    ok | cut | stopped)
      if had_time "${j}"; then
        status=ok
      elif [[ ${status} == ok ]]; then
        status=short
      elif [[ ${J_FUZZ[j]} -eq 0 ]]; then
        # Stopped before it fuzzed at all: it has not run.
        status=pending
      fi
      ;;
    *) ;;
  esac
  J_STATUS[j]=${status}
  save_job "${j}"
  rm -f "${OUT}/state/jobs/${J_NAME[j]}.ended"
  if [[ ${kept} == true && ${#inputs[@]} -gt 0 ]]; then
    for ((i = 0; i < ${#inputs[@]}; i++)); do
      rm -f "${dir}/${inputs[i]}"
    done
  fi
  # The directories the fuzzer made, if empty now.
  rmdir "${dir}" "${dir%/*}" "${dir%/*/*}" 2> /dev/null
  local msg="${J_NAME[j]}: ${status} (exit ${rc}) after ${wall} s, fuzzed ${el} s, ${ex} execs"
  if [[ ${c} -gt 0 ]]; then
    msg="${msg}; ${c} new failing inputs in crashers/${J_PKG[j]}/testdata/fuzz/${J_TARGET[j]}"
  fi
  if [[ ${s} -gt 0 ]]; then
    msg="${msg}; ${s} inputs from an interrupted run did not reproduce, in suspect/${J_PKG[j]}/testdata/fuzz/${J_TARGET[j]}"
  fi
  if [[ ${status} == fail || ${status} == crash || ${status} == timeout ]]; then
    msg="${msg}; log: logs/${J_NAME[j]}.${J_RUNS[j]}.log"
  fi
  say "${msg}"
  # The time a job spends besides fuzzing, for the jobs still to start.
  if [[ ${ended} == true && ${c} -eq 0 && ${wall} -ge ${el} ]]; then
    OV_SUM=$((OV_SUM + wall - el))
    OV_N=$((OV_N + 1))
    set_overhead
    echo "${OV_SUM} ${OV_N}" > "${OUT}/state/overhead"
  fi
}

# settle waits SETTLE seconds on the clock of SECONDS, however the sleep
# processes it runs end: a machine going down may end those first.
settle() {
  local until=$((SECONDS + SETTLE))
  while [[ ${SECONDS} -lt ${until} ]]; do
    sleep 1 2> /dev/null
  done
}

# ---- Stopping jobs.
#
# A job runs in a process group of its own: go, the test binary and its
# fuzzing workers. On Linux and macOS, SIGINT to the group stops the
# fuzzer gracefully, and SIGKILL ends whatever remains.
#
# In Git Bash, go and the test binaries are native Windows programs, and
# no signal from bash stops them gracefully: go ignores SIGINT and waits
# for the test binary, which gets no Ctrl-C; SIGTERM (and SIGKILL, though
# less often) ends the workers before the test binary, which may then
# record the input a lost worker had as a failing one, a false crash. So
# on Windows a stop terminates, level by level from the top, the processes
# below go: the test binary first, then its workers. stop-tree.ps1 does
# it, as only Windows knows the parent of a native process. The fuzzer
# writes each new corpus input when it finds it, so the corpus loses
# nothing; only the seconds since the log's last progress line go
# uncounted.
STOP_PS1=

# write_stop_ps1 FILE writes the PowerShell script that terminates the
# processes below the Windows pids given as its arguments.
write_stop_ps1() {
  cat > "$1" << 'EOF'
# Written by campaign.sh. Terminates the processes below the Windows pids
# given as arguments (go test processes), level by level from the top:
# the test binaries (the fuzzing coordinators) before their workers, so
# that no coordinator sees a worker end and records that as a crash. The
# given processes themselves are left to the script.
$roots = @($args | ForEach-Object { [int]$_ })
$all = @(Get-CimInstance Win32_Process -Property ProcessId, ParentProcessId, CreationDate)
$level = @($all | Where-Object { $roots -contains [int]$_.ProcessId })
while ($level.Count -gt 0) {
  $next = @()
  foreach ($parent in $level) {
    # A child starts after its parent: a process whose parent pid now
    # names another process is not that one's child.
    $next += @($all | Where-Object { $_.ParentProcessId -eq $parent.ProcessId -and $_.ProcessId -ne $parent.ProcessId -and $_.CreationDate -ge $parent.CreationDate })
  }
  foreach ($p in $next) { Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue }
  foreach ($p in $next) { Wait-Process -Id $p.ProcessId -Timeout 10 -ErrorAction SilentlyContinue }
  $level = $next
}
EOF
}

# win_stop PID... terminates the jobs PID (pids of this bash) and every
# process below them, the topmost first.
win_stop() {
  local p w ps1
  local -a wins=()
  for p in "$@"; do
    w=$(cat "/proc/${p}/winpid" 2> /dev/null) || continue
    if [[ ${w} =~ ^[0-9]+$ ]]; then
      wins+=("${w}")
    fi
  done
  if [[ ${#wins[@]} -gt 0 && -n ${STOP_PS1} ]] && ps1=$(cygpath -w "${STOP_PS1}"); then
    powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "${ps1}" "${wins[@]}" < /dev/null > /dev/null 2>&1
  fi
  for p in "$@"; do
    kill -KILL "${p}" 2> /dev/null
  done
  return 0
}

# job_stop PID... asks the jobs PID to stop, gracefully where that works.
job_stop() {
  local p
  if [[ ${WINDOWS} == true ]]; then
    win_stop "$@"
    return 0
  fi
  for p in "$@"; do
    kill -INT -- "-${p}" 2> /dev/null || kill -INT "${p}" 2> /dev/null || true
  done
}

# job_kill PID... ends whatever remains of the jobs PID.
job_kill() {
  local p
  if [[ ${WINDOWS} == true ]]; then
    win_stop "$@"
    return 0
  fi
  for p in "$@"; do
    kill -KILL -- "-${p}" 2> /dev/null || kill -KILL "${p}" 2> /dev/null || true
  done
}

if [[ ${WINDOWS} == true ]]; then
  if command -v powershell.exe > /dev/null 2>&1; then
    STOP_PS1=${OUT}/state/stop-tree.ps1
    write_stop_ps1 "${STOP_PS1}" || die "cannot write ${STOP_PS1}"
  else
    say "warning: no powershell.exe in PATH: a stop ends go's processes in the order Git Bash picks, and a test binary may report a false crash"
  fi
fi

# launch_job J SLOT FUZZTIME starts J in a process group of its own.
launch_job() {
  local j=$1 k=$2 fz=$3 log dir t
  J_RUNS[j]=$((J_RUNS[j] + 1))
  log=${OUT}/logs/${J_NAME[j]}.${J_RUNS[j]}.log
  dir=$(corpus_dir "${j}")
  rm -f "${OUT}/state/jobs/${J_NAME[j]}.ended"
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
  # a Ctrl-C at the terminal reaches only this script. (In a Windows
  # console it reaches every program in it: the fuzzers stop as well.)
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
  job_stop "${J_PID[j]}"
}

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
  local pid=${J_PID[$1]} g
  [[ ${pid} -gt 0 ]] || return 1
  if [[ ${WINDOWS} == true ]]; then
    # Git Bash's ps has no -o; its /proc has the group and the command
    # line of the process that stands for the native go.
    g=$(cat "/proc/${pid}/pgid" 2> /dev/null) || return 1
    [[ ${g} == "${pid}" ]] || return 1
    proc_args "${pid}" |
      awk -v t="${J_TARGET[$1]}" 'index($0, "fuzz") && index($0, t) { f = 1 } END { exit !f }'
    return
  fi
  ps -ax -o pgid= -o command= 2> /dev/null |
    awk -v g="${pid}" -v t="${J_TARGET[$1]}" '$1 == g && index($0, "fuzz") && index($0, t) { f = 1 } END { exit !f }'
}

# A signal makes the session stop the replays and the jobs and end, and
# so does the stop file (STOPFILE), as SIGTERM. From here on: the runs
# that an earlier session left take replays, a build each, and minutes for
# one that hangs (REPLAY_TIMEOUT).
if [[ ${WINDOWS} == true ]]; then
  trap 'SIGNALED=${SIGNALED:-INT}; JOBS_SIGNALED=true' INT
else
  trap 'SIGNALED=${SIGNALED:-INT}' INT
fi
trap 'SIGNALED=${SIGNALED:-TERM}; JOBS_SIGNALED=true' TERM
trap 'SIGNALED=${SIGNALED:-HUP}; JOBS_SIGNALED=true' HUP
# Output to a closed pipe (a tee that died) must not kill the campaign. A
# handler rather than an ignored signal, which the jobs would inherit.
trap ':' PIPE

# On any exit, leave no go test running and free the directory.
# shellcheck disable=SC2329 # run by the EXIT trap
cleanup() {
  local j
  local -a pids=()
  for ((j = 0; j < NJ; j++)); do
    if [[ ${J_STATUS[j]} == running && ${J_PID[j]} -gt 0 ]]; then
      pids+=("${J_PID[j]}")
    fi
  done
  if [[ ${REPLAY_PID} -gt 0 ]]; then
    pids+=("${REPLAY_PID}")
  fi
  if [[ ${#pids[@]} -gt 0 ]]; then
    job_stop "${pids[@]}"
    sleep 3
    job_kill "${pids[@]}"
  fi
  rm -rf "${LOCK}"
}
trap cleanup EXIT

# A job left "running" by a session that ended without stopping it (the
# script killed, the machine restarted): stop what may remain of it, count
# what its log shows, and replay the inputs it left. A restart can make
# the fuzzer write the input of a worker that ended before it as a failing
# one; such an input passes when replayed, its log shows no failure of the
# target, and it is kept as a suspect. A run that the earlier session saw
# end on its own, but whose inputs it had no time to replay, counts as
# that session would have counted it. A stop ends the replay that runs
# and leaves the runs not yet checked to the next session; the session
# then ends as the loop at the end makes it.
#
# First every go test left running stops, so that none fuzzes on during
# the replays. Their numbers are not this session's processes after that,
# whatever runs under them now.
for ((j = 0; j < NJ; j++)); do
  if [[ ${J_STATUS[j]} == running ]]; then
    if ours "${j}"; then
      say "${J_NAME[j]}: stopping the go test left running by an earlier session (process group ${J_PID[j]})"
      job_stop "${J_PID[j]}"
      sleep 5
      if ours "${j}"; then
        job_kill "${J_PID[j]}"
      fi
    fi
    J_PID[j]=0
  fi
done
for ((j = 0; j < NJ; j++)); do
  if [[ ${J_STATUS[j]} == running ]]; then
    check_stop
    if [[ -n ${SIGNALED} ]]; then
      save_job "${j}"
      say "${J_NAME[j]}: the session stops (SIG${SIGNALED}) before it checks run ${J_RUNS[j]}; the run is left to the next session"
      continue
    fi
    erc='' ewall=''
    if [[ -f ${OUT}/state/jobs/${J_NAME[j]}.ended ]]; then
      read -r erc ewall < "${OUT}/state/jobs/${J_NAME[j]}.ended"
    fi
    if [[ ${erc} =~ ^[0-9]+$ && ${ewall} =~ ^[0-9]+$ ]]; then
      say "${J_NAME[j]}: run ${J_RUNS[j]} ended on its own (exit ${erc}) before an earlier session replayed its inputs"
      J_REASON[j]=''
      finish_job "${j}" "${erc}" "${ewall}"
    else
      J_REASON[j]=recovered
      parsed=$(parse_log "${OUT}/logs/${J_NAME[j]}.${J_RUNS[j]}.log")
      read -r el _ _ <<< "${parsed}"
      finish_job "${j}" 1 "${el}"
    fi
  fi
done
clean_tmp

# write_summary rewrites summary.tsv and summary.md.
write_summary() {
  local j st tsv=${OUT}/summary.tsv md=${OUT}/summary.md used total_fuzz=0 total_execs=0
  local n_ok=0 n_fail=0 n_open=0 n_suspect=0 verdict
  used=$(cat "${OUT}/state/consumed" 2> /dev/null || echo 0)
  {
    printf 'job\tclass\ttags\tplanned_s\twall_s\tfuzz_s\texecs\truns\tstatus\tcrashers\tsuspects\n'
    for ((j = 0; j < NJ; j++)); do
      printf '%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%s\t%d\t%d\n' "${J_NAME[j]}" "${J_CLASS[j]}" "${J_TAGS[j]}" \
        "${J_PLAN[j]}" "${J_WALL[j]}" "${J_FUZZ[j]}" "${J_EXECS[j]}" "${J_RUNS[j]}" "${J_STATUS[j]}" "${J_CRASH[j]}" \
        "${J_SUSPECT[j]}"
    done
  } > "${tsv}.tmp" && mv "${tsv}.tmp" "${tsv}"
  for ((j = 0; j < NJ; j++)); do
    st=${J_STATUS[j]}
    total_fuzz=$((total_fuzz + J_FUZZ[j]))
    total_execs=$((total_execs + J_EXECS[j]))
    n_suspect=$((n_suspect + J_SUSPECT[j]))
    # Only ok passes: a target that did not get its time is not done
    # (short, cut, stopped, pending), and the gate does not pass on it.
    case ${st} in
      ok) n_ok=$((n_ok + 1)) ;;
      crash | fail | timeout) n_fail=$((n_fail + 1)) ;;
      *) n_open=$((n_open + 1)) ;;
    esac
  done
  if [[ ${n_fail} -gt 0 ]]; then
    verdict="FAILED: ${n_fail} of ${NJ} jobs found a failing input or failed"
  elif [[ ${n_open} -gt 0 ]]; then
    verdict="INCOMPLETE: ${n_open} of ${NJ} jobs have not had 90% of their time (resume, or fuzz their targets again in a new campaign with -s and -f)"
  else
    verdict="PASSED: all ${NJ} jobs fuzzed at least 90% of their time without a failure"
  fi
  {
    echo "# Fuzz campaign"
    echo
    echo "- Directory: \`${OUT}\`"
    echo "- Commit: ${COMMIT} (${branch}), ${modified}"
    echo "- Go: ${gover}; ${goenv}"
    echo "- System: ${system}"
    echo "- CPU: ${cpu}; ${CORES} of ${allcpu} cores, ${SLOTS} go test processes at once; memory ${mem}"
    echo "- SIMD: ${simd}"
    echo "- Plan: tier ${TIER} (core ${CORE_PCT}%), purego ${PUREGO_PCT}%${FILTER:+, targets matching \`${FILTER}\`}; ${DURATION} s"
    if [[ ${PRIOR} -gt 0 ]]; then
      echo "- Continues earlier campaigns of ${PRIOR} s on this machine (-s): $((PRIOR + DURATION)) s of its ${MACHINE} s in all"
    elif [[ ${MACHINE} -ne ${MACHINE_DEFAULT} ]]; then
      echo "- The machine is lent for ${MACHINE} s (-m)"
    fi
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
      echo "output in \`logs/\`, with the replay of each input in \`<job>.<run>.replay.log\`. To"
      echo "reproduce: \`cp -R ${OUT}/crashers/. <checkout>\`, then \`go test -run '^<Target>\$' ./<package>\`"
      echo "in the checkout."
    fi
    if [[ ${n_suspect} -gt 0 ]]; then
      echo
      echo "${n_suspect} inputs from an interrupted run did not reproduce: the fuzzer wrote them as failing"
      echo "in a run that the campaign stopped or did not see end (a restart, a kill), the run's log"
      echo "shows no failure of the target on them (at most a fuzzing process that \"hung or terminated"
      echo "unexpectedly\"), and they pass when replayed, so they do not count as failures. The fuzzer"
      echo "writes such an input when its worker processes end before it, as a restart of Windows can"
      echo "make them do. They are in \`suspect/\`, in the layout of the module, and their replays in"
      echo "\`logs/<job>.<run>.replay.log\`:"
      echo
      for ((j = 0; j < NJ; j++)); do
        if [[ ${J_SUSPECT[j]} -gt 0 ]]; then
          echo "- ${J_NAME[j]}: ${J_SUSPECT[j]}"
        fi
      done
    fi
    echo
    echo "Statuses: ok, fuzzed at least 90% of its planned time without a failure; short, ran"
    echo "all the time it was given, but that was less than 90% of its plan (the campaign fell"
    echo "behind); cut, stopped at the end of the campaign's time before 90% of its plan; crash,"
    echo "found failing inputs (each fails again when replayed, or its run failed on it on its own,"
    echo "or the run's log shows the target failing on it); fail, failed without one (a build"
    echo "error, a failing seed; see its log); timeout, ran ${JOB_GRACE} s past its fuzzing time;"
    echo "stopped, stopped by a signal before 90% of its plan (resumes); running, the session stopped"
    echo "before it replayed the new inputs of the job's last run (resumes: the next session replays"
    echo "them); pending, not run yet. Only ok passes."
  } > "${md}.tmp" && mv "${md}.tmp" "${md}"
  RESULT_FAIL=${n_fail}
  RESULT_OPEN=${n_open}
  VERDICT=${verdict}
  if [[ ${n_suspect} -gt 0 ]]; then
    VERDICT="${verdict}; ${n_suspect} inputs from an interrupted run did not reproduce (suspect/)"
  fi
}

# The end of this session, on the clock of SECONDS, which started with the
# script: the time left of the campaign.
consumed0=$(cat "${OUT}/state/consumed" 2> /dev/null || echo 0)
[[ ${consumed0} =~ ^[0-9]+$ ]] || consumed0=0
remaining=$((DURATION - consumed0))
END_AT=${remaining}
STOP_AT=$((END_AT - STOP_MARGIN))

say "campaign in ${OUT}: ${MODULE} at ${COMMIT}, ${NJ} jobs, ${SLOTS} at once on ${CORES} cores; ${remaining} s left of ${DURATION} s"

# resumable J: J has fuzzing time left to run: at least the shortest run,
# or less but without it J has not had 90% of its time (then it runs for
# the shortest run).
resumable() {
  local rest=$((J_PLAN[$1] - J_FUZZ[$1]))
  case ${J_STATUS[$1]} in
    pending | stopped | cut | short)
      [[ ${rest} -ge ${MIN_FUZZ} ]] || { [[ ${rest} -gt 0 ]] && ! had_time "$1"; }
      ;;
    *) return 1 ;;
  esac
}

# A job that has fuzzed all its time but a few seconds, and at least 90%
# of it, is done.
for ((j = 0; j < NJ; j++)); do
  case ${J_STATUS[j]} in
    stopped | cut | short)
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
  check_stop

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
    if [[ -n ${J_REASON[j]} && ${WINDOWS} == false ]]; then
      # Whatever of the group outlived its leader. (On Windows the stop
      # ended the processes below go before go; its pid is free now.)
      kill -KILL -- "-${J_PID[j]}" 2> /dev/null || true
    fi
    if [[ -z ${J_REASON[j]} && ${rc} -ne 0 ]]; then
      # A run that failed on its own. A restart or shutdown of the
      # machine ends the jobs, their fuzzing workers and this script in no
      # set order: wait before the run counts, so that this script ends
      # first if that is what happens; the next session then checks what
      # the run left. A run that ended with a signal that may have reached
      # it too (all of a shutdown's processes get SIGTERM) was stopped. The
      # stop file, and a SIGINT outside Windows, reach this script only:
      # then the run failed on its own.
      settle
      if [[ ${JOBS_SIGNALED} == true ]]; then
        J_REASON[j]=stop
      fi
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
      job_kill "${J_PID[j]}"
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
      # Its planned time, scaled down as little as possible when the jobs
      # still to run would not fit in the time left: by the same factor
      # for each, so that the jobs that start last are not the ones left
      # short. FIT_AWK runs them as this loop does, with the measured
      # time a job spends besides fuzzing.
      now=${SECONDS}
      left=$((STOP_AT - now))
      if [[ ${left} -lt $((MIN_FUZZ + OVERHEAD)) ]]; then
        out_of_time=true
        break
      fi
      fit=$({
        for ((m = 0; m < SLOTS; m++)); do
          i=${S_JOB[m]}
          if [[ ${i} -ge 0 ]]; then
            r=$((J_START[i] + J_FZ[i] + OVERHEAD - now))
            if [[ ${r} -lt 1 ]]; then
              r=1
            fi
            printf 'busy %d %d %s.%s\n' "${m}" "${r}" "${J_PKG[i]}" "${J_TARGET[i]}"
          fi
        done
        for ((j = 0; j < NJ; j++)); do
          if [[ ${J_TRIED[j]} == false ]] && resumable "${j}"; then
            printf 'job %s.%s %d\n' "${J_PKG[j]}" "${J_TARGET[j]}" "$((J_PLAN[j] - J_FUZZ[j]))"
          fi
        done
      } | LC_ALL=C awk -v S="${SLOTS}" -v L="${left}" -v OV="${OVERHEAD}" -v MIN="${MIN_FUZZ}" "${SIM_AWK} ${FIT_AWK}")
      factor=${fit%% *}
      [[ ${factor} =~ ^-?[0-9]+$ ]] || factor=10000
      want=$((J_PLAN[pick] - J_FUZZ[pick]))
      fz=${want}
      if [[ ${factor} -lt 0 ]]; then
        # Even the shortest runs do not fit: each gets the shortest.
        fz=${MIN_FUZZ}
      elif [[ ${factor} -lt 10000 ]]; then
        fz=$((want * factor / 10000))
      fi
      if [[ ${fz} -gt $((left - OVERHEAD)) ]]; then
        fz=$((left - OVERHEAD))
      fi
      # Every target is worth a short run rather than none.
      if [[ ${fz} -lt ${MIN_FUZZ} ]]; then
        fz=${MIN_FUZZ}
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
# No job runs now.
clean_tmp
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
