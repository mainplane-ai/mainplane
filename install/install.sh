#!/bin/sh
# Installs Mainplane on Linux or macOS.
# No argument: the mainplane CLI only. An API key (mp_key_...): the CLI, logged in.
# A network name and device code, or a join token: this machine becomes a worker.
# server: the Mainplane server as a system service. This machine becomes the worker admin,
#   and the CLI is logged in. The server picks up provider API keys set in this shell.
# Flags after server: quickstart opens the setup in the terminal UI. --no-pointer skips
#   pointer.mainplane.ai. --no-admin makes no admin worker. --url <url>: your own proxy, no tunnel.
# Run it as yourself, not with sudo. The login and the API keys belong to you.
#   It asks for sudo itself. A root shell also works.
# The release writes the binary hashes into this script, which GitHub serves.
#   The script checks the binaries from dl.mainplane.ai against them.
#   curl -fsSL https://github.com/mainplane-ai/mainplane/releases/download/@VERSION@/install.sh | sh -s -- [api key | <network> <device code> | join token | server [quickstart] [--no-pointer] [--no-admin] [--url <url>]]
#
# Here are the steps for setting up Mainplane:
# 1. Identify the correct roles for the machines you control. One Mainplane server: this runs the
#    mesh network, holds agent state and secrets. The server is lightweight; it is the control
#    plane. Best if on an always-on machine, can host shared file drives if Linux. Commonly: Hetzner
#    VPS, Mac mini, $200 refurbished OptiPlex Micro with Ubuntu Server.  Many Mainplane workers:
#    agents run terminal commands on them. Any machine where a coding agent already runs, or that an
#    agent can ssh to, is already trusted with agents, so it makes sense as a worker. The server is
#    also a worker by default (unless --no-admin is used in install), so a Mainplane agent with the
#    admin worker can manage the server machine. This step is complete when you know which machine
#    should be the server and which should be the workers.
#
# 2. Run the install command on the server machine. Understand whether you have sudo to know if this
#    step requires user assistance. It asks for sudo on Linux/macOS, UAC on Windows. Run as normal
#    user, not with sudo. As root (common on a fresh VPS), it needs no sudo. Keep the default tunnel
#    unless the user asks for local-only. On success it prints a web UI link (with the key) and
#    worker install commands for each OS. This step is complete when you see these.
#
# 3. Run the printed worker install command on each worker machine. The worker
#    install also asks for sudo or UAC. On success it prints the installed version. The machine will
#    join in under one minute, and will appear when `mainplane workers` is run on the server
#    machine.
#
# 4. Connect a provider. Mainplane is not set up without a provider connected. Fastest method: API
#    keys in the server's environment during install are used automatically like other harnesses.
#    Best value: a coding subscription, see mainplane.ai/docs/providers.
#
# 5. Optional: If user wishes to use Mainplane directly: Display web UI via the link from step 2 in
#    the user's browser, or the TUI via running `mainplane` in a terminal. Or return the full link
#    (with key) to the user to open in their own browser or phone. Either way, put the full link in
#    your final answer. The user needs it to use Mainplane.
#
# 6. Optional: drive Mainplane agents yourself from the CLI and delegate whole projects to them; see
#    `mainplane --help`.
set -eu
# The release fills in the version and the binary hashes.
v=@VERSION@
dl=https://dl.mainplane.ai/$v
usage() {
  echo "usage: curl -fsSL https://github.com/mainplane-ai/mainplane/releases/download/$v/install.sh | sh -s -- [api key | <network> <device code> | join token | server [quickstart] [--no-pointer] [--no-admin] [--url <url>]]" >&2
  exit 2
}
case $#:${1:-}:${2:-}:${3:-} in
0::: | 1:mp_key_*:: | 1:mp_join_*::) ;;
2:server:--url:) usage ;;
[1-6]:server:*) ;;
2:*) ;;
*) usage ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) echo "no mainplane build for $(uname -m)" >&2; exit 1 ;;
esac
os=$(uname -s | tr '[:upper:]' '[:lower:]')
if [ "$os" = darwin ] && [ "$(sw_vers -productVersion | cut -d. -f1)" -lt 12 ]; then
  echo "Mainplane needs macOS 12 or later" >&2
  exit 1
fi
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
cd "$t"
fetch() {
  curl -fsSLO "$1" || { sleep 1; curl -fsSLO "$1"; } || { sleep 2; curl -fsSLO "$1"; }
}
# An unstamped copy (run from the repo) runs the latest release's script instead.
# The split "@VER""SION@" keeps the stamp from replacing this check.
if [ "$v" = "@VER""SION@" ]; then
  fetch https://github.com/mainplane-ai/mainplane/releases/latest/download/install.sh
  sh install.sh "$@"
  exit
fi
cat > SHA256SUMS << 'EOF'
@SHA256SUMS@
EOF
get() {
  echo "downloading $1 $v"
  fetch "$dl/$1-$os-$arch"
  grep " $1-$os-$arch\$" SHA256SUMS > sum || { echo "release $v has no $1-$os-$arch" >&2; exit 1; }
  if command -v sha256sum > /dev/null; then sha256sum -c sum; else shasum -a 256 -c sum; fi > /dev/null
  # File modes are set by hand, because root's umask can be stricter than the user's.
  chmod 755 "$1-$os-$arch"
  mv "$1-$os-$arch" "$1"
}
case $#:${1:-}:${2:-}:${3:-} in
[1-6]:server:*)
  get mainplane
  get mainplane-server
  shift
  # quickstart reads /dev/tty, because under curl | sh stdin is the script.
  if [ "${1:-}" = quickstart ] && (true < /dev/tty) 2> /dev/null; then
    ./mainplane-server install ${1+"$@"} < /dev/tty
  else
    ./mainplane-server install ${1+"$@"}
  fi
  ;;
2:* | 1:mp_join_*::)
  get mainplane
  ./mainplane install "$@"
  ;;
*)
  # An existing /usr/local/bin/mainplane is kept. A worker or server install owns and updates it.
  b=/usr/local/bin/mainplane
  if [ ! -e $b ]; then
    get mainplane
    sudo=sudo
    if [ "$(id -u)" -eq 0 ]; then sudo=; fi
    $sudo mkdir -p -m 755 /usr/local/bin
    $sudo install -m 755 mainplane $b
    echo "mainplane $v installed"
  elif [ $# -eq 0 ]; then
    echo "mainplane is installed: $b"
  fi
  if [ $# -eq 1 ]; then $b login "$1"; fi
  ;;
esac
