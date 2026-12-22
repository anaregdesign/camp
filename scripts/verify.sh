#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off
test "$(go list -m all)" = github.com/anaregdesign/camp
test -z "$(go list -deps -test -f '{{if and (not .Standard) .Module (not .Module.Main)}}{{.ImportPath}}{{end}}' ./...)"
test -z "$(gofmt -l workerpool)"
go mod tidy -diff
go vet ./...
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
