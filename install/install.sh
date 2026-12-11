#!/bin/sh
# Installs the mainplane CLI, unless this machine has one; with an api key it logs this user's CLI in.
# With a network name and device code it makes this Linux or macOS machine a worker. With server it makes this machine
# the harness instead, from the provider keys set in this shell, and logs the CLI in to it; server quickstart then
# opens the quickstart in the TUI, on the terminal even under curl | sh, and --url <url> last reaches the harness
# at url, which your own proxy carries to it, with no tunnel. Run it
# without sudo, so the login is yours and those keys reach it; it asks for sudo itself. In a root shell
# with no sudo, all run as root, and code runs as root. The release stamps its version.
#   curl -fsSL https://github.com/mainplane-ai/mainplane/releases/download/@VERSION@/install.sh | sh -s -- [api key | <network> <device code> | join token | server [quickstart] [--no-pointer] [--no-admin] [--url <url>]]
set -eu
v=@VERSION@
dl=https://dl.mainplane.ai/$v
usage() {
  echo "usage: curl -fsSL https://github.com/mainplane-ai/mainplane/releases/download/$v/install.sh | sh -s -- [api key | <network> <device code> | join token | server [quickstart] [--no-pointer] [--no-admin] [--url <url>]]" >&2
  exit 2
}
case $#:${1:-}:${2:-}:${3:-} in
0::: | 1:mp_key_*:: | 1:mp_join_*::) ;;
2:server:--url:) usage ;;
[1-6]:server:*) ;; # mainplane-server install checks the rest
2:*) ;;
*) usage ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) echo "no mainplane build for $(uname -m)" >&2; exit 1 ;;
esac
os=$(uname -s | tr '[:upper:]' '[:lower:]')
# The Go runtime of the binaries needs macOS 12 or later.
if [ "$os" = darwin ] && [ "$(sw_vers -productVersion | cut -d. -f1)" -lt 12 ]; then
  echo "Mainplane needs macOS 12 or later" >&2
  exit 1
fi
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
cd "$t"
# fetch downloads URL $1 into ./, up to three tries, since one bad read would fail the whole install.
fetch() {
  curl -fsSLO "$1" || { sleep 1; curl -fsSLO "$1"; } || { sleep 2; curl -fsSLO "$1"; }
}
# Run from the repo, this script is not stamped (the marker is split so the stamp leaves it): the
# script of the latest GitHub release, which is, and which checks what dl.mainplane.ai serves, installs instead.
if [ "$v" = "@VER""SION@" ]; then
  fetch https://github.com/mainplane-ai/mainplane/releases/latest/download/install.sh
  sh install.sh "$@"
  exit
fi
# The release writes its binaries' hashes in here, so this script, served from GitHub, checks what
# dl.mainplane.ai serves.
cat > SHA256SUMS << 'EOF'
@SHA256SUMS@
EOF
# get fetches this machine's build of release binary $1 as ./$1, checked against SHA256SUMS. Modes are
# set here, since root's umask may be narrower than every user running the CLI.
get() {
  echo "downloading $1 $v"
  fetch "$dl/$1-$os-$arch"
  grep " $1-$os-$arch\$" SHA256SUMS > sum || { echo "release $v has no $1-$os-$arch" >&2; exit 1; }
  if command -v sha256sum > /dev/null; then sha256sum -c sum; else shasum -a 256 -c sum; fi > /dev/null
  chmod 755 "$1-$os-$arch"
  mv "$1-$os-$arch" "$1"
}
case $#:${1:-}:${2:-}:${3:-} in
[1-6]:server:*)
  get mainplane
  get mainplane-server
  # install places mainplane-server, runs it as a service, makes this machine the worker admin with the
  # mainplane beside it, which places that in /usr/local/bin, and logs it in. Under curl | sh stdin is
  # the script, so the quickstart's TUI reads the terminal, when there is one.
  shift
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
  # A CLI this machine has is used: a worker's or harness's is root's to replace.
  b=/usr/local/bin/mainplane
  if [ ! -e $b ]; then
    get mainplane
    # root, as on a fresh VPS, may have no sudo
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
