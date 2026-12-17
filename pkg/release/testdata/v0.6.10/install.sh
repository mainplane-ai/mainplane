#!/bin/sh
# Installs the mainplane CLI, unless this machine has one; with an api key it logs this user's CLI in.
# With a network name and device code it makes this Linux or macOS machine a worker. With server it makes this machine
# the harness instead, from the provider keys set in this shell, and logs the CLI in to it; server quickstart then
# opens the quickstart in the TUI, on the terminal even under curl | sh, and --url <url> last reaches the harness
# at url, which your own proxy carries to it, with no tunnel. Run it
# without sudo, so the login is yours and those keys reach it; it asks for sudo itself. In a root shell
# with no sudo, all run as root, and code runs as root. The release stamps its version.
#   curl -fsSL https://github.com/mainplane-ai/mainplane/releases/download/v0.6.10/install.sh | sh -s -- [api key | <network> <device code> | join token | server [quickstart] [--no-pointer] [--no-admin] [--url <url>]]
set -eu
v=v0.6.10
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
fe1262c260474bd05c0d6f4a06ec0e4d6ae780af6de8685eda4c375d7232e6a9  CHANGELOG.md
d2be4bd94bb35105a03ba6d88b0242b6595499827c4d89a745591e1c45b99c14  THIRD_PARTY_NOTICES
06c9ad4cfd2c9d9320430d5036b0e84e4baa20624d9d84c37fd4777e561ad1fd  mainplane-darwin-amd64
a7473fa194a52f026ff4600ab82bd283f6ff6252a5a1a4142ae24c63953c8838  mainplane-darwin-amd64.app.zip
4f4534e7999b66891de62d6c7677b08aa26f604c6e8134f6a74abe557d9451d1  mainplane-darwin-arm64
e788e57477c9c575d1c8161e37fd6e61f1773a81cf33c9c96901464500461437  mainplane-darwin-arm64.app.zip
36f148d423ae3ac5bc7ed7ed09a1d4e2472b5c66c34c4c607cfffdd2f7d6bcac  mainplane-linux-amd64
8b955657528afa634a5f88889bc6a91f92f26b8d3b2c7eff6a695dfc05f43547  mainplane-linux-arm64
e6f1297d0147503e3ffab2cdbc4b0e8e4858c714b32594cee7d27d912c109ebc  mainplane-server-darwin-amd64
86f0b180424dc6f6c8e4faa458be1f574ea67aaeef4764eb3eadc746b3826540  mainplane-server-darwin-arm64
2cae6061037dc60648abb1ad9c9a8874a2faaa0284886cf13d7843c2e8caf7a5  mainplane-server-linux-amd64
1c10b8ebe6b3aae029e0b9157af0db01f7f0c38f781df5c782dc6b687eae5ded  mainplane-server-linux-arm64
6725f6e45f01b56d7861b4d0affd543c6d40035e7b8bf9583d66bd4142ebf8f0  mainplane-server-windows-amd64.exe
1ca140ec7f08d83acc9d2716c6d35e7417b96d2225c037db2c0544d52b64a071  mainplane-server-windows-arm64.exe
f128e06ca61fc066a2ea1ee61b2312f9b3663f9631e73e2b3792fdc47ece0550  mainplane-windows-amd64.exe
fa8436d83805c2b9111f8ecb0f1856356189c2d8dc203b44dbe9da527ce26bd1  mainplane-windows-arm64.exe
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
