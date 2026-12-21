#!/usr/bin/env bash

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
VPP_DIR=${VPP_DIR:-}
VPP_BIN=${VPP_BIN:-}
VPPCTL=${VPPCTL:-}

if [[ -n "${VPP_DIR}" ]]; then
  VPP_BIN=${VPP_BIN:-"${VPP_DIR}/build-root/install-vpp-native/vpp/bin/vpp"}
  VPPCTL=${VPPCTL:-"${VPP_DIR}/build-root/install-vpp-native/vpp/bin/vppctl"}
fi

print_error() {
  echo "ERROR: $*" >&2
}

if [[ -z "${VPP_BIN}" || -z "${VPPCTL}" ]]; then
  print_error "set VPP_DIR to a VPP source tree or provide both VPP_BIN and VPPCTL"
  exit 1
fi
if [[ -n "${VPP_DIR}" && ! -x "${VPP_BIN}" ]]; then
  echo "VPP release image not found; building it with make -C ${VPP_DIR} build-release"
  if ! make -C "${VPP_DIR}" build-release; then
    print_error "failed to build the VPP release image in ${VPP_DIR}"
    exit 1
  fi
fi
if [[ ! -x "${VPP_BIN}" ]]; then
  print_error "VPP release image was not produced at ${VPP_BIN}"
  exit 1
fi
if [[ ! -x "${VPPCTL}" ]]; then
  print_error "vppctl was not produced at ${VPPCTL}"
  exit 1
fi
if ! command -v fusermount >/dev/null; then
  print_error "fusermount is required. On Ubuntu, install it with:"
  print_error "  sudo apt-get update && sudo apt-get install -y fuse"
  exit 1
fi
if [[ "$(id -u)" -ne 0 ]] &&
  ! grep -Eq '^[[:space:]]*user_allow_other([[:space:]]|$)' /etc/fuse.conf 2>/dev/null; then
  print_error "FUSE user_allow_other must be enabled for this test or the test must run as root"
  exit 1
fi

test_dir="${TMPDIR:-/tmp}/test-stats-fs.$(date -u +%Y_%m_%d_%H%M%S_UTC)"
if ! mkdir "${test_dir}"; then
  print_error "failed to create ${test_dir}"
  exit 1
fi
echo "test artifacts: ${test_dir}"
VPP_STATS_FS_BIN="${test_dir}/stats_fs"
echo "building stats_fs in ${test_dir}"
if ! (cd "${SCRIPT_DIR}" && go build -o "${VPP_STATS_FS_BIN}" .); then
  print_error "failed to build stats_fs in ${SCRIPT_DIR}"
  exit 1
fi
if [[ ! -x "${VPP_STATS_FS_BIN}" ]]; then
  print_error "stats_fs binary was not produced at ${VPP_STATS_FS_BIN}"
  exit 1
fi
vpp_pidfile="/run/vpp/stats-fs-test-${$}.pid"
vpp_pid=
stats_pid=
mounted=
test_passed=0
keep_test_dir=0
case "${DEBUG_STATS_FS:-}" in
  y|Y|yes|YES)
    keep_test_dir=1
    ;;
esac

cleanup() {
  set +e
  if [[ -n "${mounted}" ]]; then
    fusermount -u "${test_dir}/mount"
  fi
  if [[ -n "${stats_pid}" ]] && kill -0 "${stats_pid}" 2>/dev/null; then
    kill "${stats_pid}"
    wait "${stats_pid}"
  fi
  if [[ -n "${vpp_pid}" ]] && kill -0 "${vpp_pid}" 2>/dev/null; then
    kill "${vpp_pid}"
    wait "${vpp_pid}"
  fi
  rm -f "${vpp_pidfile}"
  if [[ "${test_passed}" -eq 0 ]]; then
    print_error "test artifacts preserved in ${test_dir}"
  elif [[ "${keep_test_dir}" -eq 1 ]]; then
    echo "test artifacts preserved in ${test_dir}" >&2
  else
    rm -rf "${test_dir}"
  fi
}
trap cleanup EXIT

cat > "${test_dir}/vpp.conf" <<EOF
unix {
  nodaemon
  nosyslog
  log ${test_dir}/vpp.log
  cli-listen ${test_dir}/cli.sock
  cli-no-pager
  pidfile ${vpp_pidfile}
}
socksvr {
  socket-name ${test_dir}/api.sock
}
api-segment {
  prefix test-stats-fs
}
statseg {
  socket-name ${test_dir}/stats.sock
  per-node-counters on
  update-interval 0.05
}
plugins {
  plugin dpdk_plugin.so { disable }
}
EOF

cat > "${test_dir}/vpp.cli" <<'EOF'
create loopback interface
set interface state loop0 up
set interface ip address loop0 192.0.2.1/24
create packet-generator interface pg0
packet-generator new name test-stats-fs source pg0 limit 1000 node ethernet-input data { IP4: 1.2.3 -> 4.5.6 UDP: 1.1.1.1 -> 2.2.2.2 UDP: 1234 -> 1234 incrementing 30 }
trace add pg-input 10
packet-generator enable-stream test-stats-fs
EOF

mkdir "${test_dir}/mount"
"${VPP_BIN}" -c "${test_dir}/vpp.conf" \
  1>"${test_dir}/vpp_stdout.log" \
  2>"${test_dir}/vpp_stderr.log" &
vpp_pid=$!

for _ in $(seq 1 100); do
  if [[ -S "${test_dir}/stats.sock" && -S "${test_dir}/cli.sock" ]]; then
    break
  fi
  if ! kill -0 "${vpp_pid}" 2>/dev/null; then
    sed 's/^/ERROR: /' "${test_dir}/vpp.log" >&2
    exit 1
  fi
  sleep 0.1
done
[[ -S "${test_dir}/stats.sock" && -S "${test_dir}/cli.sock" ]] || {
  sed 's/^/ERROR: /' "${test_dir}/vpp.log" >&2
  print_error "VPP stats and CLI sockets did not become ready"
  exit 1
}
"${VPPCTL}" -s "${test_dir}/cli.sock" exec "${test_dir}/vpp.cli" \
  >>"${test_dir}/vpp_stdout.log" 2>>"${test_dir}/vpp_stderr.log"
sleep 1
cli_interfaces=$("${VPPCTL}" -s "${test_dir}/cli.sock" show interface | tr -d '\r')
printf '%s\n' "${cli_interfaces}" >>"${test_dir}/vpp_stdout.log"
"${VPPCTL}" -s "${test_dir}/cli.sock" show runtime >>"${test_dir}/vpp_stdout.log"
"${VPPCTL}" -s "${test_dir}/cli.sock" show errors >>"${test_dir}/vpp_stdout.log"
"${VPPCTL}" -s "${test_dir}/cli.sock" show statistics segment >>"${test_dir}/vpp_stdout.log"
"${VPPCTL}" -s "${test_dir}/cli.sock" show node counters >>"${test_dir}/vpp_stdout.log"
"${VPPCTL}" -s "${test_dir}/cli.sock" show trace >>"${test_dir}/vpp_stdout.log"

"${VPP_STATS_FS_BIN}" -socket "${test_dir}/stats.sock" "${test_dir}/mount" &
stats_pid=$!

for _ in $(seq 1 100); do
  if mountpoint -q "${test_dir}/mount"; then
    mounted=1
    break
  fi
  if ! kill -0 "${stats_pid}" 2>/dev/null; then
    print_error "stats_fs exited before mounting ${test_dir}/mount"
    exit 1
  fi
  sleep 0.1
done
[[ -n "${mounted}" ]] || {
  print_error "stats_fs did not mount ${test_dir}/mount"
  exit 1
}

counter="${test_dir}/mount/if/names"
[[ -f "${counter}" ]] || {
  print_error "stats filesystem did not expose ${counter#"${test_dir}/mount"}"
  exit 1
}
counter_content=$(cat "${counter}")
[[ -n "${counter_content}" ]] || {
  print_error "stats counter is empty: ${counter#"${test_dir}/mount"}"
  exit 1
}

echo "read stats counter: ${counter}"

# Interface "<index> <name>" pairs must match between the CLI and the filesystem.
cli_names=$(awk '$2 ~ /^[0-9]+$/ && $3 ~ /^(up|down)$/ {print $2, $1}' <<<"${cli_interfaces}" | sort -n)
fs_names=$(awk 'NR > 1 {print $1, $2}' <<<"${counter_content}" | sort -n)
if [[ -z "${cli_names}" || "${cli_names}" != "${fs_names}" ]]; then
  print_error "interface names differ between the CLI and ${counter#"${test_dir}/mount"}"
  print_error "CLI:        $(tr '\n' ';' <<<"${cli_names}")"
  print_error "filesystem: $(tr '\n' ';' <<<"${fs_names}")"
  exit 1
fi
echo "interface names match: $(awk '{print $2}' <<<"${cli_names}" | paste -sd, - | sed 's/,/, /g')"

# Per-interface rx "<index> <packets> <bytes>" must match; the stream has
# finished, so the counters are stable.
cli_rx=$(awk '
  /^[^ ]/ { idx = $2 }
  /rx packets/ { pkts[idx] = $NF }
  /rx bytes/ { bytes[idx] = $NF }
  END { for (i in pkts) print i, pkts[i], bytes[i] }
' <<<"${cli_interfaces}" | sort -n)
fs_rx_file="${test_dir}/mount/if/rx"
[[ -f "${fs_rx_file}" ]] || {
  print_error "stats filesystem did not expose ${fs_rx_file#"${test_dir}/mount"}"
  exit 1
}
fs_rx=$(awk 'NR > 1 { p[$2] += $3; b[$2] += $4 }
  END { for (i in p) if (p[i] > 0) print i, p[i], b[i] }' "${fs_rx_file}" | sort -n)
if [[ -z "${cli_rx}" || "${cli_rx}" != "${fs_rx}" ]]; then
  print_error "rx counters differ between the CLI and ${fs_rx_file#"${test_dir}/mount"}"
  print_error "CLI:        $(tr '\n' ';' <<<"${cli_rx}")"
  print_error "filesystem: $(tr '\n' ';' <<<"${fs_rx}")"
  exit 1
fi
echo "rx counters match: $(awk '{printf "%sif index %s: %s pkts, %s bytes", (NR > 1 ? "; " : ""), $1, $2, $3}' <<<"${cli_rx}")"
test_passed=1
