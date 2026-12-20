#!/usr/bin/env bash
# browser_squad_ns_drill_test.sh: offline tests for browser_squad_ns_drill.sh.
# A stub kubectl on PATH plays the cluster: one squad namespace (squad-a)
# with a Running per-agent browser pod and an agent pod, and curl results
# that depend on the position and the target. Needs bash and jq.
#
# Scenarios: everything isolated (exit 0, no FAIL); two browsers, isolated
# from each other (exit 0) or not (exit 1); the browser reaches the API
# server (exit 1, that check FAIL); a pod would break Pod Security
# restricted (exit 1); the proxy control fails (exit 1, the browser's
# blocked checks INFO, never PASS); DNS broken for the no-role pod (exit 1,
# its blocked checks INFO); a browser Deployment left in the browser
# namespace (exit 1); the quota has no room for the drill pods (exit 2);
# the operator not in squad mode (exit 2); no browser pod running (exit 2).
set -u -o pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DRILL="${HERE}/../browser_squad_ns_drill.sh"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$WORK/bin"

cat > "$WORK/bin/kubectl" <<'STUB'
#!/usr/bin/env bash
args="$*"
S="${SCENARIO:-isolated}"
case "$args" in
  "-n skquad-system get deploy skquad-operator -o json")
    mode=squad; [[ "$S" == browser-mode ]] && mode=browser
    jq -nc --arg m "$mode" '{spec: {template: {spec: {containers: [{env: [
      {name: "SKQUAD_BROWSER_PER_AGENT_NAMESPACE", value: $m},
      {name: "SKQUAD_BROWSER_SHARED_PROXY_URL", value: "http://skquad-http-proxy.skquad-system.svc.cluster.local:3128"}]}]}}}}' ;;
  "get namespaces -l skquad.io/squad-id -o jsonpath="*) printf 'squad-a\n' ;;
  "get pods -A -l app.kubernetes.io/component=browser-service,skquad.io/browser-mode=per-agent -o json")
    if [[ "$S" == no-browser ]]; then echo '{"items": []}'; exit 0; fi
    two=false; [[ "$S" == two-browsers || "$S" == browsers-meet ]] && two=true
    jq -nc --argjson two "$two" '
      def pod($name; $agent; $ip): {metadata: {namespace: "squad-a", name: $name,
        labels: {"skquad.io/browser-agent-id": $agent}},
        spec: {containers: [{name: "browser-service", ports: [{name: "http", containerPort: 8080}]}]},
        status: {phase: "Running", podIP: $ip}};
      {items: ([pod("skquad-browser-a1-x"; "a1"; "10.42.0.50")]
               + (if $two then [pod("skquad-browser-a2-y"; "a2"; "10.42.0.51")] else [] end))}' ;;
  "-n squad-a get resourcequota -o json")
    used='"1"'; [[ "$S" == quota-full ]] && used='"10"'
    jq -nc --argjson u "$used" '{items: [{metadata: {name: "squad-quota"},
      status: {hard: {pods: "10", "limits.memory": "4Gi", "limits.cpu": "4", "requests.cpu": "2", "requests.memory": "2Gi"},
               used: {pods: $u, "limits.memory": "1Gi", "limits.cpu": "1", "requests.cpu": "500m", "requests.memory": "512Mi"}}}]}' ;;
  "-n skquad-system get svc skquad-api-server -o jsonpath="*) printf '10.43.0.10 80' ;;
  "-n squad-a get svc skquad-browser-a1 -o jsonpath="*) printf '10.43.0.20 8080' ;;
  "-n squad-a get svc -l skquad.io/browser-agent-id=a1 -o jsonpath="*) printf 'skquad-browser-a1' ;;
  "get namespace squad-a -o json")
    jq -nc '{metadata: {labels: {"skquad.io/squad-id": "a",
      "pod-security.kubernetes.io/audit": "restricted", "pod-security.kubernetes.io/warn": "restricted"}}}' ;;
  "label --dry-run=server --overwrite namespace squad-a pod-security.kubernetes.io/enforce=restricted")
    if [[ "$S" == psa-flagged ]]; then
      echo 'Warning: existing pods in namespace "squad-a" violate the new PodSecurity enforce level "restricted:latest"' >&2
      echo 'Warning: legacy-pod: allowPrivilegeEscalation != false' >&2
    fi ;;
  "-n skquad-browser get deployments -l skquad.io/browser-mode=per-agent -o name")
    [[ "$S" == leftover ]] && echo deployment.apps/skquad-browser-old ;;
  "-n squad-a get pods -o json")
    jq -nc '{items: [
      {metadata: {name: "skquad-browser-a1-x", labels: {}}, status: {phase: "Running"},
       spec: {automountServiceAccountToken: false, volumes: []}},
      {metadata: {name: "agent-a1", labels: {"app.kubernetes.io/name": "skquad-agent"}}, status: {phase: "Running"},
       spec: {automountServiceAccountToken: false, volumes: [{name: "ws"}]}}]}' ;;
  "-n squad-a get pods -l app.kubernetes.io/name=skquad-agent -o json")
    jq -nc '{items: [{metadata: {name: "agent-a1", labels: {"app.kubernetes.io/name": "skquad-agent"}},
      status: {phase: "Running", podIP: "10.42.0.60"}}]}' ;;
  "-n squad-a create -f -") cat > "${STUB_DIR}/applied.json" ;;
  "-n squad-a wait "*) : ;;
  "-n squad-a delete pod "*) : ;;
  *" exec skquad-browser-a1-x -c browser-service -- "*" sh -c :") : ;;
  "-n squad-a exec "*)
    pod="$4"; url="${@: -1}"
    answer() { printf '200'; exit 0; }
    blocked() { printf '000'; exit 28; }
    case "$pod" in
      skquad-browser-a1-x)
        [[ "$url" == "http://10.42.0.50:8080/healthz" ]] && answer
        if [[ "$args" == *" -x "* ]]; then [[ "$S" == no-proxy ]] && blocked; answer; fi
        [[ "$S" == leaky && "$url" == *skquad-api-server.*:80/healthz ]] && answer
        [[ "$S" == browsers-meet && "$url" == http://10.42.0.51:8080/healthz ]] && answer
        blocked ;;
      skquad-drill-bns-agent-*)
        [[ "$url" == *skquad-api-server.*:80/healthz ]] && answer
        blocked ;;
      skquad-drill-bns-norole-*)
        if [[ "$S" == dns-broken && "$url" == *skquad-api-server.* ]]; then printf '000'; exit 6; fi
        blocked ;;
      *) blocked ;;
    esac ;;
  *) echo "stub kubectl: unexpected: $args" >&2; exit 99 ;;
esac
STUB
chmod +x "$WORK/bin/kubectl"

FAILS=0
# run_case <name> <scenario> <want exit> [grep pattern that must match] [pattern that must not match]
run_case() {
  local name="$1" scenario="$2" want="$3" must="${4:-}" mustnt="${5:-}"
  local out rc
  out="$(PATH="$WORK/bin:$PATH" STUB_DIR="$WORK" SCENARIO="$scenario" \
    RESULTS_FILE="$WORK/results-$scenario.json" PROBE_TIMEOUT=1 bash "$DRILL" 2>&1)"; rc=$?
  local ok=1
  [[ "$rc" == "$want" ]] || ok=0
  [[ -z "$must" ]] || grep -qE -- "$must" <<<"$out" || ok=0
  [[ -z "$mustnt" ]] || ! grep -qE -- "$mustnt" <<<"$out" || ok=0
  grep -q 'stub kubectl: unexpected' <<<"$out" && ok=0
  if [[ "$ok" == 1 ]]; then
    printf 'PASS %s\n' "$name"
  else
    printf 'FAIL %s (exit %s, want %s)\n' "$name" "$rc" "$want"
    sed 's/^/    /' <<<"$out"
    FAILS=$((FAILS + 1))
  fi
}

run_case "isolated: every check passes" isolated 0 \
  'summary: [0-9]+ PASS, 0 FAIL' '^FAIL'
run_case "isolated: the browser checks cover the platform and the agent pod" isolated 0 \
  'PASS +\[browser-squad-ns\] browser:agent-pod .*10\.42\.0\.60:8080'
run_case "isolated: the drill pods meet Pod Security restricted" isolated 0
if ! jq -se 'all(.[]; .spec.securityContext.runAsNonRoot == true
      and .spec.securityContext.seccompProfile.type == "RuntimeDefault"
      and .spec.automountServiceAccountToken == false
      and all(.spec.containers[]; .securityContext.allowPrivilegeEscalation == false
            and .securityContext.capabilities.drop == ["ALL"]))' "$WORK/applied.json" >/dev/null; then
  echo "FAIL drill pods: not restricted"; FAILS=$((FAILS + 1))
elif ! jq -se '[.[] | .metadata.labels["app.kubernetes.io/name"] // ""] == ["skquad-agent", ""]' "$WORK/applied.json" >/dev/null; then
  echo "FAIL drill pods: only the agent-position pod carries the agent role label"; FAILS=$((FAILS + 1))
else
  echo "PASS drill pods: restricted, and only the agent-position pod has the agent role"
fi
run_case "leaky: the browser reaching the API server fails" leaky 1 \
  'FAIL +\[browser-squad-ns\] browser:api-server .*REACHABLE'
run_case "psa-flagged: a pod breaking restricted fails" psa-flagged 1 \
  'FAIL +\[browser-squad-ns\] psa-restricted\[squad-a\]'
run_case "no-proxy: a failed control makes the blocked checks INFO" no-proxy 1 \
  'INFO +\[browser-squad-ns\] browser:direct-internet' 'PASS +\[browser-squad-ns\] browser:direct-internet'
run_case "leftover: a browser Deployment left in the browser namespace fails" leftover 1 \
  'FAIL +\[browser-squad-ns\] migration-no-leftovers'
run_case "isolated: the no-role pod's DNS control passes and its checks use IPs" isolated 0 \
  'PASS +\[browser-squad-ns\] norole:api-server .*10\.43\.0\.10:80'
run_case "isolated: one browser, so the browser-to-browser check is INFO" isolated 0 \
  'INFO +\[browser-squad-ns\] browser:other-browser'
run_case "two-browsers: one browser cannot reach the other" two-browsers 0 \
  'PASS +\[browser-squad-ns\] browser:other-browser .*10\.42\.0\.51'
run_case "browsers-meet: a browser reaching another fails" browsers-meet 1 \
  'FAIL +\[browser-squad-ns\] browser:other-browser'
run_case "dns-broken: the no-role checks are INFO, the control FAILs" dns-broken 1 \
  'FAIL +\[browser-squad-ns\] norole:dns' 'PASS +\[browser-squad-ns\] norole:browser-pod'
run_case "quota-full: the drill stops before making pods" quota-full 2 'no room for the two drill pods'
run_case "browser-mode: the drill refuses to run" browser-mode 2 'set browserService.perAgent.namespace=squad'
run_case "no-browser: the drill asks for a browser call" no-browser 2 'make a browser tool call'

if [[ "$FAILS" -gt 0 ]]; then echo "${FAILS} case(s) failed"; exit 1; fi
echo "all cases passed"
