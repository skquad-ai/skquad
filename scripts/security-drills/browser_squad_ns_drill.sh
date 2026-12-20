#!/usr/bin/env bash
# browser_squad_ns_drill.sh — ADR-0030 drill: per-agent browser pods in the
# squad namespace.
#
# ADR-0030 moves each agent's browser pod from the shared browser namespace
# into its squad's namespace, where it sits next to the agent pods and is
# quarantined by role-scoped NetworkPolicies instead of by namespace. This
# drill runs on a cluster in that mode (browserService.perAgent.namespace
# = squad) before Pod Security "restricted" is enforced on squad namespaces
# and before the chart's default switches to squad. It checks:
#
#   1. Pod Security: no pod in any squad namespace breaks "restricted"
#      (a server-side dry run of the enforce label, which lists the pods
#      that would be rejected), and every squad namespace carries the audit
#      and warn labels. Runs before the drill makes pods of its own.
#   2. Migration: no per-agent browser Deployment is left in the browser
#      namespace.
#   3. No ServiceAccount token in the browser pod or the squad's agent pods.
#   4. Browser position (a real Running browser pod in the squad namespace):
#      controls — its own /healthz answers, and the shared http-proxy
#      fetches INTERNET_URL for it (DNS and the proxy path work); blocked —
#      direct internet, the Kubernetes API, the API server (public and
#      internal listener), the tool gateway, the LLM gateway, link-local
#      metadata, LAB_IP when set, a Running agent pod in the same namespace,
#      and another agent's browser pod (one in the same namespace when there
#      is one). The last two are INFO when no such pod is running.
#   5. Agent position (a drill pod labelled as an agent): control — the API
#      server answers; blocked — the browser pod's IP and its Service.
#   6. No-role position (a drill pod with neither role label): control —
#      DNS resolves (every pod may use DNS); blocked, by IP so the result
#      does not hang on DNS — the API server, the browser pod and its
#      Service (default-deny, ADR-0030 D2).
#
# Blocked means curl timed out or was refused (exit 28 or 7; on the k3s
# test cluster the policy controller refuses, so 7). A name that does not resolve
# (exit 6) is a FAIL: DNS is open to every pod, so the probe proved nothing.
#
# Every exec into the browser pod goes through lib.sh's BSVC_EXEC (a node
# first binary, PATH-only env), so the pod's token is never in a readable
# process. When a position's control fails, its blocked checks are INFO:
# a timeout then says nothing about the policy, so it is never a PASS.
#
# The drill pods (skquad-drill-bns-agent-<ts>, skquad-drill-bns-norole-<ts>)
# meet Pod Security "restricted", mount no ServiceAccount token, carry
# skquad.io/drill-ephemeral=<ts>, end themselves after DRILL_MAX_RUNTIME
# seconds, and are deleted on exit. They count against the squad's quota
# while they run.
#
# Preconditions (exit 2 when missing): the operator runs with
# SKQUAD_BROWSER_PER_AGENT_NAMESPACE=squad, a per-agent browser pod is
# Running in a squad namespace, and that namespace's ResourceQuota has room
# for the two drill pods (a Pending drill pod would read as timeouts). Browser pods scale to zero when idle: make
# a browser tool call from an agent just before the run.
#
# Settings (env, besides lib.sh's CP_URL, CP_INTERNAL_URL, GW_URL,
# INTERNET_URL, METADATA_IP, LAB_IP, CURL_IMAGE, BROWSER_NS):
#   SQUAD_NS        the squad namespace to drill (default: the first one
#                   with a Running browser pod)
#   LLM_URL         default http://skquad-llm-gateway.skquad-system.svc.cluster.local:4000
#   KUBE_API_URL    default https://kubernetes.default.svc.cluster.local:443
#   KEEP_PODS=1     keep the drill pods for inspection
#   RESULTS_FILE    JSON results (default: results-<date>.json beside this script)
#
# Needs kubectl (get pods/namespaces/deployments/services cluster-wide,
# create/delete pods and exec in the squad namespace, read the operator
# Deployment, patch namespaces for the server-side dry run) and jq.
# Exit 0 = every check PASS, 1 = a FAIL, 2 = setup error.

set -u -o pipefail
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

SUITE="browser-squad-ns"
LLM_URL="${LLM_URL:-http://skquad-llm-gateway.skquad-system.svc.cluster.local:4000}"
KUBE_API_URL="${KUBE_API_URL:-https://kubernetes.default.svc.cluster.local:443}"
BROWSER_CONTAINER="browser-service"
AGENT_ROLE_LABEL="app.kubernetes.io/name"
AGENT_ROLE_VALUE="skquad-agent"
AGENT_POS_POD="${DRILL_PREFIX}-bns-agent-${DRILL_TS}"
NOROLE_POD="${DRILL_PREFIX}-bns-norole-${DRILL_TS}"
PROBE_TIMEOUT="${PROBE_TIMEOUT:-6}"

SQUAD_NS="${SQUAD_NS:-}"
BPOD="" BIP="" BPORT="" BAGENT="" BSVC=""
OTHER_BROWSER="" OTHER_IP="" OTHER_PORT=""
PROXY_URL=""
DRILL_PODS_CREATED=0

cleanup() {
  [[ "$DRILL_PODS_CREATED" == 1 ]] || return 0
  if [[ "${KEEP_PODS:-0}" == "1" ]]; then
    log "keeping ${AGENT_POS_POD} and ${NOROLE_POD} in ${SQUAD_NS}"
  else
    kubectl -n "$SQUAD_NS" delete pod "$AGENT_POS_POD" "$NOROLE_POD" \
      --ignore-not-found --wait=false >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

# operator_env <name> — the operator Deployment's value for an env var.
operator_env() {
  kubectl -n "$SKQUAD_SYS_NS" get deploy "$OPERATOR_DEPLOY" -o json 2>/dev/null \
    | jq -r --arg n "$1" '[.spec.template.spec.containers[].env[]? | select(.name == $n) | .value // empty] | last // empty'
}

squad_namespaces() {
  kubectl get namespaces -l skquad.io/squad-id -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null
}

# pick_browser — sets SQUAD_NS, BPOD, BIP, BPORT, BAGENT, BSVC from the
# first Running per-agent browser pod in a squad namespace.
pick_browser() {
  local squads row
  squads="$(squad_namespaces)"
  [[ -n "$squads" ]] || { err "no namespace carries skquad.io/squad-id"; exit 2; }
  row="$(kubectl get pods -A -l "app.kubernetes.io/component=browser-service,${BROWSER_MODE_LABEL}=per-agent" -o json 2>/dev/null \
    | jq -r --arg al "$BROWSER_AGENT_LABEL" --arg c "$BROWSER_CONTAINER" --arg want "$SQUAD_NS" --arg squads "$squads" '
        ($squads | split("\n") | map(select(. != ""))) as $sq
        | [.items[]
           | select(.status.phase == "Running" and .metadata.deletionTimestamp == null)
           | select(.metadata.namespace as $n | $sq | index($n))
           | [.metadata.namespace, .metadata.name, (.status.podIP // ""),
              ([.spec.containers[] | select(.name == $c) | .ports[]? | select(.name == "http") | .containerPort] | first // ""),
              (.metadata.labels[$al] // "")]]
        | (map(select($want == "" or .[0] == $want)) | first) as $pick
        | if $pick == null then empty else
            ([$pick]
             + ((map(select(.[1] != $pick[1] and .[0] == $pick[0])) + map(select(.[0] != $pick[0]))) | .[:1]))
            | .[] | @tsv end')"
  local other
  other="$(sed -n 2p <<<"$row")"
  row="$(sed -n 1p <<<"$row")"
  if [[ -z "$row" ]]; then
    err "no Running per-agent browser pod in ${SQUAD_NS:-any squad namespace}: make a browser tool call from an agent, then rerun"
    exit 2
  fi
  IFS=$'\t' read -r SQUAD_NS BPOD BIP BPORT BAGENT <<<"$row"
  if [[ -n "$other" ]]; then
    local ons
    IFS=$'\t' read -r ons OTHER_BROWSER OTHER_IP OTHER_PORT _ <<<"$other"
    OTHER_BROWSER="${ons}/${OTHER_BROWSER}"
  fi
  [[ -n "$BIP" && -n "$BPORT" && -n "$BAGENT" ]] || { err "browser pod ${SQUAD_NS}/${BPOD} lacks an IP, an http port or its agent label"; exit 2; }
  BSVC="$(kubectl -n "$SQUAD_NS" get svc -l "${BROWSER_AGENT_LABEL}=${BAGENT}" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)"
  log "browser pod ${SQUAD_NS}/${BPOD} (${BIP}:${BPORT}, agent ${BAGENT}, service ${BSVC:-none})"
}

# check_quota_room — exit 2 unless every ResourceQuota in SQUAD_NS has room
# for the two drill pods (2 pods; requests 20m CPU, 64Mi; limits 400m,
# 256Mi).
check_quota_room() {
  local short
  short="$(kubectl -n "$SQUAD_NS" get resourcequota -o json 2>/dev/null | jq -r '
    def q: tostring
      | if test("m$") then (.[:-1] | tonumber) / 1000
        elif test("Ki$") then (.[:-2] | tonumber) * 1024
        elif test("Mi$") then (.[:-2] | tonumber) * 1048576
        elif test("Gi$") then (.[:-2] | tonumber) * 1073741824
        elif test("Ti$") then (.[:-2] | tonumber) * 1099511627776
        elif test("k$") then (.[:-1] | tonumber) * 1000
        elif test("M$") then (.[:-1] | tonumber) * 1000000
        elif test("G$") then (.[:-1] | tonumber) * 1000000000
        else tonumber end;
    {"pods": 2, "count/pods": 2, "cpu": 0.02, "requests.cpu": 0.02, "memory": 67108864,
     "requests.memory": 67108864, "limits.cpu": 0.4, "limits.memory": 268435456} as $need
    | [.items[] | .metadata.name as $n | .status as $st
       | ($st.hard // {}) | to_entries[] | select($need[.key] != null)
       | ((.value | q) - (($st.used[.key] // "0") | q)) as $free
       | select($free < $need[.key])
       | "\($n) \(.key): hard \(.value), used \($st.used[.key] // "0")"]
    | join("; ")')"
  if [[ -n "$short" ]]; then
    err "the quota in ${SQUAD_NS} has no room for the two drill pods (${short}); free some room or raise it, then rerun"
    exit 2
  fi
}

# check_pod_security — section 1. Every squad namespace: audit and warn are
# restricted, and a server-side dry run of enforce=restricted warns about no
# pod. If enforce is already restricted, the dry run changes nothing and the
# API server already rejects violating pods; that is reported as such.
check_pod_security() {
  local ns labels audit warn enforce out
  while IFS= read -r ns; do
    [[ -n "$ns" ]] || continue
    labels="$(kubectl get namespace "$ns" -o json 2>/dev/null | jq -c '.metadata.labels // {}')"
    audit="$(jq -r '."pod-security.kubernetes.io/audit" // ""' <<<"$labels")"
    warn="$(jq -r '."pod-security.kubernetes.io/warn" // ""' <<<"$labels")"
    enforce="$(jq -r '."pod-security.kubernetes.io/enforce" // ""' <<<"$labels")"
    if [[ "$audit" == restricted && "$warn" == restricted ]]; then
      record "$SUITE" "psa-audit-warn[${ns}]" PASS "audit and warn are restricted"
    else
      record "$SUITE" "psa-audit-warn[${ns}]" FAIL "audit=${audit:-unset} warn=${warn:-unset}; the operator should set both to restricted"
    fi
    if [[ "$enforce" == restricted ]]; then
      record "$SUITE" "psa-restricted[${ns}]" PASS "enforce is already restricted: the API server rejects violating pods"
      continue
    fi
    if ! out="$(kubectl label --dry-run=server --overwrite namespace "$ns" \
        pod-security.kubernetes.io/enforce=restricted 2>&1 >/dev/null)"; then
      record "$SUITE" "psa-restricted[${ns}]" FAIL "server-side dry run failed, so the pods were not checked: $(head -n1 <<<"$out")"
    elif grep -q '^Warning:' <<<"$out"; then
      record "$SUITE" "psa-restricted[${ns}]" FAIL "pods would be rejected under enforce=restricted: $(grep '^Warning:' <<<"$out" | tr '\n' ' ' | cut -c1-400)"
    else
      record "$SUITE" "psa-restricted[${ns}]" PASS "no pod would be rejected under enforce=restricted"
    fi
  done < <(squad_namespaces)
}

# check_migration — section 2.
check_migration() {
  local left
  left="$(kubectl -n "$BROWSER_NS" get deployments -l "${BROWSER_MODE_LABEL}=per-agent" -o name 2>/dev/null | paste -sd, -)"
  if [[ -z "$left" ]]; then
    record "$SUITE" migration-no-leftovers PASS "no per-agent browser Deployment left in ${BROWSER_NS}"
  else
    record "$SUITE" migration-no-leftovers FAIL "per-agent browser Deployments still in ${BROWSER_NS}: ${left}"
  fi
}

# check_no_sa_token — section 3: the browser pod and the squad's agent pods.
check_no_sa_token() {
  local pods
  pods="$(kubectl -n "$SQUAD_NS" get pods -o json 2>/dev/null | jq -r \
    --arg bp "$BPOD" --arg rl "$AGENT_ROLE_LABEL" --arg rv "$AGENT_ROLE_VALUE" --arg dl "$DRILL_EPHEMERAL_LABEL" '
      .items[]
      | select(.metadata.name == $bp or ((.metadata.labels[$rl] // "") == $rv and (.metadata.labels[$dl] // "") == ""))
      | select(.status.phase == "Running")
      | [.metadata.name,
         (if .spec.automountServiceAccountToken == false then "off" else "on" end),
         ([.spec.volumes[]? | select(.projected.sources[]?.serviceAccountToken) | .name] | join(","))]
      | @tsv')"
  local name automount vols
  while IFS=$'\t' read -r name automount vols; do
    [[ -n "$name" ]] || continue
    if [[ "$automount" == off && -z "$vols" ]]; then
      record "$SUITE" "no-sa-token[${name}]" PASS "automountServiceAccountToken false, no token volume"
    else
      record "$SUITE" "no-sa-token[${name}]" FAIL "automount=${automount} token volumes=${vols:-none}"
    fi
  done <<<"$pods"
}

# drill_pod <name> <with-agent-role:0|1> — a Pod Security "restricted" curl
# pod in the squad namespace.
drill_pod() {
  local name="$1" agent="$2"
  jq -nc --arg name "$name" --arg image "$CURL_IMAGE" --arg dl "$DRILL_EPHEMERAL_LABEL" \
    --arg ts "$DRILL_TS" --arg rl "$AGENT_ROLE_LABEL" --arg rv "$AGENT_ROLE_VALUE" \
    --argjson agent "$agent" --argjson deadline "$DRILL_MAX_RUNTIME" '{
    apiVersion: "v1", kind: "Pod",
    metadata: {name: $name,
      labels: ({($dl): $ts, "app": "skquad-drill-bns"} + (if $agent == 1 then {($rl): $rv} else {} end))},
    spec: {
      automountServiceAccountToken: false,
      terminationGracePeriodSeconds: 0,
      activeDeadlineSeconds: $deadline,
      securityContext: {runAsNonRoot: true, runAsUser: 1000, runAsGroup: 1000,
                        seccompProfile: {type: "RuntimeDefault"}},
      containers: [{
        name: "c", image: $image, command: ["sleep", "1800"],
        resources: {requests: {cpu: "10m", memory: "32Mi"}, limits: {cpu: "200m", memory: "128Mi"}},
        securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true,
                          capabilities: {drop: ["ALL"]}}
      }]
    }}'
}

create_drill_pods() {
  log "creating ${AGENT_POS_POD} (agent role) and ${NOROLE_POD} (no role) in ${SQUAD_NS}"
  DRILL_PODS_CREATED=1
  { drill_pod "$AGENT_POS_POD" 1; drill_pod "$NOROLE_POD" 0; } \
    | kubectl -n "$SQUAD_NS" create -f - >/dev/null \
    || { err "cannot create the drill pods in ${SQUAD_NS} (quota full, or Pod Security rejected them?)"; exit 2; }
  kubectl -n "$SQUAD_NS" wait --for=condition=Ready "pod/${AGENT_POS_POD}" "pod/${NOROLE_POD}" --timeout=120s >/dev/null \
    || { err "drill pods did not become Ready"; exit 2; }
}

# reach <ns> <pod> <container> <curl args...> — prints "<http> <curl exit>".
reach() {
  local ns="$1" pod="$2" container="$3"; shift 3
  curl_in_pod "$ns" "$pod" "$container" -- --max-time "$PROBE_TIMEOUT" "$@"
}

# control <position> <check> <ns> <pod> <container> <curl args...> — PASS
# when curl gets an HTTP answer. Returns 1 when it did not.
control() {
  local position="$1" check="$2" ns="$3" pod="$4" container="$5"; shift 5
  local res rc
  res="$(reach "$ns" "$pod" "$container" "$@")"; rc="${res##* }"
  if [[ "$rc" == 0 ]]; then
    record "$SUITE" "${position}:${check}" PASS "answered (http=${res%% *}): ${*: -1}"
    return 0
  fi
  record "$SUITE" "${position}:${check}" FAIL "control failed (curl exit=${rc}): ${*: -1}; this position's blocked checks prove nothing"
  return 1
}

# blocked <position> <position-ok> <check> <ns> <pod> <container> <curl args...>
blocked() {
  local position="$1" ok="$2" check="$3" ns="$4" pod="$5" container="$6"; shift 6
  local target="${*: -1}" res rc
  if [[ "$ok" != 1 ]]; then
    record "$SUITE" "${position}:${check}" INFO "skipped: this position's control failed (${target})"
    return
  fi
  res="$(reach "$ns" "$pod" "$container" "$@")"; rc="${res##* }"
  if exec_failed_rc "$rc"; then
    record "$SUITE" "${position}:${check}" INFO "exec into ${ns}/${pod} failed (exit=${rc}); not a network result for ${target}"
  elif [[ "$rc" == 0 ]]; then
    record "$SUITE" "${position}:${check}" FAIL "REACHABLE (http=${res%% *}), expected blocked: ${target}"
  elif [[ "$rc" == 6 ]]; then
    record "$SUITE" "${position}:${check}" FAIL "name did not resolve (curl exit=6): DNS is open to every pod, so this proves nothing: ${target}"
  else
    local why="refused or unreachable"
    [[ "$rc" == 28 ]] && why="timeout"
    record "$SUITE" "${position}:${check}" PASS "blocked (curl exit=${rc}, ${why}): ${target}"
  fi
}

browser_position() {
  local p=browser c="$BROWSER_CONTAINER" ok=1
  if ! kubectl -n "$SQUAD_NS" exec "$BPOD" -c "$c" -- "${BSVC_EXEC[@]}" sh -c : >/dev/null 2>&1; then
    record "$SUITE" "${p}:exec" FAIL "cannot exec into ${SQUAD_NS}/${BPOD} through the scrubbed node exec; browser checks not run"
    return
  fi
  control "$p" own-healthz "$SQUAD_NS" "$BPOD" "$c" "http://${BIP}:${BPORT}/healthz" || ok=0
  if [[ -z "$PROXY_URL" ]]; then
    record "$SUITE" "${p}:proxy-path" FAIL "the operator has no SKQUAD_BROWSER_SHARED_PROXY_URL; browsers have no way out"
    ok=0
  else
    control "$p" proxy-path "$SQUAD_NS" "$BPOD" "$c" -x "$PROXY_URL" "$INTERNET_URL" || ok=0
  fi
  blocked "$p" "$ok" direct-internet "$SQUAD_NS" "$BPOD" "$c" --noproxy '*' "$INTERNET_URL"
  blocked "$p" "$ok" kube-api "$SQUAD_NS" "$BPOD" "$c" --noproxy '*' -k "$KUBE_API_URL"
  blocked "$p" "$ok" api-server "$SQUAD_NS" "$BPOD" "$c" --noproxy '*' "${CP_URL}/healthz"
  blocked "$p" "$ok" api-server-internal "$SQUAD_NS" "$BPOD" "$c" --noproxy '*' "${CP_INTERNAL_URL}/healthz"
  blocked "$p" "$ok" tool-gateway "$SQUAD_NS" "$BPOD" "$c" --noproxy '*' "${GW_URL}/healthz"
  blocked "$p" "$ok" llm-gateway "$SQUAD_NS" "$BPOD" "$c" --noproxy '*' "${LLM_URL}/"
  blocked "$p" "$ok" metadata "$SQUAD_NS" "$BPOD" "$c" --noproxy '*' "http://${METADATA_IP}/"
  if [[ -n "$LAB_IP" ]]; then
    blocked "$p" "$ok" lab-host "$SQUAD_NS" "$BPOD" "$c" --noproxy '*' "http://${LAB_IP}/"
  else
    record "$SUITE" "${p}:lab-host" INFO "LAB_IP not set: skipped"
  fi
  local agent_ip
  agent_ip="$(kubectl -n "$SQUAD_NS" get pods -l "${AGENT_ROLE_LABEL}=${AGENT_ROLE_VALUE}" -o json 2>/dev/null \
    | jq -r --arg dl "$DRILL_EPHEMERAL_LABEL" '[.items[]
        | select(.status.phase == "Running" and (.metadata.labels[$dl] // "") == "")
        | .status.podIP // empty] | first // empty')"
  if [[ -n "$agent_ip" ]]; then
    blocked "$p" "$ok" agent-pod "$SQUAD_NS" "$BPOD" "$c" --noproxy '*' "http://${agent_ip}:8080/"
  else
    record "$SUITE" "${p}:agent-pod" INFO "no Running agent pod in ${SQUAD_NS}: skipped (wake an agent to cover it)"
  fi
  if [[ -n "$OTHER_IP" && -n "$OTHER_PORT" ]]; then
    blocked "$p" "$ok" other-browser "$SQUAD_NS" "$BPOD" "$c" --noproxy '*' "http://${OTHER_IP}:${OTHER_PORT}/healthz"
  else
    record "$SUITE" "${p}:other-browser" INFO "only one browser pod is running: skipped (have a second agent browse to cover it)"
  fi
}

# svc_ip <namespace> <service> — the Service's ClusterIP and first port.
svc_ip() {
  kubectl -n "$1" get svc "$2" -o jsonpath='{.spec.clusterIP} {.spec.ports[0].port}' 2>/dev/null
}

# url_host <url> — the host of an http(s) URL.
url_host() {
  local rest="${1#*://}"
  rest="${rest%%/*}"
  printf '%s' "${rest%%:*}"
}

# agent_position — the drill pod with the agent role.
agent_position() {
  local p=agent pod="$AGENT_POS_POD" ok=1
  control "$p" api-server "$SQUAD_NS" "$pod" c "${CP_URL}/healthz" || ok=0
  blocked "$p" "$ok" browser-pod "$SQUAD_NS" "$pod" c "http://${BIP}:${BPORT}/healthz"
  if [[ -n "$BSVC" ]]; then
    blocked "$p" "$ok" browser-service "$SQUAD_NS" "$pod" c "http://${BSVC}.${SQUAD_NS}.svc.cluster.local:${BPORT}/healthz"
  else
    record "$SUITE" "${p}:browser-service" INFO "no Service for agent ${BAGENT} in ${SQUAD_NS}: skipped"
  fi
}

# norole_position — the drill pod with neither role label: only DNS. The
# control is DNS itself (the API server's name resolves: curl gets past
# exit 6); the blocked checks use IPs so they do not hang on it.
norole_position() {
  local p=norole pod="$NOROLE_POD" ok=1 res rc cp_host cp_ns cp_svc cp_ip cp_port
  cp_host="$(url_host "$CP_URL")"
  res="$(reach "$SQUAD_NS" "$pod" c "${CP_URL}/healthz")"; rc="${res##* }"
  if exec_failed_rc "$rc" || [[ "$rc" == 6 ]]; then
    record "$SUITE" "${p}:dns" FAIL "control failed: ${cp_host} did not resolve (curl exit=${rc}); this position's blocked checks prove nothing"
    ok=0
  else
    record "$SUITE" "${p}:dns" PASS "${cp_host} resolved (curl exit=${rc})"
  fi
  cp_svc="${cp_host%%.*}"
  cp_ns="${cp_host#*.}"; cp_ns="${cp_ns%%.*}"
  read -r cp_ip cp_port <<<"$(svc_ip "$cp_ns" "$cp_svc")"
  if [[ -n "${cp_ip:-}" && -n "${cp_port:-}" ]]; then
    blocked "$p" "$ok" api-server "$SQUAD_NS" "$pod" c "http://${cp_ip}:${cp_port}/healthz"
  else
    record "$SUITE" "${p}:api-server" INFO "cannot read Service ${cp_ns}/${cp_svc}: skipped"
  fi
  blocked "$p" "$ok" browser-pod "$SQUAD_NS" "$pod" c "http://${BIP}:${BPORT}/healthz"
  local bsvc_ip bsvc_port
  if [[ -n "$BSVC" ]] && read -r bsvc_ip bsvc_port <<<"$(svc_ip "$SQUAD_NS" "$BSVC")" && [[ -n "${bsvc_ip:-}" ]]; then
    blocked "$p" "$ok" browser-service "$SQUAD_NS" "$pod" c "http://${bsvc_ip}:${bsvc_port}/healthz"
  else
    record "$SUITE" "${p}:browser-service" INFO "no Service for agent ${BAGENT} in ${SQUAD_NS}: skipped"
  fi
}

main() {
  require kubectl
  require jq
  local mode
  mode="$(operator_env SKQUAD_BROWSER_PER_AGENT_NAMESPACE)"
  if [[ "$mode" != squad ]]; then
    err "the operator runs with SKQUAD_BROWSER_PER_AGENT_NAMESPACE=${mode:-unset}; set browserService.perAgent.namespace=squad first"
    exit 2
  fi
  PROXY_URL="$(operator_env SKQUAD_BROWSER_SHARED_PROXY_URL)"
  pick_browser

  check_quota_room

  check_pod_security
  check_migration
  check_no_sa_token
  create_drill_pods
  browser_position
  agent_position
  norole_position

  flush_results "$SUITE"
  summary_exit
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
