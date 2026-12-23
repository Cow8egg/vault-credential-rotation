#!/usr/bin/env bash
# Usage: bash ci/audit.sh from a clean checkout. Linux amd64 CI or local Trivy.
set -euo pipefail
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
trap 'exit 130' INT TERM
if [[ -n ${CI:-} || ! -x $(command -v trivy || true) ]]; then
  [[ $(uname -sm) == 'Linux x86_64' ]] || { echo 'Install Trivy 0.77.0 locally.' >&2; exit 2; }
  curl -fsSL --max-time 180 --retry 2 https://github.com/aquasecurity/trivy/releases/download/v0.77.0/trivy_0.77.0_Linux-64bit.tar.gz -o "$scratch/tool.tgz"
  echo "c9504e6ff8184b91e8e7266c84ad8538f76347f1e5488e07cb083855883cd9a6  $scratch/tool.tgz" | sha256sum -c -
  tar -xzf "$scratch/tool.tgz" -C "$scratch" trivy
  export PATH="$scratch:$PATH"
fi
trivy fs --scanners vuln,misconfig --severity HIGH,CRITICAL --exit-code 1 .

# Check the pinned JDBC runtime and its companion libraries.
python3 - <<'PY'
import json
from pathlib import Path
from urllib.request import Request, urlopen

queries = []
for row in Path("service/dependencies.lock").read_text().splitlines():
    *group, artifact, version, filename = row.split()[1].split("/")
    package = {"name": ".".join(group) + ":" + artifact, "ecosystem": "Maven"}
    queries.append({"package": package, "version": version})
body = json.dumps({"queries": queries}).encode()
request = Request("https://api.osv.dev/v1/querybatch", body, {"Content-Type": "application/json"})
with urlopen(request, timeout=60) as response:
    results = json.load(response)["results"]
if not queries or len(results) != len(queries) or any(results):
    raise SystemExit("OSV incomplete or advisory found. Inspect Maven pins.")
print("OSV checked", len(results), "locked Maven packages")
PY
