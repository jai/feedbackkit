#!/usr/bin/env bash
# Runs the Demo native UI test suite with at most two attempts per test.
# Xcode's -retry-tests-on-failure can skip Iteration 2 when the test runner exits
# after a failed test; this wrapper parses the primary xcresult, runs one targeted
# test-without-building pass (-only-testing:) for any failed test that only got
# one attempt, and reports every retried pass as "FLAKY: <test> passed on retry".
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


def only_testing_id(bundle, display, url):
    if bundle and display:
        return f"{bundle}/{display}"
    if isinstance(url, str) and url.startswith("test://com.apple.xcode/"):
        parts = url.removeprefix("test://com.apple.xcode/").split("/")
        if len(parts) >= 4:
            return "/".join(parts[1:])
    return display


def walk(node, bundle=None):
    node_type = node.get("nodeType", "")
    if node_type in ("UI test bundle", "Unit test bundle"):
        bundle = node.get("name") or bundle
    if node_type == "Test Case":
        raw_id = node.get("nodeIdentifier") or node.get("name") or ""
        display = raw_id.removesuffix("()")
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
        walk(child, bundle)


for root in data.get("testNodes") or []:
    walk(root)

print(json.dumps({
    "flaky_passed": flaky_passed,
    "retry_candidates": retry_candidates,
    "permanent_failed": permanent_failed,
}))
PY
  )
  rm -f "$tmp_json"
  printf '%s\n' "$output"
}

verify_retry() {
  local xcresult="$1"
  local candidates_json="$2"
  local tmp_json
  local output
  tmp_json=$(mktemp)
  xcrun xcresulttool get test-results tests --path "$xcresult" >"$tmp_json"
  output=$(
    python3 - "$tmp_json" "$candidates_json" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as handle:
    data = json.load(handle)

candidates = json.loads(sys.argv[2])
passed_ids = set()


def walk(node):
    if node.get("nodeType") == "Test Case":
        raw_id = node.get("nodeIdentifier") or node.get("name") or ""
        display = raw_id.removesuffix("()")
        if node.get("result") == "Passed":
            passed_ids.add(display)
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
  -jobs "$jobs"
primary_status=$?
set -e

if [ ! -d "$primary_result" ]; then
  exit "$primary_status"
fi

primary_summary=$(classify_primary "$primary_result")
flaky_passed=$(python3 -c 'import json,sys; print("\n".join(json.loads(sys.argv[1])["flaky_passed"]))' "$primary_summary")
permanent_failed=$(python3 -c 'import json,sys; print("\n".join(json.loads(sys.argv[1])["permanent_failed"]))' "$primary_summary")
candidates_json=$(python3 -c 'import json,sys; print(json.dumps(json.loads(sys.argv[1])["retry_candidates"]))' "$primary_summary")
candidate_count=$(python3 -c 'import json,sys; print(len(json.loads(sys.argv[1])))' "$candidates_json")

if [ "$primary_status" -eq 0 ]; then
  report_flaky "$flaky_passed"
  exit 0
fi

if [ -n "$permanent_failed" ] || [ "$candidate_count" -eq 0 ]; then
  report_flaky "$flaky_passed"
  report_permanent_failures "$permanent_failed"
  exit "$primary_status"
fi

only_testing_args=()
while IFS= read -r target_id; do
  [ -z "$target_id" ] && continue
  only_testing_args+=("-only-testing:${target_id}")
done < <(python3 -c 'import json,sys; print("\n".join(c["onlyTesting"] for c in json.loads(sys.argv[1])))' "$candidates_json")

echo "Retrying ${candidate_count} failed UI test(s) once (max 2 attempts per test)..."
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
  "${only_testing_args[@]}" \
  -jobs "$jobs"
retry_status=$?
set -e

if [ ! -d "$retry_result" ]; then
  report_flaky "$flaky_passed"
  exit 1
fi

retry_summary=$(verify_retry "$retry_result" "$candidates_json")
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

report_flaky "$all_flaky"
report_permanent_failures "$still_failed"

if [ "$retry_status" -eq 0 ] && [ -z "$still_failed" ]; then
  exit 0
fi

exit 1
