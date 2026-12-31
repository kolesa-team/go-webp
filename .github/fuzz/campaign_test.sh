#!/usr/bin/env bash
# campaign_test.sh tests campaign.sh with a fake go command and a fake
# targets.sh, so it fuzzes nothing and loads no core: plans in which a
# class of jobs stays empty, the limits of the duration and of the
# machine's time, CRLF line ends, and (without -q) short campaigns that
# pass, stop on a signal or on the stop file (also one written during the
# setup) and resume, find a crash, or run on a tree that is not a git
# checkout. It runs where campaign.sh runs: bash 3.2 (macOS) and later,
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
for p in a b c d e; do
  mkdir -p "${mod}/${p}"
done

# "<package> <Target> <class> <1 if it builds with -tags purego>": three
# core targets, three others, of which one has no purego build (as the
# !purego kernel fuzzers), and one that crashes.
export FAKE_TARGETS=${work}/targets.txt
cat > "${FAKE_TARGETS}" << 'EOF'
a FuzzA1 core 1
a FuzzA2 core 1
b FuzzB1 core 1
c FuzzC1 other 1
c FuzzC2 other 1
d FuzzD1 other 0
e FuzzCrash other 1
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
# seconds. FuzzCrash writes a failing input after 2 s and fails.
export FAKE_TICK=0.2
export FAKE_PIDS=${work}/pids
export FAKE_ENV_SEEN=${work}/env-seen
cat > "${work}/bin/go" << 'EOF'
#!/usr/bin/env bash
case $1 in
  env)
    shift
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
target='' fz=0 pkg=''
while [[ $# -gt 0 ]]; do
  case $1 in
    -fuzz) target=${2#^} && target=${target%\$} && shift ;;
    -fuzztime) fz=${2%s} && shift ;;
    -run | -parallel | -timeout | -tags) shift ;;
    ./*) pkg=${1#./} ;;
    *) ;;
  esac
  shift
done
echo "${TMP:-}|${TEMP:-}|${GOTMPDIR:-}" > "${FAKE_ENV_SEEN}"
echo "$$" > "${FAKE_PIDS}/$$"
stopped=false
trap 'stopped=true' INT
if [[ ${target} == FuzzCrash ]]; then
  sleep 2
  d=${pkg}/testdata/fuzz/${target}
  mkdir -p "${d}" && printf 'go test fuzz v1\n[]byte("x")\n' > "${d}/0123456789abcdef"
  echo "--- FAIL: ${target} (2.00s)"
  echo "    Failing input written to testdata/fuzz/${target}/0123456789abcdef"
  echo FAIL
  rm -f "${FAKE_PIDS}/$$"
  exit 1
fi
i=0
while [[ ${i} -lt ${fz} && ${stopped} == false ]]; do
  sleep "${FAKE_TICK}"
  i=$((i + 1))
  echo "fuzz: elapsed: ${i}s, execs: $((i * 1000)) (1000/sec), new interesting: 0 (total: 1)"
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
# out/NAME, and checks its exit status.
mkdir -p "${work}/out" || exit 1
rc=0
cmp_run() {
  local name=$1 want=$2
  shift 2
  rc=0
  bash "${campaign}" -C "${mod}" "$@" > "${work}/out/${name}" 2>&1 < /dev/null || rc=$?
  if [[ ${rc} -eq ${want} ]]; then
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
jobs_planned plan-default 7
cmp_run plan-core 0 -n -d 2h -t core
jobs_planned plan-core 3
cmp_run plan-core-purego 0 -n -d 2h -t core -p 10
jobs_planned plan-core-purego 6
cmp_run plan-one-class 0 -n -d 2h -f '^c\.'
jobs_planned plan-one-class 2
cmp_run plan-purego 0 -n -d 21h -p 10
jobs_planned plan-purego 13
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
has 'run-pass: both jobs ok' "${o1}/summary.tsv" '^a\.FuzzA2	core	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	1	ok	0$'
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
has 'run-term: jobs stopped' "${o2}/summary.tsv" '	stopped	0$'
has 'run-term: INCOMPLETE' "${o2}/summary.md" 'Result: \*\*INCOMPLETE'
no_fakes run-term
cmp_run run-resume 0 -o "${o2}"
has 'run-resume: PASSED' "${o2}/summary.md" 'Result: \*\*PASSED'
has 'run-resume: second runs' "${o2}/summary.tsv" '^a\.FuzzA1	core	-	[0-9]+	[0-9]+	[0-9]+	[0-9]+	2	ok	0$'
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
no_fakes run-crash

# A stop file written during the setup stops the session; one there before
# a session starts is old and goes. The temporary files that stopped jobs
# leave in state/tmp go at the start of a session.
o9=${work}/c9
export FAKE_SETUP_STOP=${o9}/STOP
cmp_run run-setup-stop 143 -d 60 -t core -f '^a\.FuzzA1$' -j 1 -w 1 -o "${o9}"
unset FAKE_SETUP_STOP
has 'run-setup-stop: seen' "${o9}/campaign.log" 'found the stop file .*: stopping as on SIGTERM'
hasnt 'run-setup-stop: not taken for an old one' "${o9}/campaign.log" 'removed the stop file'
hasnt 'run-setup-stop: no job started' "${o9}/campaign.log" ': started, '
if [[ -e ${o9}/STOP ]]; then
  bad 'run-setup-stop: STOP is still there'
else
  ok 'run-setup-stop: STOP removed'
fi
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
case $(uname -s) in
  MINGW* | MSYS* | CYGWIN*)
    # go's temporary files are in state/tmp, not in the user's.
    w=$(cygpath -w "${o9}/state/tmp")
    seen=$(cat "${FAKE_ENV_SEEN}")
    if [[ ${seen} == "${w}|${w}|${w}" ]]; then
      ok 'run-stale-stop: TMP, TEMP and GOTMPDIR in state/tmp'
    else
      bad "run-stale-stop: TMP|TEMP|GOTMPDIR is ${seen}, want ${w}|${w}|${w}"
    fi
    ;;
  *) ;;
esac
no_fakes run-stale-stop

printf '%d passed, %d failed\n' "${passed}" "${failed}"
[[ ${failed} -eq 0 ]]
