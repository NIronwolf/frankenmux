#!/usr/bin/env bash
# Create the project label set in Gitea. Safe to re-run: existing labels are skipped.
# Scoped labels use "scope/name". type/, status/ and risk/ are exclusive: Gitea allows
# only one label per scope, so picking status/ready removes status/triage.
set -u
R=${REPO:-nironwolf/frankenmux}
mk() { # name color description exclusive
  tea api -X POST "repos/$R/labels" \
    -d "{\"name\":\"$1\",\"color\":\"$2\",\"description\":\"$3\",\"exclusive\":$4}" >/dev/null 2>&1 \
    && echo "created $1" || echo "skip $1"
}
for t in feature:1d76db bug:d73a4a spike:fbca04 adr:5319e7 chore:cccccc; do mk "type/${t%%:*}" "#${t##*:}" "Issue type" true; done
mk status/triage      "#ededed" "Drafted; not approved to start" true
mk status/ready       "#0e8a16" "Owner approved; agents may start" true
mk status/blocked     "#b60205" "Waiting on something" true
mk status/needs-owner "#e99695" "Needs an owner decision" true
mk risk/low  "#c2e0c6" "Self-check + CI" true
mk risk/high "#d93f0b" "Cross-family review required" true
mk needs/windows-validation "#0052cc" "Needs a runtime check on the Windows laptop" false
mk agent/codex "#bfdadc" "Scoped tightly enough to delegate to Codex" false
for a in render color media inventory merge ui settings integrations build docs; do mk "area/$a" "#c5def5" "Area" false; done
