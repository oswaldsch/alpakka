#!/usr/bin/env bash
set -euo pipefail

REPO_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
USER="${USER:-$(id -un)}"

if [[ -t 1 ]]; then
	C_BOLD=$'\033[1m'; C_RED=$'\033[31m'; C_YELLOW=$'\033[33m'
	C_GREEN=$'\033[32m'; C_DIM=$'\033[2m'; C_OFF=$'\033[0m'
else
	C_BOLD=''; C_RED=''; C_YELLOW=''; C_GREEN=''; C_DIM=''; C_OFF=''
fi

step() { printf '%s==>%s %s\n' "$C_BOLD" "$C_OFF" "$*"; }
info() { printf '    %s\n' "$*"; }
warn() { printf '%swarning:%s %s\n' "$C_YELLOW" "$C_OFF" "$*" >&2; }
die()  { printf '%serror:%s %s\n' "$C_RED" "$C_OFF" "$*" >&2; exit 1; }

run() {
	if (( DRY_RUN )); then
		printf '%s    would run: %s%s\n' "$C_DIM" "$*" "$C_OFF"
		return 0
	fi
	"$@"
}

SCOPE=user
PREFIX=''
CONFIG_PATH=''
LISTEN=''
MODELS_ROOT=''
LIB_DIR=''
BACKEND=''
SERVICE_USER=''
DO_BUILD=1
DO_START=1
FORCE_CONFIG=0
CHECK_LLAMA=1
UNINSTALL=0
PURGE=0
DRY_RUN=0

usage() {
	cat <<'USAGE'
setup.sh: build alpakka and install it as a systemd service.

Options:
  --user               install for the current user (default)
                       binary in ~/.local/bin, config in ~/.config/alpakka,
                       unit in ~/.config/systemd/user
  --system             install system-wide (uses sudo when not root)
                       binary in /usr/local/bin, config in /etc/alpakka,
                       unit in /etc/systemd/system
  --prefix DIR         directory to install the binary into
  --config PATH        config file to write and point the unit at
  --listen ADDR        listen address, e.g. 127.0.0.1:11435
  --models DIR         GGUF model directory (default: ~/models of the service user)
  --lib-dir DIR        directory holding llama-server (default: autodetected)
  --backend NAME       ggml backend subdirectory, e.g. rocm_v7_2, vulkan
  --service-user USER  user the system service runs as (default: invoking user)
  --force-config       overwrite an existing config (the old one is backed up)
  --skip-llama-check   don't check that llama-server has the flags alpakka uses
  --no-build           install the ./alpakka binary already in the repo
  --no-start           install everything but don't enable or start the service
  --uninstall          stop and remove the service and the installed binary
  --purge              with --uninstall, also delete the config
  --dry-run            print what would be done, change nothing
  -h, --help           this text
USAGE
}

while (( $# )); do
	case "$1" in
		--user)          SCOPE=user ;;
		--system)        SCOPE=system ;;
		--prefix)        PREFIX="${2:?--prefix needs a directory}"; shift ;;
		--config)        CONFIG_PATH="${2:?--config needs a path}"; shift ;;
		--listen)        LISTEN="${2:?--listen needs an address}"; shift ;;
		--models)        MODELS_ROOT="${2:?--models needs a directory}"; shift ;;
		--lib-dir)       LIB_DIR="${2:?--lib-dir needs a directory}"; shift ;;
		--backend)       BACKEND="${2:?--backend needs a name}"; shift ;;
		--service-user)  SERVICE_USER="${2:?--service-user needs a name}"; shift ;;
		--force-config)  FORCE_CONFIG=1 ;;
		--skip-llama-check) CHECK_LLAMA=0 ;;
		--no-build)      DO_BUILD=0 ;;
		--no-start)      DO_START=0 ;;
		--uninstall)     UNINSTALL=1 ;;
		--purge)         PURGE=1 ;;
		--dry-run)       DRY_RUN=1 ;;
		-h|--help)       usage; exit 0 ;;
		*)               usage >&2; die "unknown option: $1" ;;
	esac
	shift
done

if [[ ! -f $REPO_DIR/go.mod && -x $REPO_DIR/alpakka ]]; then
	DO_BUILD=0
fi

command -v systemctl >/dev/null || die "systemd is required (systemctl not found)"

if [[ $SCOPE == system ]]; then
	if (( EUID == 0 )); then
		SUDO=()
	elif command -v sudo >/dev/null; then
		SUDO=(sudo)
	else
		die "--system needs root and sudo is not installed"
	fi
	SYSTEMCTL=("${SUDO[@]}" systemctl)
	UNIT_DIR=/etc/systemd/system
	: "${PREFIX:=/usr/local/bin}"
	: "${CONFIG_PATH:=/etc/alpakka/config.toml}"
	: "${SERVICE_USER:=${SUDO_USER:-$USER}}"
	JOURNAL="journalctl"
else
	SUDO=()
	SYSTEMCTL=(systemctl --user)
	UNIT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
	: "${PREFIX:=$HOME/.local/bin}"
	: "${CONFIG_PATH:=${XDG_CONFIG_HOME:-$HOME/.config}/alpakka/config.toml}"
	SERVICE_USER="$USER"
	JOURNAL="journalctl --user"
	[[ -n ${DBUS_SESSION_BUS_ADDRESS:-} || -n ${XDG_RUNTIME_DIR:-} ]] ||
		warn "no user session bus, systemctl --user may not work from here"
fi

UNIT_PATH="$UNIT_DIR/alpakka.service"
BIN_PATH="$PREFIX/alpakka"

if (( UNINSTALL )); then
	step "Removing the alpakka service"
	run "${SYSTEMCTL[@]}" disable --now alpakka.service 2>/dev/null || true
	[[ -e $UNIT_PATH ]] && run "${SUDO[@]}" rm -f "$UNIT_PATH"
	run "${SYSTEMCTL[@]}" daemon-reload
	[[ -e $BIN_PATH ]] && run "${SUDO[@]}" rm -f "$BIN_PATH"
	if (( PURGE )) && [[ -e $CONFIG_PATH ]]; then
		run "${SUDO[@]}" rm -f "$CONFIG_PATH"
		info "removed $CONFIG_PATH"
	elif [[ -e $CONFIG_PATH ]]; then
		info "kept $CONFIG_PATH (use --purge to remove it)"
	fi
	step "Done."
	exit 0
fi

if (( DO_START && ! DRY_RUN )); then
	command -v curl >/dev/null || die "curl is required to check that the service came up"
fi

LIB_DIR_CANDIDATES=(
	/usr/local/lib/llama.cpp /opt/llama.cpp/bin /usr/local/bin
	"$HOME"/llama.cpp/build*/bin
	"$HOME"/{src,code,git,projects,dev}/llama.cpp/build*/bin
)

detect_lib_dir() {
	local c p
	for c in "${LIB_DIR_CANDIDATES[@]}"; do
		[[ -x $c/llama-server ]] && { printf '%s\n' "$c"; return 0; }
	done
	if p="$(command -v llama-server 2>/dev/null)"; then
		p="$(readlink -f "$p")"
		printf '%s\n' "$(dirname "$p")"
		return 0
	fi
	return 1
}

# ggml loads its backend libraries from the working directory, and llama-server silently runs on CPU without them
detect_backend() {
	local lib="$1" d name avail=() pref=()
	for d in "$lib"/*/; do
		[[ -d $d ]] || continue
		name="$(basename "$d")"
		compgen -G "$d/libggml-*.so*" >/dev/null 2>&1 && avail+=("$name")
	done
	if (( ! ${#avail[@]} )); then
		printf '.\n'
		return 0
	fi

	if [[ -e /dev/kfd ]]; then
		pref=(rocm hip)
	elif [[ -e /dev/nvidia0 ]] || command -v nvidia-smi >/dev/null 2>&1; then
		pref=(cuda)
	fi
	pref+=(vulkan cpu)

	local want match
	for want in "${pref[@]}"; do
		match="$(printf '%s\n' "${avail[@]}" | grep -i "^${want}" | sort -V | tail -n1 || true)"
		[[ -n $match ]] && { printf '%s\n' "$match"; return 0; }
	done
	printf '%s\n' "${avail[0]}"
}

toml_str() {
	local s="${1//\\/\\\\}"
	printf '"%s"' "${s//\"/\\\"}"
}

CAN_CHECK=1
if [[ $SERVICE_USER == "$USER" ]]; then
	AS_USER=()
elif (( EUID == 0 )) && command -v runuser >/dev/null; then
	AS_USER=(runuser -u "$SERVICE_USER" --)
elif command -v sudo >/dev/null; then
	AS_USER=(sudo -u "$SERVICE_USER" --)
else
	AS_USER=()
	CAN_CHECK=0
fi

readable_as() {
	local path="$1" args=(-r "$1")
	(( CAN_CHECK )) || return 0
	[[ -d $path ]] && args+=(-a -x "$path")
	if (( ${#AS_USER[@]} )); then
		"${AS_USER[@]}" test "${args[@]}" 2>/dev/null
	else
		test "${args[@]}"
	fi
}

step "Looking for the pieces"

if [[ -z $LIB_DIR ]]; then
	LIB_DIR="$(detect_lib_dir)" || die \
"no llama-server found.

Looked in /usr/local/lib/llama.cpp, /opt/llama.cpp/bin, /usr/local/bin,
~/llama.cpp/build*/bin and on PATH. alpakka needs llama-server from llama.cpp,
recent enough for --fit and --spec-type. Point at the directory holding it:

    ./setup.sh --lib-dir ~/path/to/llama.cpp/build/bin"
fi
[[ -x $LIB_DIR/llama-server ]] || die "no executable llama-server in $LIB_DIR"
# systemd starts the service in another working directory, so a relative lib_dir breaks
LIB_DIR="$(realpath "$LIB_DIR")"
info "llama-server:  $LIB_DIR/llama-server"

if [[ -z $BACKEND ]]; then
	BACKEND="$(detect_backend "$LIB_DIR")"
fi
[[ -d $LIB_DIR/$BACKEND ]] || die "backend directory $LIB_DIR/$BACKEND does not exist"
info "backend:       $BACKEND"

if (( CHECK_LLAMA )); then
	llama_help="$(timeout 20 "$LIB_DIR/llama-server" --help 2>&1 || true)"
	if [[ -z $llama_help ]]; then
		die "$LIB_DIR/llama-server printed nothing for --help, so it would not run.
Check it by hand, or pass --skip-llama-check to install anyway."
	fi
	missing=()
	for flag in --fit --spec-type --jinja --no-webui --no-mmproj; do
		grep -q -- "$flag" <<<"$llama_help" || missing+=("$flag")
	done
	# older builds take --flash-attn as a plain switch and reject the on/off/auto value alpakka passes
	if ! grep -- '--flash-attn' <<<"$llama_help" | grep -qE 'on|off|auto'; then
		missing+=('--flash-attn on|off|auto')
	fi
	if (( ${#missing[@]} )); then
		die "$LIB_DIR/llama-server is too old for alpakka.

It does not support: ${missing[*]}

alpakka passes these on every load, so this build would reject every request.
Update llama.cpp, or pass --skip-llama-check to install against it anyway."
	fi
	info "flags:         --fit, --spec-type and --flash-attn on/off/auto present"
	moe_missing=()
	for flag in --n-cpu-moe --override-tensor; do
		grep -q -- "$flag" <<<"$llama_help" || moe_missing+=("$flag")
	done
	if (( ${#moe_missing[@]} )); then
		info "moe offload:   ${moe_missing[*]} absent (num_cpu_moe/override_tensor unavailable)"
	else
		info "moe offload:   --n-cpu-moe and --override-tensor present"
	fi
fi

if [[ -z $MODELS_ROOT ]]; then
	MODELS_ROOT="$(getent passwd "$SERVICE_USER" | cut -d: -f6)/models"
fi
info "model root:    $MODELS_ROOT"

if (( ! CAN_CHECK )); then
	info "can't act as $SERVICE_USER without sudo, skipping the access checks"
fi

if [[ ! -d $MODELS_ROOT ]]; then
	run "${SUDO[@]}" install -d -m 0755 -o "$SERVICE_USER" "$MODELS_ROOT"
	info "created $MODELS_ROOT, add models with: alpakka pull <ref>"
elif ! readable_as "$MODELS_ROOT"; then
	warn "$SERVICE_USER can't read $MODELS_ROOT, so the service will serve no models.
    Grant read access, for example:
        sudo setfacl -R -m u:$SERVICE_USER:rX $MODELS_ROOT
        sudo setfacl -d -m u:$SERVICE_USER:rX $MODELS_ROOT"
fi

# a service that can't open the gpu device nodes still starts, on CPU, without an error
for dev in /dev/kfd /dev/dri/renderD*; do
	[[ -e $dev ]] || continue
	if ! readable_as "$dev"; then
		warn "$SERVICE_USER can't open $dev, so llama-server would fall back to CPU.
    Add them to the device's group and log back in:
        sudo usermod -aG render,video $SERVICE_USER"
		break
	fi
done
for dev in /dev/nvidiactl /dev/nvidia0; do
	[[ -e $dev ]] || continue
	if ! readable_as "$dev"; then
		warn "$SERVICE_USER can't open $dev, so llama-server would fall back to CPU.
    Check the permissions on /dev/nvidia* (the driver normally makes them 0666)."
		break
	fi
done

if (( DO_BUILD )); then
	command -v go >/dev/null || die "go toolchain not found, install Go or pass --no-build"
	step "Building alpakka"
	run env -C "$REPO_DIR" go build -o "$REPO_DIR/alpakka" ./cmd/alpakka
else
	[[ -x $REPO_DIR/alpakka ]] || die "--no-build given but $REPO_DIR/alpakka is not there"
	step "Using the existing $REPO_DIR/alpakka"
fi

step "Installing the binary"
run "${SUDO[@]}" install -d -m 0755 "$PREFIX"
run "${SUDO[@]}" install -m 0755 "$REPO_DIR/alpakka" "$BIN_PATH"
info "$BIN_PATH"

case ":$PATH:" in
	*":$PREFIX:"*) ;;
	*) warn "$PREFIX is not on your PATH, add it to your shell profile to run alpakka by name" ;;
esac

step "Writing the config"
CONFIG_DIR="$(dirname "$CONFIG_PATH")"
run "${SUDO[@]}" install -d -m 0755 "$CONFIG_DIR"

write_config() {
	local tmp
	tmp="$(mktemp)"
	cat >"$tmp" <<TOML
# alpakka config, written by setup.sh on $(date -Iseconds). Yours to edit.
# config.example.toml in the repo documents every key.

[server]
listen = $(toml_str "$LISTEN")

[store]
roots = [$(toml_str "$MODELS_ROOT")]

[llama]
lib_dir = $(toml_str "$LIB_DIR")
backend = $(toml_str "$BACKEND")

[defaults]
num_ctx = 32768
cache_type_k = "q8_0"
cache_type_v = "q8_0"
flash_attn = "on"
keep_alive = "5m"

# Per-model profiles hold the settings ollama can't express. Name the section
# after the model as 'alpakka list' shows it.
#
# [models."qwen3.8-27b:q3-k-xl"]
# spec_type = "draft-mtp"        # MTP speculative decoding
# spec_draft_n_max = 2
# reasoning_effort = "low"
# projector = false              # the vision projector costs VRAM even unused
TOML
	run "${SUDO[@]}" install -m 0644 "$tmp" "$CONFIG_PATH"
	rm -f "$tmp"
}

if [[ -e $CONFIG_PATH ]] && (( ! FORCE_CONFIG )); then
	info "keeping the existing $CONFIG_PATH (--force-config replaces it)"
	if [[ -r $CONFIG_PATH ]]; then
		existing_listen="$(sed -n 's/^[[:space:]]*listen[[:space:]]*=[[:space:]]*"\(.*\)".*/\1/p' "$CONFIG_PATH" | head -n1)"
		if [[ -n $existing_listen ]]; then
			if [[ -n $LISTEN && $LISTEN != "$existing_listen" ]]; then
				warn "$CONFIG_PATH keeps listen = \"$existing_listen\", not $LISTEN, pass --force-config to replace it"
			fi
			LISTEN="$existing_listen"
		fi
		existing_lib_dir="$(sed -n 's/^[[:space:]]*lib_dir[[:space:]]*=[[:space:]]*"\(.*\)".*/\1/p' "$CONFIG_PATH" | head -n1)"
		if [[ -n $existing_lib_dir && $existing_lib_dir != "$LIB_DIR" ]]; then
			warn "$CONFIG_PATH keeps lib_dir = \"$existing_lib_dir\", not $LIB_DIR, pass --force-config to replace it"
		fi
	fi
	: "${LISTEN:=127.0.0.1:11435}"
else
	: "${LISTEN:=127.0.0.1:11435}"
	if [[ -e $CONFIG_PATH ]]; then
		run "${SUDO[@]}" cp -a "$CONFIG_PATH" "$CONFIG_PATH.bak"
		info "backed up the old config to $CONFIG_PATH.bak"
	fi
	write_config
	info "$CONFIG_PATH"
fi
info "listening on $LISTEN"

if [[ $LISTEN == *:11434 ]] && systemctl is-active --quiet ollama.service 2>/dev/null; then
	warn "ollama.service is running and holds port 11434, stop it (sudo systemctl disable --now ollama) or pick another --listen"
fi

step "Installing the systemd unit"

unit_common() {
	cat <<UNIT
[Unit]
Description=alpakka, an ollama-compatible model server on llama-server
Documentation=https://github.com/oswaldsch/alpakka
After=network-online.target
Wants=network-online.target

[Service]
Type=exec
ExecStart=$BIN_PATH -config $CONFIG_PATH
Restart=on-failure
RestartSec=2
KillMode=mixed
TimeoutStopSec=30
UNIT
}

TMP_UNIT="$(mktemp)"
if [[ $SCOPE == system ]]; then
	# systemd refuses to start a unit whose SupplementaryGroups names a missing group
	gpu_groups=()
	for g in render video; do
		getent group "$g" >/dev/null && gpu_groups+=("$g")
	done
	{
		unit_common
		printf 'User=%s\n' "$SERVICE_USER"
		if (( ${#gpu_groups[@]} )); then
			printf 'SupplementaryGroups=%s\n' "${gpu_groups[*]}"
		fi
		cat <<'UNIT'
NoNewPrivileges=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
UNIT
	} >"$TMP_UNIT"
else
	{
		unit_common
		cat <<'UNIT'

[Install]
WantedBy=default.target
UNIT
	} >"$TMP_UNIT"
fi

run "${SUDO[@]}" install -d -m 0755 "$UNIT_DIR"
run "${SUDO[@]}" install -m 0644 "$TMP_UNIT" "$UNIT_PATH"
info "$UNIT_PATH"
if (( DRY_RUN )); then
	while IFS= read -r line; do
		printf '%s    | %s%s\n' "$C_DIM" "$line" "$C_OFF"
	done <"$TMP_UNIT"
fi
rm -f "$TMP_UNIT"

run "${SYSTEMCTL[@]}" daemon-reload

if (( ! DO_START )); then
	step "Installed, not started (--no-start)."
	info "start it with: ${SYSTEMCTL[*]} enable --now alpakka"
	exit 0
fi

# systemd stops user services when the last session ends unless lingering is on
if [[ $SCOPE == user ]] && command -v loginctl >/dev/null; then
	if [[ "$(loginctl show-user "$USER" -p Linger --value 2>/dev/null)" != yes ]]; then
		if ! run loginctl enable-linger "$USER" 2>/dev/null; then
			warn "could not enable lingering, the service will stop when you log out.
    Fix with: sudo loginctl enable-linger $USER"
		fi
	fi
fi

step "Starting alpakka"
run "${SYSTEMCTL[@]}" enable alpakka.service
# systemctl start is a no-op on a running unit, so restart to pick up a new binary
run "${SYSTEMCTL[@]}" restart alpakka.service

if (( DRY_RUN )); then
	step "Dry run complete, nothing was changed."
	exit 0
fi

probe_host="${LISTEN%:*}"
probe_port="${LISTEN##*:}"
case "$probe_host" in ''|'0.0.0.0'|'::'|'[::]') probe_host=127.0.0.1 ;; esac

ready=0
for _ in $(seq 1 30); do
	if curl -fsS --max-time 2 "http://$probe_host:$probe_port/api/version" >/dev/null 2>&1; then
		ready=1
		break
	fi
	"${SYSTEMCTL[@]}" is-active --quiet alpakka.service || break
	sleep 0.5
done

if (( ! ready )); then
	warn "alpakka did not answer on http://$probe_host:$probe_port"
	"${SYSTEMCTL[@]}" --no-pager --lines=20 status alpakka.service || true
	die "see $JOURNAL -u alpakka -e for the reason"
fi

version="$(curl -fsS "http://$probe_host:$probe_port/api/version" 2>/dev/null || true)"
models="$(curl -fsS "http://$probe_host:$probe_port/api/tags" 2>/dev/null | grep -o '"name"' | wc -l || true)"

step "${C_GREEN}alpakka is up${C_OFF} on http://$probe_host:$probe_port"
info "version:  $version"
info "models:   $models found"
echo
info "point clients at it:"
info "    export OLLAMA_HOST=$probe_host:$probe_port"
info "    alpakka list"
echo
info "logs:     $JOURNAL -u alpakka -f"
info "restart:  ${SYSTEMCTL[*]} restart alpakka"
info "config:   $CONFIG_PATH"
