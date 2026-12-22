#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off
test "$(go list -m all)" = github.com/anaregdesign/camp
test -z "$(go list -deps -test -f '{{if and (not .Standard) .Module (not .Module.Main)}}{{.ImportPath}}{{end}}' ./...)"
test -z "$(gofmt -l workerpool)"
go mod tidy -diff
go vet ./...
# Keep each multi-receiver contract linked to a mandatory proof and a
# runnable Go check. The full audit and race suite below exercise both.
check_receiver() {
  local row
  row=$(grep -F "· $1 |" docs/specification.md)
  grep -Fq "$2" <<< "$row"
  grep -Fq "$3" <<< "$row"
  grep -Fq "$2" formal/Verify.lean
  grep -Fq "func $3(" workerpool/multi_test.go
}
check_receiver CAMP-MULTI-01 Scheduler.registration_order TestMultiReceiverOracle
check_receiver CAMP-MULTI-02 Scheduler.join_exact TestReceiverCancellation
check_receiver CAMP-MULTI-03 Scheduler.destination_independent TestReceiverScale
grep -Fq '| G-104 | Receiver reservation |' docs/specification.md
go test -race -count=3 -timeout 60s ./...
cd formal
if grep -Enw 'sorry|sorryAx|admit|axiom|native_decide|unsafe' -- *.lean; then exit 1; fi
lake build
lake env leanchecker -v Scheduler
lake env lean -DwarningAsError=true Verify.lean
lake env lean -DwarningAsError=true --run Trace.lean | diff -u ../workerpool/testdata/eligibility.txt -
lake env lean -DwarningAsError=true --run Surplus.lean | diff -u ../workerpool/testdata/surplus.txt -
lake env lean -DwarningAsError=true --run Shutdown.lean | diff -u ../workerpool/testdata/shutdown.txt -
lake env lean -DwarningAsError=true --run Receiver.lean | diff -u ../workerpool/testdata/receiver.txt -
lake env lean -DwarningAsError=true --run Multi.lean | diff -u ../workerpool/testdata/multi.txt -
