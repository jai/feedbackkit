#!/usr/bin/env bash
# Runs the Demo native UI test suite with at most two attempts per test.
# Xcode's -retry-tests-on-failure can skip Iteration 2 when the test runner exits
# after a failed test; this wrapper parses the primary xcresult, runs one targeted
# test-without-building pass (-only-testing:) for any failed test that only got
# one attempt, and reports every retried pass as "FLAKY: <test> passed on retry".
# A runner failure (xcresult's "System Failures" suite, e.g. the runner crashing
# while bootstrapping) names no test, so -only-testing: would select nothing:
# the wrapper then reruns the whole plan once and needs every test in it to pass.
set -euo pipefail

if [ "$#" -ne 5 ]; then
  echo "usage: $0 <platform> <scheme> <test-plan> <destination> <jobs>" >&2
  exit 2
fi

platform="$1"
scheme="$2"
plan="$3"
destination="$4"
jobs="$5"

derived_data="tmp/ui-${platform}"
packages_dir="tmp/swift-packages"
primary_result="tmp/ui-${platform}.xcresult"
retry_result="tmp/ui-${platform}-retry.xcresult"

classify_primary() {
  local xcresult="$1"
  local tmp_json
  local output
  tmp_json=$(mktemp)
  xcrun xcresulttool get test-results tests --path "$xcresult" >"$tmp_json"
  output=$(
    python3 - "$tmp_json" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as handle:
    data = json.load(handle)

flaky_passed = []
retry_candidates = []
permanent_failed = []
runner_errors = []


def only_testing_id(bundle, display, url):
    if bundle and display:
        return f"{bundle}/{display}"
    if isinstance(url, str) and url.startswith("test://com.apple.xcode/"):
        parts = url.removeprefix("test://com.apple.xcode/").split("/")
        if len(parts) >= 4:
            return "/".join(parts[1:])
    return display


def walk(node, bundle=None, suite=None):
    node_type = node.get("nodeType", "")
    if node_type in ("UI test bundle", "Unit test bundle"):
        bundle = node.get("name") or bundle
    if node_type == "Test Suite":
        suite = node.get("name")
    if node_type == "Test Case":
        raw_id = node.get("nodeIdentifier") or node.get("name") or ""
        display = raw_id.removesuffix("()")
        if suite == "System Failures":
            if node.get("result") == "Failed":
                runner_errors.append(display)
            return
        target_id = only_testing_id(bundle, display, node.get("nodeIdentifierURL"))
        children = node.get("children") or []
        reps = [c for c in children if c.get("nodeType") == "Repetition"]
        attempts = len(reps) if reps else 1
        result = node.get("result")
        if result == "Passed":
            if len(reps) >= 2 and any(r.get("result") != "Passed" for r in reps):
                flaky_passed.append(display)
        elif result == "Failed":
            if attempts < 2:
                retry_candidates.append({"display": display, "onlyTesting": target_id})
            else:
                permanent_failed.append(display)
        return
    for child in node.get("children") or []:
        walk(child, bundle, suite)


for root in data.get("testNodes") or []:
    walk(root)

print(json.dumps({
    "flaky_passed": flaky_passed,
    "retry_candidates": retry_candidates,
    "permanent_failed": permanent_failed,
    "runner_errors": runner_errors,
}))
PY
  )
  rm -f "$tmp_json"
  printf '%s\n' "$output"
}

verify_retry() {
  local xcresult="$1"
  local candidates_json="$2"
  local whole_plan="$3"
  local tmp_json
  local output
  tmp_json=$(mktemp)
  xcrun xcresulttool get test-results tests --path "$xcresult" >"$tmp_json"
  output=$(
    python3 - "$tmp_json" "$candidates_json" "$whole_plan" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as handle:
    data = json.load(handle)

candidates = json.loads(sys.argv[2])
whole_plan = sys.argv[3] == "1"
passed_ids = set()
failed_ids = []


def walk(node):
    if node.get("nodeType") == "Test Case":
        raw_id = node.get("nodeIdentifier") or node.get("name") or ""
        display = raw_id.removesuffix("()")
        if node.get("result") == "Passed":
            passed_ids.add(display)
        elif node.get("result") == "Failed":
            failed_ids.append(display)
        return
    for child in node.get("children") or []:
        walk(child)


for root in data.get("testNodes") or []:
    walk(root)

retried_passed = []
still_failed = []
for item in candidates:
    display = item["display"]
    if display in passed_ids:
        retried_passed.append(display)
    else:
        still_failed.append(display)
if whole_plan:
    # A whole-plan rerun passes only if it ran tests and none of them failed.
    still_failed += [f for f in failed_ids if f not in still_failed]
    if not passed_ids and not still_failed:
        still_failed.append("the rerun of the whole plan ran no tests")

print(json.dumps({
    "retried_passed": retried_passed,
    "still_failed": still_failed,
}))
PY
  )
  rm -f "$tmp_json"
  printf '%s\n' "$output"
}

report_flaky() {
  local flaky_list="$1"
  if [ -z "$flaky_list" ]; then
    return
  fi
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    printf '\n### UI test retries (%s)\n' "$platform" >>"$GITHUB_STEP_SUMMARY"
  fi
  while IFS= read -r test_name; do
    [ -z "$test_name" ] && continue
    echo "FLAKY: ${test_name} passed on retry"
    if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
      printf -- '- FLAKY: %s passed on retry\n' "$test_name" >>"$GITHUB_STEP_SUMMARY"
    fi
  done <<<"$flaky_list"
}

report_permanent_failures() {
  local failed_list="$1"
  if [ -z "$failed_list" ]; then
    return
  fi
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    printf '\n### UI test failures (%s)\n' "$platform" >>"$GITHUB_STEP_SUMMARY"
  fi
  while IFS= read -r test_name; do
    [ -z "$test_name" ] && continue
    echo "FAILED: ${test_name} failed after retry"
    if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
      printf -- '- FAILED: %s failed after retry\n' "$test_name" >>"$GITHUB_STEP_SUMMARY"
    fi
  done <<<"$failed_list"
}

rm -rf -- "$primary_result" "$retry_result"

set +e
# TEMPORARY diagnostic for #60 (branch only): sample the machine during the run's first app launch.
mkdir -p tmp
: >tmp/xcodebuild-test.log
(
  until grep -q "Launch com.jaigovindani.feedbackkit.demo" tmp/xcodebuild-test.log 2>/dev/null; do sleep 1; done
  echo "LAUNCHSAMPLE first launch seen at $(date -u +%T)"
  sudo -n spindump -notarget 10 -o tmp/first-launch.spindump >/dev/null 2>&1 &
  for i in $(seq 1 18); do
    echo "LAUNCHSAMPLE t=$((i * 5))s $(date -u +%T) load=$(sysctl -n vm.loadavg) swap=$(sysctl -n vm.swapusage | tr -s ' ')"
    echo "LAUNCHSAMPLE   pressure: $(memory_pressure -Q 2>/dev/null | tail -1) | vm: $(vm_stat | awk '/Pages free|Pages active|Pages occupied by compressor|Swapins|Swapouts|Pageins|Pageouts/{gsub(/\./,"");printf "%s=%s ", $(NF-1), $NF}')"
    echo "LAUNCHSAMPLE   threads by state: $(ps -axM -o state= 2>/dev/null | cut -c1 | sort | uniq -c | tr -s ' ' | tr '\n' ' ')"
    echo "LAUNCHSAMPLE   io: $(iostat -d -c 2 -w 1 2>/dev/null | tail -1 | tr -s ' ')"
    top -l 2 -n 12 -o cpu -s 2 -stats pid,command,cpu,state | awk '/^PID/{n++} n==2' | sed 's/^/LAUNCHSAMPLE   /'
    sleep 3
  done
  # The system logs around the first launch: who held it before the app process existed.
  udid=$(printf '%s' "$destination" | sed -n 's/.*id=\([A-F0-9-]*\).*/\1/p')
  sleep 60
  echo "LAUNCHSIM simulator $udid log, first launch window:"
  xcrun simctl spawn "$udid" log show --last 4m --style compact \
    --predicate 'eventMessage CONTAINS[c] "feedbackkit.demo" OR process IN {"splashboardd", "managedappdistributiond", "installd"}' \
    2>/dev/null | grep -vE "XCTAutomationSupport|FeedbackDemo\[" | head -250 | sed 's/^/LAUNCHSIM   /'
  echo "LAUNCHSIM host log (testmanagerd, CoreSimulator, xcodebuild), first launch window:"
  log show --last 4m --style compact \
    --predicate '(process IN {"testmanagerd", "xcodebuild", "CoreSimulatorService", "simdiskimaged"}) AND (eventMessage CONTAINS[c] "launch" OR eventMessage CONTAINS[c] "feedbackkit.demo")' \
    2>/dev/null | head -150 | sed 's/^/LAUNCHHOST   /'
  until [ "$(grep -c "' started (Iteration 1" tmp/xcodebuild-test.log 2>/dev/null)" -ge 10 ]; do sleep 2; done
  for i in 1 2 3; do
    echo "LAUNCHSAMPLE baseline(10th test) $(date -u +%T) load=$(sysctl -n vm.loadavg) swap=$(sysctl -n vm.swapusage | tr -s ' ')"
    echo "LAUNCHSAMPLE   pressure: $(memory_pressure -Q 2>/dev/null | tail -1) | threads by state: $(ps -axM -o state= 2>/dev/null | cut -c1 | sort | uniq -c | tr -s ' ' | tr '\n' ' ')"
    echo "LAUNCHSAMPLE   io: $(iostat -d -c 2 -w 1 2>/dev/null | tail -1 | tr -s ' ')"
    sleep 5
  done
  wait
  if [ -f tmp/first-launch.spindump ]; then
    echo "LAUNCHSAMPLE spindump CPU by process:"
    awk '/^Process:/{p=$2" "$3} /^CPU Time:/{print $3, p}' tmp/first-launch.spindump | sort -rn | head -25 | sed 's/^/LAUNCHSAMPLE   /'
  fi
) &
sampler=$!
xcodebuild test \
  -project Demo/FeedbackDemo.xcodeproj \
  -scheme "$scheme" \
  -testPlan "$plan" \
  -destination "$destination" \
  -derivedDataPath "$derived_data" \
  -clonedSourcePackagesDirPath "$packages_dir" \
  -resultBundlePath "$primary_result" \
  -parallel-testing-enabled NO \
  -retry-tests-on-failure \
  -test-iterations 2 \
  -jobs "$jobs" 2>&1 | tee tmp/xcodebuild-test.log
primary_status=${PIPESTATUS[0]}
kill "$sampler" 2>/dev/null || true
set -e

if [ ! -d "$primary_result" ]; then
  exit "$primary_status"
fi

primary_summary=$(classify_primary "$primary_result")
flaky_passed=$(python3 -c 'import json,sys; print("\n".join(json.loads(sys.argv[1])["flaky_passed"]))' "$primary_summary")
permanent_failed=$(python3 -c 'import json,sys; print("\n".join(json.loads(sys.argv[1])["permanent_failed"]))' "$primary_summary")
candidates_json=$(python3 -c 'import json,sys; print(json.dumps(json.loads(sys.argv[1])["retry_candidates"]))' "$primary_summary")
candidate_count=$(python3 -c 'import json,sys; print(len(json.loads(sys.argv[1])))' "$candidates_json")
runner_errors=$(python3 -c 'import json,sys; print("\n".join(json.loads(sys.argv[1])["runner_errors"]))' "$primary_summary")
whole_plan=0
if [ -n "$runner_errors" ]; then
  whole_plan=1
fi

if [ "$primary_status" -eq 0 ]; then
  report_flaky "$flaky_passed"
  exit 0
fi

if [ -n "$permanent_failed" ] || { [ "$candidate_count" -eq 0 ] && [ "$whole_plan" -eq 0 ]; }; then
  report_flaky "$flaky_passed"
  report_permanent_failures "$permanent_failed"
  exit "$primary_status"
fi

only_testing_args=()
if [ "$whole_plan" -eq 1 ]; then
  while IFS= read -r runner_error; do
    [ -z "$runner_error" ] && continue
    echo "RUNNER FAILURE: ${runner_error}"
  done <<<"$runner_errors"
  echo "Rerunning the whole ${plan} plan once: a runner failure names no test to retry..."
else
  while IFS= read -r target_id; do
    [ -z "$target_id" ] && continue
    only_testing_args+=("-only-testing:${target_id}")
  done < <(python3 -c 'import json,sys; print("\n".join(c["onlyTesting"] for c in json.loads(sys.argv[1])))' "$candidates_json")
  echo "Retrying ${candidate_count} failed UI test(s) once (max 2 attempts per test)..."
fi
set +e
xcodebuild test-without-building \
  -project Demo/FeedbackDemo.xcodeproj \
  -scheme "$scheme" \
  -testPlan "$plan" \
  -destination "$destination" \
  -derivedDataPath "$derived_data" \
  -clonedSourcePackagesDirPath "$packages_dir" \
  -resultBundlePath "$retry_result" \
  -parallel-testing-enabled NO \
  ${only_testing_args[@]+"${only_testing_args[@]}"} \
  -jobs "$jobs"
retry_status=$?
set -e

if [ ! -d "$retry_result" ]; then
  report_flaky "$flaky_passed"
  exit 1
fi

retry_summary=$(verify_retry "$retry_result" "$candidates_json" "$whole_plan")
retried_passed=$(python3 -c 'import json,sys; print("\n".join(json.loads(sys.argv[1])["retried_passed"]))' "$retry_summary")
still_failed=$(python3 -c 'import json,sys; print("\n".join(json.loads(sys.argv[1])["still_failed"]))' "$retry_summary")

all_flaky="$flaky_passed"
if [ -n "$retried_passed" ]; then
  if [ -n "$all_flaky" ]; then
    all_flaky="${all_flaky}"$'\n'"${retried_passed}"
  else
    all_flaky="$retried_passed"
  fi
fi

if [ "$whole_plan" -eq 1 ] && [ "$retry_status" -eq 0 ] && [ -z "$still_failed" ]; then
  if [ -n "$all_flaky" ]; then
    all_flaky="${all_flaky}"$'\n'"${runner_errors}"
  else
    all_flaky="$runner_errors"
  fi
fi

report_flaky "$all_flaky"
report_permanent_failures "$still_failed"

if [ "$retry_status" -eq 0 ] && [ -z "$still_failed" ]; then
  exit 0
fi

exit 1
