#!/usr/bin/env bash
# campaign_test.sh tests campaign.sh with a fake go command and a fake
# targets.sh, so it fuzzes nothing and loads no core: plans in which a
# class of jobs stays empty, the limits of the duration and of the
# machine's time, CRLF line ends, and (without -q) short campaigns that
# pass, stop on a signal or on the stop file (also one written during the
# setup) and resume, find a crash, resume after the script and its job were
# killed at once (a restart) with an input left that passes or fails when
# replayed, resume after the script alone was killed (while it replayed an
# input, or while its job went on to fail), or run on a tree that is not a
# git checkout. It runs where campaign.sh runs: bash 3.2 (macOS) and later,
# Linux, and Git Bash on Windows.
#
# Usage: .github/fuzz/campaign_test.sh [-q]
#
#   -q  the plans and the refusals only, a few seconds; no campaign runs
#
# Exit status: 0 when every check passes, 1 otherwise.

set -u -o pipefail

here=$(cd "$(dirname "$0")" && pwd -P) || exit 1
campaign=${here}/campaign.sh
quick=false
if [[ ${1:-} == -q ]]; then
  quick=true
elif [[ $# -gt 0 ]]; then
  printf 'usage: %s [-q]\n' "${0##*/}" >&2
  exit 2
fi

# Git Bash or Cygwin, where some results of campaign.sh differ.
windows=false
case $(uname -s) in
  MINGW* | MSYS* | CYGWIN*) windows=true ;;
  *) ;;
esac

work=$(mktemp -d) || exit 1
# shellcheck disable=SC2329 # run by the EXIT trap
finish() {
  local f
  # A fake go left running is a failure of the test; end it anyway.
  for f in "${work}"/pids/*; do
    [[ -f ${f} ]] && kill -KILL "${f##*/}" 2> /dev/null
  done
  rm -rf "${work}"
}
trap finish EXIT

passed=0
failed=0
ok() {
  passed=$((passed + 1))
  printf 'ok    %s\n' "$1"
}
bad() {
  failed=$((failed + 1))
  printf 'FAIL  %s\n' "$*"
}

# ---- The fake module, targets.sh and go.

mod=${work}/mod
mkdir -p "${mod}/.github/fuzz" "${work}/bin" "${work}/pids" || exit 1
printf 'module example.com/fake\n\ngo 1.27\n' > "${mod}/go.mod"
for p in a b c d e f; do
  mkdir -p "${mod}/${p}"
done

# "<package> <Target> <class> <1 if it builds with -tags purego>": three
# core targets, three others, of which one has no purego build (as the
# !purego kernel fuzzers), one that crashes, and one that writes an input
# as the fuzzer does when its workers end before it.
export FAKE_TARGETS=${work}/targets.txt
cat > "${FAKE_TARGETS}" << 'EOF'
a FuzzA1 core 1
a FuzzA2 core 1
b FuzzB1 core 1
c FuzzC1 other 1
c FuzzC2 other 1
d FuzzD1 other 0
e FuzzCrash other 1
f FuzzLost other 1
EOF

# targets.sh's interface and output, from FAKE_TARGETS.
cat > "${mod}/.github/fuzz/targets.sh" << 'EOF'
#!/usr/bin/env bash
set -euo pipefail
tier=core arch=amd64 tags= filter=
while getopts ':C:t:a:T:f:' o; do
  case ${o} in
    t) tier=${OPTARG} ;;
    a) arch=${OPTARG} ;;
    T) tags=${OPTARG} ;;
    f) filter=${OPTARG} ;;
    *) ;;
  esac
done
# A stop file written while the campaign sets up.
if [[ -n ${FAKE_SETUP_STOP:-} ]]; then
  : > "${FAKE_SETUP_STOP}"
fi
while read -r pkg target class pure; do
  [[ ${tier} == all || ${class} == core ]] || continue
  [[ -z ${tags} || ${pure} == 1 ]] || continue
  if [[ -n ${filter} ]] && ! grep -Eq -- "${filter}" <<< "${pkg}.${target}"; then
    continue
  fi
  echo "${arch} ${pkg} ${target} ${class}"
done < "${FAKE_TARGETS}"
EOF

# go env, go version and go test -fuzz: a job prints the fuzzer's progress
# lines for its -fuzztime, and stops early on SIGINT as the fuzzer does. Its
# clock runs five times as fast as the wall clock (FAKE_TICK, the seconds
# of a fuzzing second), so that a job planned for most of a minute, long
# against the setup of the campaign on a slow machine, takes a few
# seconds. FuzzCrash writes a failing input after 2 s and fails (with
# FAKE_CRASH_DATA=flaky one that passes when replayed); its log shows a
# panic of the target, or with FAKE_CRASH_LOST set what Go prints for a
# worker that died ("fuzzing process hung or terminated unexpectedly").
# FuzzLost, once (until FAKE_LOST_ONCE exists), writes an input after 2
# fuzzing seconds and goes on: the test kills it then, as a restart would;
# with FAKE_LOST_END set to panic or lost, it fails on its own instead, as
# FuzzCrash does, once FAKE_LOST_GATE exists, or with quiet it ends without
# a report, as when the test binary is killed. As it ends so, FAKE_LOST_STOP
# stops the campaign in FAKE_LOST_OUT: "stopfile" writes its stop file, a
# signal name sends that signal to the script alone. Without -fuzz,
# "-run ^<Target>$/^<file>$" replays a corpus file as go test -v does: an
# input that holds "crash" fails; with FAKE_REPLAY_HANG set, the replay
# writes its pid there and hangs.
export FAKE_TICK=0.2
export FAKE_PIDS=${work}/pids
export FAKE_LOST_ONCE=${work}/lost-once
export FAKE_LOST_GATE=${work}/lost-gate
export FAKE_ENV_SEEN=${work}/env-seen
cat > "${work}/bin/go" << 'EOF'
#!/usr/bin/env bash
case $1 in
  env)
    shift
    # A slow machine: the go env GOOS GOARCH that each session runs once
    # takes FAKE_ENV_SLOW seconds more.
    if [[ -n ${FAKE_ENV_SLOW:-} && $* == 'GOOS GOARCH' ]]; then
      sleep "${FAKE_ENV_SLOW}"
    fi
    # A stop file written before the campaign takes its lock: at the
    # first go env, once.
    if [[ -n ${FAKE_ENV_STOP:-} && ! -e ${FAKE_ENV_STOP%/*}.once ]]; then
      : > "${FAKE_ENV_STOP}"
      : > "${FAKE_ENV_STOP%/*}.once"
    fi
    for v in "$@"; do
      case ${v} in
        GOOS) echo linux ;;
        GOARCH) echo amd64 ;;
        CGO_ENABLED) echo 0 ;;
        GOAMD64) echo v1 ;;
        *) echo ;;
      esac
    done
    exit 0
    ;;
  version)
    echo 'go version go1.99 fake/amd64'
    exit 0
    ;;
  test) shift ;;
  *)
    echo "fake go: $*" >&2
    exit 2
    ;;
esac
target='' fz=0 pkg='' run=''
while [[ $# -gt 0 ]]; do
  case $1 in
    -fuzz) target=${2#^} && target=${target%\$} && shift ;;
    -fuzztime) fz=${2%s} && shift ;;
    -run) run=$2 && shift ;;
    -parallel | -timeout | -tags) shift ;;
    ./*) pkg=${1#./} ;;
    *) ;;
  esac
  shift
done
echo "${TMP:-}|${TEMP:-}|${GOTMPDIR:-}" > "${FAKE_ENV_SEEN}"
if [[ -z ${target} && ${run} == */* ]]; then
  t=${run%%/*} && t=${t#^} && t=${t%\$}
  f=${run#*/} && f=${f#^} && f=${f%\$}
  echo "=== RUN   ${t}"
  if [[ -f ${pkg}/testdata/fuzz/${t}/${f} ]]; then
    echo "=== RUN   ${t}/${f}"
    if [[ -n ${FAKE_REPLAY_HANG:-} ]]; then
      echo "$$" > "${FAKE_REPLAY_HANG}"
      exec sleep 60
    fi
    if grep -q crash "${pkg}/testdata/fuzz/${t}/${f}"; then
      echo "--- FAIL: ${t} (0.00s)"
      echo "    --- FAIL: ${t}/${f} (0.00s)"
      echo 'panic: fake crash'
      echo FAIL
      exit 1
    fi
    echo "--- PASS: ${t} (0.00s)"
    echo "    --- PASS: ${t}/${f} (0.00s)"
  else
    echo "--- PASS: ${t} (0.00s)"
  fi
  echo PASS
  exit 0
fi
# report FILE LOST prints what go test -fuzz prints when the target fails
# on the input FILE: with LOST set, the message of a worker that died, with
# the exit status FAKE_LOST_STATUS (by default 0xffffffff, a worker
# terminated from outside on Windows; 2 is Go's own, a panic or a fatal
# error).
report() {
  echo "--- FAIL: ${target} (2.00s)"
  if [[ -n $2 ]]; then
    echo "    fuzzing process hung or terminated unexpectedly: exit status ${FAKE_LOST_STATUS:-0xffffffff}"
  else
    echo "    --- FAIL: ${target} (0.00s)"
    echo '        fake_test.go:9: panic: runtime error: index out of range [7] with length 7'
    echo '    '
  fi
  echo "    Failing input written to testdata/fuzz/${target}/$1"
  echo '    To re-run:'
  echo "    go test -run=${target}/$1"
  echo FAIL
  echo 'exit status 1'
  echo "FAIL	example.com/fake/${pkg}	2.0s"
}
echo "$$" > "${FAKE_PIDS}/$$"
stopped=false
trap 'stopped=true' INT
if [[ ${target} == FuzzCrash ]]; then
  sleep 2
  d=${pkg}/testdata/fuzz/${target}
  mkdir -p "${d}" && printf 'go test fuzz v1\n[]byte("%s")\n' "${FAKE_CRASH_DATA:-crash}" > "${d}/0123456789abcdef"
  report 0123456789abcdef "${FAKE_CRASH_LOST:-}"
  rm -f "${FAKE_PIDS}/$$"
  exit 1
fi
lost=false
if [[ ${target} == FuzzLost && ! -e ${FAKE_LOST_ONCE} ]]; then
  : > "${FAKE_LOST_ONCE}"
  lost=true
fi
i=0
while [[ ${i} -lt ${fz} && ${stopped} == false ]]; do
  sleep "${FAKE_TICK}"
  i=$((i + 1))
  if [[ ${lost} == true && ${i} -eq 2 ]]; then
    d=${pkg}/testdata/fuzz/${target}
    mkdir -p "${d}" && printf 'go test fuzz v1\n[]byte("%s")\n' "${FAKE_LOST_DATA:-lost}" > "${d}/fedcba9876543210"
  fi
  echo "fuzz: elapsed: ${i}s, execs: $((i * 1000)) (1000/sec), new interesting: 0 (total: 1)"
  if [[ ${lost} == true && ${i} -ge 2 && -n ${FAKE_LOST_END:-} && -e ${FAKE_LOST_GATE} ]]; then
    case ${FAKE_LOST_END} in
      lost) report fedcba9876543210 lost ;;
      quiet) echo 'signal: killed' && echo "FAIL	example.com/fake/${pkg}	2.0s" ;;
      *) report fedcba9876543210 '' ;;
    esac
    rm -f "${FAKE_PIDS}/$$"
    case ${FAKE_LOST_STOP:-} in
      '') ;;
      stopfile) : > "${FAKE_LOST_OUT}/STOP" ;;
      *) kill -"${FAKE_LOST_STOP}" "$(cat "${FAKE_LOST_OUT}/state/lock/pid")" ;;
    esac
    exit 1
  fi
done
echo PASS
echo "ok  	example.com/fake/${pkg}	${i}.0s"
rm -f "${FAKE_PIDS}/$$"
exit 0
EOF
chmod +x "${work}/bin/go" "${mod}/.github/fuzz/targets.sh"
export PATH=${work}/bin:${PATH}

# ---- Helpers.

# cmp_run NAME WANT ARGS... runs campaign.sh -C mod ARGS, its output in
# out/NAME, and checks its exit status: WANT, or one of the statuses WANT
# separates with "|".
mkdir -p "${work}/out" || exit 1
rc=0
cmp_run() {
  local name=$1 want=$2
  shift 2
  rc=0
  bash "${campaign}" -C "${mod}" "$@" > "${work}/out/${name}" 2>&1 < /dev/null || rc=$?
  if [[ ${rc} =~ ^(${want})$ ]]; then
    ok "${name}: exit ${rc}"
  else
    bad "${name}: exit ${rc}, want ${want}; output:"
    sed 's/^/      /' "${work}/out/${name}" | tail -n 15
  fi
}

# has NAME FILE ERE: a line of FILE matches ERE.
has() {
  if grep -Eq -- "$3" "$2" 2> /dev/null; then
    ok "$1"
  else
    bad "$1: no line of ${2#"${work}"/} matches $3"
  fi
}

# hasnt NAME FILE ERE: no line of FILE matches ERE.
hasnt() {
  if grep -Eq -- "$3" "$2" 2> /dev/null; then
    bad "$1: a line of ${2#"${work}"/} matches $3"
  else
    ok "$1"
  fi
}

# jobs NAME COUNT: the dry run NAME planned COUNT jobs.
jobs_planned() {
  has "$1: ${2} jobs" "${work}/out/$1" "^$2 jobs, "
}

# progress OUT: wait until a job of the campaign in OUT has fuzzed 3 s.
progress() {
  local n=0
  until grep -q 'elapsed: 3s' "$1"/logs/*.log 2> /dev/null; do
    n=$((n + 1))
    if [[ ${n} -gt 120 ]]; then
      bad "no job of ${1#"${work}"/} made progress in 60 s"
      return 1
    fi
    sleep 0.5
  done
}

# wait_file FILE NAME: wait until FILE (a replay's pid) has content.
wait_file() {
  local n=0
  until [[ -s $1 ]]; do
    n=$((n + 1))
    if [[ ${n} -gt 120 ]]; then
      bad "$2: no replay in 60 s"
      return 1
    fi
    sleep 0.5
  done
}

# wait_exit PID NAME SECONDS: wait up to SECONDS for the campaign PID, a
# child of this shell, to exit, and set rc to its exit status; kill it if
# it is still running then.
wait_exit() {
  local n=0
  while kill -0 "$1" 2> /dev/null; do
    n=$((n + 1))
    if [[ ${n} -gt $(($3 * 2)) ]]; then
      bad "$2: still running $3 s after the stop"
      kill -KILL "$1" 2> /dev/null
      break
    fi
    sleep 0.5
  done
  rc=0
  wait "$1" || rc=$?
}

# no_fakes NAME: no fake go is left running.
no_fakes() {
  local f n=0
  for f in "${FAKE_PIDS}"/*; do
    if [[ -f ${f} ]] && kill -0 "${f##*/}" 2> /dev/null; then
      n=$((n + 1))
    fi
  done
  if [[ ${n} -eq 0 ]]; then
    ok "$1: no go test left running"
  else
    bad "$1: ${n} fake go processes still run"
  fi
}

# ---- Plans. Bash 5 used to stop on an empty job list (exit 2).

cmp_run plan-default 0 -n -d 24h
jobs_planned plan-default 8
cmp_run plan-core 0 -n -d 2h -t core
jobs_planned plan-core 3
cmp_run plan-core-purego 0 -n -d 2h -t core -p 10
jobs_planned plan-core-purego 6
cmp_run plan-one-class 0 -n -d 2h -f '^c\.'
jobs_planned plan-one-class 2
cmp_run plan-purego 0 -n -d 21h -p 10
jobs_planned plan-purego 15
# The others' purego share under 5 s: core purego jobs, no other ones.
cmp_run plan-short-purego 0 -n -d 400 -c 90 -p 10 -j 3 -w 1
has 'plan-short-purego: core purego jobs' "${work}/out/plan-short-purego" '^a\.FuzzA1\.purego +core'
hasnt 'plan-short-purego: no other purego jobs' "${work}/out/plan-short-purego" 'other +purego'
has 'plan: the platform' "${work}/out/plan-default" ' for linux/amd64, '

# CRLF line ends (core.autocrlf): targets.sh still runs.
cp "${mod}/.github/fuzz/targets.sh" "${work}/targets.lf"
awk '{ printf "%s\r\n", $0 }' "${work}/targets.lf" > "${mod}/.github/fuzz/targets.sh"
cmp_run plan-crlf 0 -n -d 2h -t core
jobs_planned plan-crlf 3
cp "${work}/targets.lf" "${mod}/.github/fuzz/targets.sh"

# ---- Limits: the duration, the machine's time (-m), the -s chain.

cmp_run limit-25h 2 -n -d 25h
has 'limit-25h: names -m' "${work}/out/limit-25h" 'give -m'
cmp_run limit-86401 2 -n -d 86401
cmp_run limit-24h 0 -n -d 24h
cmp_run limit-m48h 0 -n -d 25h -m 48h
cmp_run limit-m48h-49h 2 -n -d 49h -m 48h
cmp_run limit-m-bad 2 -n -d 1h -m 1x

seed=${work}/seed
mkdir -p "${seed}/gocache/fuzz" || exit 1
printf 'duration=75600\nprior=0\n' > "${seed}/campaign.conf"
cmp_run chain-4h 2 -n -d 4h -s "${seed}"
has 'chain-4h: names the most left' "${work}/out/chain-4h" 'at most 10800 s'
cmp_run chain-3h 0 -n -d 3h -s "${seed}"
# The machine's time of the campaign continued holds for the chain.
printf 'duration=75600\nprior=0\nmachine=172800\n' > "${seed}/campaign.conf"
cmp_run chain-machine 0 -n -d 24h -s "${seed}"
cmp_run chain-machine-over 2 -n -d 28h -s "${seed}"

cmp_run inside-checkout 2 -d 60 -o "${mod}/out"
if [[ -e ${mod}/out ]]; then
  bad 'inside-checkout: the directory was made'
else
  ok 'inside-checkout: nothing made'
fi

if [[ ${quick} == true ]]; then
  printf '%d passed, %d failed\n' "${passed}" "${failed}"
  [[ ${failed} -eq 0 ]]
  exit
fi

# ---- Campaigns with the fake go: two targets on two slots, a job each.

o1=${work}/c1
cmp_run run-pass 0 -d 60 -t core -f '^a\.' -j 2 -w 1 -o "${o1}"
has 'run-pass: PASSED' "${o1}/summary.md" 'Result: \*\*PASSED'
has 'run-pass: not a git checkout' "${o1}/summary.md" '^- Commit: unknown \(unknown\), not a git checkout$'
has 'run-pass: the system' "${o1}/summary.md" '^- System: .*bash '
has 'run-pass: both jobs ok' "${o1}/summary.tsv" '^a\.FuzzA2	core	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	1	ok	0	0$'
no_fakes run-pass
if [[ -e ${mod}/a/testdata ]]; then
  bad 'run-pass: the checkout got testdata'
else
  ok 'run-pass: the checkout is unchanged'
fi
cmp_run resume-other-d 2 -d 50 -o "${o1}"
cmp_run resume-done 0 -o "${o1}"

# SIGTERM, then the resume: the stopped jobs run for the rest of their
# time and pass.
o2=${work}/c2
rc=0
# Job control on: a background job of a shell without it ignores
# SIGINT, and so would the fake go, which bash cannot then trap.
set -m
bash "${campaign}" -C "${mod}" -d 60 -t core -f '^a\.' -j 2 -w 1 -o "${o2}" > "${work}/out/run-term" 2>&1 < /dev/null &
pid=$!
set +m
progress "${o2}"
kill -TERM "${pid}"
wait "${pid}" || rc=$?
if [[ ${rc} -eq 143 ]]; then
  ok "run-term: exit ${rc}"
else
  bad "run-term: exit ${rc}, want 143"
  sed 's/^/      /' "${work}/out/run-term" | tail -n 15
fi
has 'run-term: jobs stopped' "${o2}/summary.tsv" '	stopped	0	0$'
has 'run-term: INCOMPLETE' "${o2}/summary.md" 'Result: \*\*INCOMPLETE'
no_fakes run-term
cmp_run run-resume 0 -o "${o2}"
has 'run-resume: PASSED' "${o2}/summary.md" 'Result: \*\*PASSED'
has 'run-resume: second runs' "${o2}/summary.tsv" '^a\.FuzzA1	core	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	2	ok	0	0$'
no_fakes run-resume

# The stop file stops the campaign as SIGTERM does, and goes away.
o3=${work}/c3
rc=0
# Job control on: a background job of a shell without it ignores
# SIGINT, and so would the fake go, which bash cannot then trap.
set -m
bash "${campaign}" -C "${mod}" -d 60 -t core -f '^a\.FuzzA1$' -j 1 -w 1 -o "${o3}" > "${work}/out/run-stopfile" 2>&1 < /dev/null &
pid=$!
set +m
progress "${o3}"
touch "${o3}/STOP"
wait "${pid}" || rc=$?
if [[ ${rc} -eq 143 ]]; then
  ok "run-stopfile: exit ${rc}"
else
  bad "run-stopfile: exit ${rc}, want 143"
  sed 's/^/      /' "${work}/out/run-stopfile" | tail -n 15
fi
has 'run-stopfile: logged' "${o3}/campaign.log" 'stop file'
if [[ -e ${o3}/STOP ]]; then
  bad 'run-stopfile: STOP is still there'
else
  ok 'run-stopfile: STOP removed'
fi
no_fakes run-stopfile

# A crash: the failing input moves to crashers/, the checkout stays clean.
o4=${work}/c4
cmp_run run-crash 1 -d 30 -t all -f '^e\.' -j 1 -w 1 -o "${o4}"
has 'run-crash: FAILED' "${o4}/summary.md" 'Result: \*\*FAILED'
if [[ -f ${o4}/crashers/e/testdata/fuzz/FuzzCrash/0123456789abcdef ]]; then
  ok 'run-crash: the input is in crashers/'
else
  bad 'run-crash: no input in crashers/e/testdata/fuzz/FuzzCrash'
fi
if [[ -e ${mod}/e/testdata ]]; then
  bad 'run-crash: the checkout keeps e/testdata'
else
  ok 'run-crash: the checkout is unchanged'
fi
has 'run-crash: replayed' "${o4}/campaign.log" 'input 0123456789abcdef fails again when replayed'
no_fakes run-crash

# A run that fails on its own counts even when its input passes on replay.
o5=${work}/c5
export FAKE_CRASH_DATA=flaky
cmp_run run-crash-flaky 1 -d 30 -t all -f '^e\.' -j 1 -w 1 -o "${o5}"
unset FAKE_CRASH_DATA
has 'run-crash-flaky: FAILED' "${o5}/summary.md" 'Result: \*\*FAILED'
has 'run-crash-flaky: noted' "${o5}/campaign.log" 'passes when replayed, but the run failed on it on its own'
if [[ -f ${o5}/crashers/e/testdata/fuzz/FuzzCrash/0123456789abcdef ]]; then
  ok 'run-crash-flaky: the input is in crashers/'
else
  bad 'run-crash-flaky: no input in crashers/e/testdata/fuzz/FuzzCrash'
fi
no_fakes run-crash-flaky

# lost OUT NAME: runs a campaign of FuzzLost in OUT, waits until its job has
# written its input, then kills the script and the job at once, as a
# restart of the machine does: nothing is recorded, the job stays
# "running" and its input in the checkout.
lost() {
  local out=$1 name=$2 pid jpid
  rm -f "${FAKE_LOST_ONCE}"
  set -m
  # 120 s: the resumed job must still get 90% of its plan after the setup
  # of two sessions, slow in Git Bash.
  bash "${campaign}" -C "${mod}" -d 120 -t all -f '^f\.' -j 1 -w 1 -o "${out}" > "${work}/out/${name}" 2>&1 < /dev/null &
  pid=$!
  set +m
  progress "${out}" || return
  read -r _ _ _ _ _ _ jpid _ < "${out}/state/jobs/f.FuzzLost"
  kill -KILL "${pid}"
  wait "${pid}" 2> /dev/null
  kill -KILL -- "-${jpid}" 2> /dev/null || kill -KILL "${jpid}" 2> /dev/null
  rm -f "${FAKE_PIDS}/${jpid}"
  has "${name}: left running" "${out}/state/jobs/f.FuzzLost" '^running '
  if [[ -f ${mod}/f/testdata/fuzz/FuzzLost/fedcba9876543210 ]]; then
    ok "${name}: the input is in the checkout"
  else
    bad "${name}: no input in f/testdata/fuzz/FuzzLost"
  fi
}

# orphan OUT NAME: as lost, but kills the script only. The job goes on and
# then fails on its own, as FAKE_LOST_END says, with no session to see it.
orphan() {
  local out=$1 name=$2 pid jpid n=0
  rm -f "${FAKE_LOST_ONCE}" "${FAKE_LOST_GATE}"
  set -m
  bash "${campaign}" -C "${mod}" -d 120 -t all -f '^f\.' -j 1 -w 1 -o "${out}" > "${work}/out/${name}" 2>&1 < /dev/null &
  pid=$!
  set +m
  progress "${out}" || return
  read -r _ _ _ _ _ _ jpid _ < "${out}/state/jobs/f.FuzzLost"
  kill -KILL "${pid}"
  wait "${pid}" 2> /dev/null
  : > "${FAKE_LOST_GATE}"
  while kill -0 "${jpid}" 2> /dev/null; do
    n=$((n + 1))
    if [[ ${n} -gt 120 ]]; then
      bad "${name}: the job did not end in 60 s"
      kill -KILL -- "-${jpid}" 2> /dev/null || kill -KILL "${jpid}" 2> /dev/null
      break
    fi
    sleep 0.5
  done
  rm -f "${FAKE_LOST_GATE}" "${FAKE_PIDS}/${jpid}"
  has "${name}: the run reported its input" "${out}/logs/f.FuzzLost.1.log" 'Failing input written to testdata/fuzz/FuzzLost/fedcba9876543210'
  has "${name}: left running" "${out}/state/jobs/f.FuzzLost" '^running '
}

# orphan_failed OUT NAME: the session that resumes the campaign orphan
# left in OUT counts the input as a failure, though it passes when
# replayed, as the run's log shows the target failing on it.
orphan_failed() {
  local out=$1 name=$2
  cmp_run "${name}" 1 -o "${out}"
  has "${name}: counted" "${out}/campaign.log" 'input fedcba9876543210 passes when replayed, and the run did not end on its own \(recovered\), but its log shows the target failing on it'
  has "${name}: FAILED" "${out}/summary.md" 'Result: \*\*FAILED'
  has "${name}: one run, no suspect" "${out}/summary.tsv" '^f\.FuzzLost	other	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	1	crash	1	0$'
  if [[ -f ${out}/crashers/f/testdata/fuzz/FuzzLost/fedcba9876543210 ]]; then
    ok "${name}: the input is in crashers/"
  else
    bad "${name}: no input in crashers/f/testdata/fuzz/FuzzLost"
  fi
  no_fakes "${name}"
}

# The input passes when replayed: a suspect, and the job resumes.
o6=${work}/c6
lost "${o6}" run-lost
cmp_run run-lost-resume 0 -o "${o6}"
has 'run-lost-resume: lock taken over' "${o6}/campaign.log" 'taking over the lock'
has 'run-lost-resume: a suspect' "${o6}/campaign.log" 'input fedcba9876543210 passes when replayed, and the run did not end on its own \(recovered\)'
has 'run-lost-resume: PASSED' "${o6}/summary.md" 'Result: \*\*PASSED'
has 'run-lost-resume: listed' "${o6}/summary.md" '^1 inputs from an interrupted run did not reproduce'
has 'run-lost-resume: counted' "${o6}/summary.tsv" '^f\.FuzzLost	other	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	2	ok	0	1$'
has 'run-lost-resume: replay log' "${o6}/logs/f.FuzzLost.1.replay.log" '--- PASS: FuzzLost/fedcba9876543210 '
if [[ -f ${o6}/suspect/f/testdata/fuzz/FuzzLost/fedcba9876543210 ]]; then
  ok 'run-lost-resume: the input is in suspect/'
else
  bad 'run-lost-resume: no input in suspect/f/testdata/fuzz/FuzzLost'
fi
files=$(find "${o6}/crashers" -type f) || files=error
if [[ -n ${files} ]]; then
  bad 'run-lost-resume: crashers/ has files'
else
  ok 'run-lost-resume: crashers/ is empty'
fi
if [[ -e ${mod}/f/testdata ]]; then
  bad 'run-lost-resume: the checkout keeps f/testdata'
else
  ok 'run-lost-resume: the checkout is unchanged'
fi
no_fakes run-lost-resume

# The input fails when replayed: a failure, as before.
o7=${work}/c7
export FAKE_LOST_DATA=crash
lost "${o7}" run-lost-crash
unset FAKE_LOST_DATA
cmp_run run-lost-crash-resume 1 -o "${o7}"
has 'run-lost-crash-resume: FAILED' "${o7}/summary.md" 'Result: \*\*FAILED'
has 'run-lost-crash-resume: replayed' "${o7}/campaign.log" 'input fedcba9876543210 fails again when replayed'
if [[ -f ${o7}/crashers/f/testdata/fuzz/FuzzLost/fedcba9876543210 ]]; then
  ok 'run-lost-crash-resume: the input is in crashers/'
else
  bad 'run-lost-crash-resume: no input in crashers/f/testdata/fuzz/FuzzLost'
fi
if [[ -e ${mod}/f/testdata ]]; then
  bad 'run-lost-crash-resume: the checkout keeps f/testdata'
else
  ok 'run-lost-crash-resume: the checkout is unchanged'
fi
no_fakes run-lost-crash-resume

# A replay that a stop or shutdown ends has no result: the session leaves
# the run to the next one, which counts it as a run that failed on its own.
o8=${work}/c8
export FAKE_CRASH_DATA=flaky FAKE_REPLAY_HANG=${work}/replay-pid
set -m
bash "${campaign}" -C "${mod}" -d 30 -t all -f '^e\.FuzzCrash$' -j 1 -w 1 -o "${o8}" > "${work}/out/run-replay-stop" 2>&1 < /dev/null &
pid=$!
set +m
wait_file "${FAKE_REPLAY_HANG}" run-replay-stop
kill -TERM "${pid}"
rpid=$(cat "${FAKE_REPLAY_HANG}" 2> /dev/null) && kill -KILL "${rpid}" 2> /dev/null
rc=0
wait "${pid}" || rc=$?
unset FAKE_REPLAY_HANG
if [[ ${rc} -eq 143 ]]; then
  ok "run-replay-stop: exit ${rc}"
else
  bad "run-replay-stop: exit ${rc}, want 143"
  sed 's/^/      /' "${work}/out/run-replay-stop" | tail -n 15
fi
has 'run-replay-stop: left' "${o8}/campaign.log" 'the replay of input 0123456789abcdef ended without a result while the session stops'
has 'run-replay-stop: still running' "${o8}/state/jobs/e.FuzzCrash" '^running '
cmp_run run-replay-stop-resume 1 -o "${o8}"
unset FAKE_CRASH_DATA
has 'run-replay-stop-resume: seen' "${o8}/campaign.log" 'run 1 ended on its own \(exit 1\) before an earlier session replayed its inputs'
has 'run-replay-stop-resume: counted' "${o8}/campaign.log" 'passes when replayed, but the run failed on it on its own'
has 'run-replay-stop-resume: FAILED' "${o8}/summary.md" 'Result: \*\*FAILED'
if [[ -f ${o8}/crashers/e/testdata/fuzz/FuzzCrash/0123456789abcdef ]]; then
  ok 'run-replay-stop-resume: the input is in crashers/'
else
  bad 'run-replay-stop-resume: no input in crashers/e/testdata/fuzz/FuzzCrash'
fi
if [[ -e ${mod}/e/testdata ]]; then
  bad 'run-replay-stop-resume: the checkout keeps e/testdata'
else
  ok 'run-replay-stop-resume: the checkout is unchanged'
fi
no_fakes run-replay-stop-resume

# The session sees a run fail on its own and dies while it replays the
# input, without a signal (SIGKILL, a power loss): the next session counts
# the run as one that failed on its own, even though its log, that of a
# worker that died, would allow a suspect.
o11=${work}/c11
export FAKE_CRASH_DATA=flaky FAKE_CRASH_LOST=1 FAKE_REPLAY_HANG=${work}/replay-pid-kill
set -m
bash "${campaign}" -C "${mod}" -d 30 -t all -f '^e\.FuzzCrash$' -j 1 -w 1 -o "${o11}" > "${work}/out/run-replay-kill" 2>&1 < /dev/null &
pid=$!
set +m
wait_file "${FAKE_REPLAY_HANG}" run-replay-kill
kill -KILL "${pid}"
wait "${pid}" 2> /dev/null
rpid=$(cat "${FAKE_REPLAY_HANG}" 2> /dev/null) && kill -KILL "${rpid}" 2> /dev/null
unset FAKE_REPLAY_HANG
has 'run-replay-kill: the end written down' "${o11}/state/jobs/e.FuzzCrash.ended" '^1 [0-9]+$'
cmp_run run-replay-kill-resume 1 -o "${o11}"
unset FAKE_CRASH_DATA FAKE_CRASH_LOST
has 'run-replay-kill-resume: seen' "${o11}/campaign.log" 'run 1 ended on its own \(exit 1\) before an earlier session replayed its inputs'
has 'run-replay-kill-resume: counted' "${o11}/campaign.log" 'passes when replayed, but the run failed on it on its own'
has 'run-replay-kill-resume: one run, no suspect' "${o11}/summary.tsv" '^e\.FuzzCrash	other	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	1	crash	1	0$'
if [[ -f ${o11}/crashers/e/testdata/fuzz/FuzzCrash/0123456789abcdef ]]; then
  ok 'run-replay-kill-resume: the input is in crashers/'
else
  bad 'run-replay-kill-resume: no input in crashers/e/testdata/fuzz/FuzzCrash'
fi
no_fakes run-replay-kill-resume

# A run that fails on its own after the script is gone: no session saw it
# end, but its log shows the target failing on the input, which counts
# though it passes when replayed.
o12=${work}/c12
export FAKE_LOST_END=panic
orphan "${o12}" run-orphan-crash
unset FAKE_LOST_END
orphan_failed "${o12}" run-orphan-crash-resume

# The same, but the log shows only the worker that died, with the exit
# status of one terminated from outside (0xffffffff). On Windows, where a
# restart can end the workers before their coordinator, that is a suspect.
# On Linux and macOS the fuzzer records no input for a worker that a
# signal from outside ends, so the message there is a failure.
o13=${work}/c13
export FAKE_LOST_END=lost
orphan "${o13}" run-orphan-lost
unset FAKE_LOST_END
if [[ ${windows} == true ]]; then
  cmp_run run-orphan-lost-resume 0 -o "${o13}"
  has 'run-orphan-lost-resume: a suspect' "${o13}/campaign.log" 'input fedcba9876543210 passes when replayed, and the run did not end on its own \(recovered\): a suspect'
  has 'run-orphan-lost-resume: PASSED' "${o13}/summary.md" 'Result: \*\*PASSED'
  has 'run-orphan-lost-resume: counted' "${o13}/summary.tsv" '^f\.FuzzLost	other	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	2	ok	0	1$'
  if [[ -f ${o13}/suspect/f/testdata/fuzz/FuzzLost/fedcba9876543210 ]]; then
    ok 'run-orphan-lost-resume: the input is in suspect/'
  else
    bad 'run-orphan-lost-resume: no input in suspect/f/testdata/fuzz/FuzzLost'
  fi
  no_fakes run-orphan-lost-resume
else
  orphan_failed "${o13}" run-orphan-lost-resume
fi

# A worker that died with exit status 2, Go's own for a panic, a fatal
# error (a stack overflow, out of memory) or a hang: a failure on every
# system.
o16=${work}/c16
export FAKE_LOST_END=lost FAKE_LOST_STATUS=2
orphan "${o16}" run-orphan-fatal
unset FAKE_LOST_END FAKE_LOST_STATUS
orphan_failed "${o16}" run-orphan-fatal-resume

# A job fails on its own just as the campaign is told to stop: the stop
# file in the same tick, or a SIGINT, which reaches the script only (the
# jobs have process groups of their own; on Windows a Ctrl-C in the
# console reaches them, so there a SIGINT counts as their stop). The run
# failed on its own: the session writes that down and leaves the input to
# the next one, which counts it, though it passes when replayed and the
# log shows no failure of the target. A shell that runs in the background
# of one without job control ignores SIGINT, and so does every program it
# starts: the campaign cannot trap it then, and the SIGINT case is left
# out.
hows=stopfile
if [[ ${windows} == false ]]; then
  if bash -c 'trap "exit 0" INT; kill -INT $$; sleep 1; exit 1' 2> /dev/null; then
    hows='stopfile INT'
  else
    printf 'skip  run-own-stop-INT: SIGINT is ignored here\n'
  fi
fi
for how in ${hows}; do
  name=run-own-stop-${how}
  out=${work}/c-own-${how}
  sig=TERM want=143
  if [[ ${how} == INT ]]; then
    sig=INT want=130
  fi
  rm -f "${FAKE_LOST_ONCE}"
  : > "${FAKE_LOST_GATE}"
  export FAKE_LOST_END=quiet FAKE_LOST_STOP=${how} FAKE_LOST_OUT=${out}
  set -m
  bash "${campaign}" -C "${mod}" -d 120 -t all -f '^f\.' -j 1 -w 1 -o "${out}" > "${work}/out/${name}" 2>&1 < /dev/null &
  pid=$!
  set +m
  wait_exit "${pid}" "${name}" 60
  unset FAKE_LOST_END FAKE_LOST_STOP FAKE_LOST_OUT
  rm -f "${FAKE_LOST_GATE}"
  if [[ ${rc} -eq ${want} ]]; then
    ok "${name}: exit ${rc}"
  else
    bad "${name}: exit ${rc}, want ${want}"
    sed 's/^/      /' "${work}/out/${name}" | tail -n 15
  fi
  has "${name}: left" "${out}/campaign.log" "f\.FuzzLost: the session stops \(SIG${sig}\) before input fedcba9876543210 is replayed"
  has "${name}: the end written down" "${out}/state/jobs/f.FuzzLost.ended" '^1 [0-9]+$'
  cmp_run "${name}-resume" 1 -o "${out}"
  has "${name}-resume: seen" "${out}/campaign.log" 'run 1 ended on its own \(exit 1\) before an earlier session replayed its inputs'
  has "${name}-resume: counted" "${out}/campaign.log" 'input fedcba9876543210 passes when replayed, but the run failed on it on its own'
  has "${name}-resume: FAILED" "${out}/summary.md" 'Result: \*\*FAILED'
  has "${name}-resume: one run, no suspect" "${out}/summary.tsv" '^f\.FuzzLost	other	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	1	crash	1	0$'
  no_fakes "${name}-resume"
done

# A stop while the session replays the input of a run that an earlier one
# left, here a replay that hangs: SIGTERM, then the stop file. The session
# ends the replay and stops at once, leaves nothing running and frees the
# lock; the next session replays the input again. Four sessions of one
# campaign run before the job resumes, and on a slow machine (Git Bash,
# here a fake one with 3 s more per session) they leave it less than 90%
# of its plan: the job may end short, which is right and not what this
# case checks.
o14=${work}/c14
export FAKE_ENV_SLOW=3
lost "${o14}" run-recover
export FAKE_REPLAY_HANG=${work}/replay-pid-recover
for how in term stopfile; do
  name=run-recover-${how}
  rm -f "${FAKE_REPLAY_HANG}"
  set -m
  bash "${campaign}" -C "${mod}" -o "${o14}" > "${work}/out/${name}" 2>&1 < /dev/null &
  pid=$!
  set +m
  wait_file "${FAKE_REPLAY_HANG}" "${name}"
  if [[ ${how} == term ]]; then
    kill -TERM "${pid}"
  else
    touch "${o14}/STOP"
  fi
  wait_exit "${pid}" "${name}" 30
  if [[ ${rc} -eq 143 ]]; then
    ok "${name}: exit ${rc}"
  else
    bad "${name}: exit ${rc}, want 143"
    sed 's/^/      /' "${work}/out/${name}" | tail -n 15
  fi
  rpid=$(cat "${FAKE_REPLAY_HANG}" 2> /dev/null)
  if [[ -n ${rpid} ]] && kill -0 "${rpid}" 2> /dev/null; then
    bad "${name}: the replay still runs"
    kill -KILL "${rpid}" 2> /dev/null
  else
    ok "${name}: the replay ended"
  fi
  if [[ -e ${o14}/state/lock ]]; then
    bad "${name}: the lock is left"
  else
    ok "${name}: the lock is freed"
  fi
  has "${name}: left" "${work}/out/${name}" 'the replay of input fedcba9876543210 ended without a result while the session stops \(SIGTERM\)'
  has "${name}: stopped" "${work}/out/${name}" 'stopped by SIGTERM; run the same command again'
  has "${name}: still running" "${o14}/state/jobs/f.FuzzLost" '^running '
done
unset FAKE_REPLAY_HANG
has 'run-recover-stopfile: seen' "${work}/out/run-recover-stopfile" 'found the stop file'
cmp_run run-recover-resume '0|3' -o "${o14}"
unset FAKE_ENV_SLOW
has 'run-recover-resume: a suspect' "${work}/out/run-recover-resume" 'input fedcba9876543210 passes when replayed, and the run did not end on its own \(recovered\): a suspect'
has 'run-recover-resume: PASSED or INCOMPLETE' "${o14}/summary.md" 'Result: \*\*(PASSED|INCOMPLETE)'
has 'run-recover-resume: counted' "${o14}/summary.tsv" '^f\.FuzzLost	other	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	2	(ok|short)	0	1$'
no_fakes run-recover-resume

# A stop while the jobs fuzz, after one wrote an input: the session stops
# the job and starts no replay. The job stays "running" and its input in
# the checkout, and the next session replays it.
o15=${work}/c15
rm -f "${FAKE_LOST_ONCE}"
set -m
bash "${campaign}" -C "${mod}" -d 120 -t all -f '^f\.' -j 1 -w 1 -o "${o15}" > "${work}/out/run-stop-input" 2>&1 < /dev/null &
pid=$!
set +m
progress "${o15}"
kill -TERM "${pid}"
wait_exit "${pid}" run-stop-input 60
if [[ ${rc} -eq 143 ]]; then
  ok "run-stop-input: exit ${rc}"
else
  bad "run-stop-input: exit ${rc}, want 143"
  sed 's/^/      /' "${work}/out/run-stop-input" | tail -n 15
fi
has 'run-stop-input: left' "${o15}/campaign.log" 'f\.FuzzLost: the session stops \(SIGTERM\) before input fedcba9876543210 is replayed'
if [[ -e ${o15}/logs/f.FuzzLost.1.replay.log ]]; then
  bad 'run-stop-input: the input was replayed'
else
  ok 'run-stop-input: no replay'
fi
has 'run-stop-input: still running' "${o15}/state/jobs/f.FuzzLost" '^running '
if [[ -f ${mod}/f/testdata/fuzz/FuzzLost/fedcba9876543210 ]]; then
  ok 'run-stop-input: the input is in the checkout'
else
  bad 'run-stop-input: no input in f/testdata/fuzz/FuzzLost'
fi
cmp_run run-stop-input-resume 0 -o "${o15}"
has 'run-stop-input-resume: a suspect' "${o15}/campaign.log" 'input fedcba9876543210 passes when replayed, and the run did not end on its own \(recovered\): a suspect'
has 'run-stop-input-resume: PASSED' "${o15}/summary.md" 'Result: \*\*PASSED'
has 'run-stop-input-resume: counted' "${o15}/summary.tsv" '^f\.FuzzLost	other	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	2	ok	0	1$'
no_fakes run-stop-input-resume

# A stop file written during the setup stops the session; one there before
# a session starts is old and goes. The temporary files that stopped jobs
# leave in state/tmp go at the start of a session.
o9=${work}/c9
export FAKE_SETUP_STOP=${o9}/STOP
cmp_run run-setup-stop 143 -d 120 -t core -f '^a\.FuzzA1$' -j 1 -w 1 -o "${o9}"
unset FAKE_SETUP_STOP
has 'run-setup-stop: seen' "${o9}/campaign.log" 'found the stop file .*: stopping as on SIGTERM'
hasnt 'run-setup-stop: not taken for an old one' "${o9}/campaign.log" 'removed the stop file'
hasnt 'run-setup-stop: no job started' "${o9}/campaign.log" ': started, '
if [[ -e ${o9}/STOP ]]; then
  bad 'run-setup-stop: STOP is still there'
else
  ok 'run-setup-stop: STOP removed'
fi
# Before the lock is taken (go env runs first) as well.
o10=${work}/c10
mkdir -p "${o10}" || exit 1
export FAKE_ENV_STOP=${o10}/STOP
cmp_run run-early-stop 143 -d 60 -t core -f '^a\.FuzzA1$' -j 1 -w 1 -o "${o10}"
unset FAKE_ENV_STOP
has 'run-early-stop: seen' "${o10}/campaign.log" 'found the stop file .*: stopping as on SIGTERM'
hasnt 'run-early-stop: not taken for an old one' "${o10}/campaign.log" 'removed the stop file'
hasnt 'run-early-stop: no job started' "${o10}/campaign.log" ': started, '
no_fakes run-early-stop
touch "${o9}/STOP"
mkdir -p "${o9}/state/tmp/go-build123" || exit 1
: > "${o9}/state/tmp/fuzz-123"
: > "${o9}/state/tmp/go-build123/a.test"
cmp_run run-stale-stop 0 -o "${o9}"
has 'run-stale-stop: removed' "${o9}/campaign.log" 'removed the stop file .* of an earlier session'
has 'run-stale-stop: PASSED' "${o9}/summary.md" 'Result: \*\*PASSED'
has 'run-stale-stop: tmp cleaned' "${o9}/campaign.log" 'removed 2 temporary files of stopped jobs'
if [[ -e ${o9}/state/tmp/fuzz-123 || -e ${o9}/state/tmp/go-build123 ]]; then
  bad 'run-stale-stop: state/tmp keeps files'
else
  ok 'run-stale-stop: state/tmp is empty'
fi
if [[ ${windows} == true ]]; then
  # go's temporary files are in state/tmp, not in the user's.
  w=$(cygpath -w "${o9}/state/tmp")
  seen=$(cat "${FAKE_ENV_SEEN}")
  if [[ ${seen} == "${w}|${w}|${w}" ]]; then
    ok 'run-stale-stop: TMP, TEMP and GOTMPDIR in state/tmp'
  else
    bad "run-stale-stop: TMP|TEMP|GOTMPDIR is ${seen}, want ${w}|${w}|${w}"
  fi
fi
no_fakes run-stale-stop

printf '%d passed, %d failed\n' "${passed}" "${failed}"
[[ ${failed} -eq 0 ]]
