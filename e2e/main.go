// e2e is the release gate. It installs release v from dl.mainplane.ai on real
// machines over ssh and checks each over the worker protocol, then takes them
// down to release prev and back, and past a release that does not exist. An
// rc is tagged stable only after it passes.
//
//	infisical run --env=dev --path=/llm -- task e2e -- <v> <prev> <port> <os>=<ssh target>...
//
// The machines reach this one through a quick tunnel the run opens to port on
// loopback, as they reach an installed harness, and dial the harness on its
// mesh, so prev must be a release whose workers do. Linux and macOS targets
// need passwordless sudo. The Windows target must be an elevated login, with
// the operator logged in at the console. The machines are the gate's alone:
// a run begins by wiping every trace of mainplane from each. Each machine
// becomes a harness and its worker admin at v in one line, a first install from
// no Dir, with every file in Dir the operator's, the harness updates to prev
// and back, and its uninstall takes both. Then it becomes a harness at prev in
// one line, with a user's data: two providers and a session that ran a
// command. It updates to v, which must keep that data and step the session
// again, and then goes: a run ends with every machine clean. The one at prev
// takes over the quick tunnel of the one at v: Cloudflare can take 10 minutes
// to publish a new one's name, which an install before v0.7.0 does not wait for. Each harness also runs the
// steps without the quickstart in docs/self-hosting.md with the lines its install printed, pointed at v: on its
// own machine the worker and login lines say it is already both; the next
// machine runs each twice, then sets an OpenAI key from OPENAI_API_KEY and
// starts a session on admin with mainplane new and chat. On Linux the
// harness's own TUI runs the quickstart first, in tmux. On Windows the
// harness updates to prev and back once more with TUIs left running from
// Program Files, which must not block either update. Each phase is this
// program again, as a harness at one version: its exit drops every
// connection, so each worker says hello to the next.
//
// The mesh is checked on the way: each machine's interface, hosts block and
// Tailscale after the first phase; with no links, each worker sees only the
// harness; linked, as every phase does, reach between every pair by long name,
// mainplane status, endpoints, and an ephemeral node's view in it; workers
// back within restartWait of a restart; one worker removed in the last
// phase; and nothing of the mesh left after uninstall.
//
// Drives too: in the first phase the Linux worker serves one to every
// worker (drives in the e2e func), and again at prev, which the workers keep
// mounted through their update to v; the Linux harness gives its admin the
// sessions drive, read-only; and nothing of drives is left after uninstall.
package main

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"tailscale.com/net/tsaddr"
	"tailscale.com/tsnet"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/auth"
	"github.com/mainplane-ai/mainplane/pkg/coordinator"
	"github.com/mainplane-ai/mainplane/pkg/harness"
	mpmesh "github.com/mainplane-ai/mainplane/pkg/mesh"
	"github.com/mainplane-ai/mainplane/pkg/pointer"
	"github.com/mainplane-ai/mainplane/pkg/relay"
	"github.com/mainplane-ai/mainplane/pkg/release"
	"github.com/mainplane-ai/mainplane/pkg/tunnel"
	"github.com/mainplane-ai/mainplane/pkg/version"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

const (
	// A phase waits for every worker to download a release and restart;
	// longer is a failure.
	phaseWait = 10 * time.Minute
	// A phase listens within a second; the installs go on after this anyway,
	// and fail with the reason.
	listenWait = 30 * time.Second
	// missing is a version no release has, so an update to it fails.
	missing = "v0.0.0-e2e-missing"
	// A harness restarted on the same URL has its workers back in about 8s
	// (measured); a worker that takes a minute reads as a failure.
	restartWait = 30 * time.Second
	// Peers lost a removed worker within a second (measured). Its own worker
	// learns at its next poll, so the harness stays up for linger after.
	removeWait = 10 * time.Second
	linger     = 5 * time.Second
	// A first drive on a fresh server installs the NFS server and Samba
	// with apt, and a Windows client may fail one 10s round before the
	// server has its user.
	driveWait = 5 * time.Minute
	// A file made elsewhere can read as missing on Windows for 5s (the SMB
	// client's not-found cache), in a listing elsewhere for 1s (actimeo).
	driveLag = 15 * time.Second
	// A server whose NFS server just started takes no new lock for its
	// grace, 20s, so a holder can take that long to have its lock.
	lockWait = time.Minute
)

// Scripts for each machine, by whether it is Windows.
var (
	install = map[bool]string{
		false: `curl -fsSL %[1]s%[2]s/install.sh | sh -s -- %[3]s`,
		true:  `& ([scriptblock]::Create((irm %[1]s%[2]s/install.ps1))) %[3]s`,
	}
	// wipe takes every trace of mainplane off a machine, the gate's alone: the
	// harness and the worker by their uninstalls, then what a run that stopped
	// left, Dirs, scratch and a hosts block included.
	wipe = map[bool]string{
		false: `for b in mainplane-server mainplane; do [ ! -x /usr/local/bin/$b ] || sudo /usr/local/bin/$b uninstall >/dev/null 2>&1; done
sudo rm -rf /usr/local/bin/mainplane* /var/lib/mainplane /var/lib/mainplane-server "/Library/Application Support/mainplane" "/Library/Application Support/mainplane-server" ~/.mainplane
! grep -qx '# mainplane begin' /etc/hosts || { sudo sed -i.e2e '/^# mainplane begin$/,/^# mainplane end$/d' /etc/hosts && sudo rm -f /etc/hosts.e2e; }
ls -d /usr/local/bin/mainplane* /var/lib/mainplane* "/Library/Application Support/mainplane"* ~/.mainplane /etc/systemd/system/mainplane* /Library/LaunchDaemons/ai.mainplane.* 2>/dev/null
echo wiped`,
		true: `foreach ($b in 'mainplane-server', 'mainplane') { $f = "$env:ProgramFiles\mainplane\$b.exe"; if (Test-Path $f) { & $f uninstall *> $null } }
Get-Process mainplane* -ErrorAction SilentlyContinue | Stop-Process -Force
$d = "$env:ProgramFiles\mainplane", "$env:ProgramData\mainplane", "$env:ProgramData\mainplane-server", "$env:LOCALAPPDATA\Programs\mainplane", "$HOME\.mainplane"
Remove-Item $d -Recurse -Force -ErrorAction SilentlyContinue
$h = "$env:SystemRoot\System32\drivers\etc\hosts"; $t = [IO.File]::ReadAllText($h); $n = $t -replace '(?ms)^# mainplane begin\r?$.*?^# mainplane end\r?(\n|$)', ''; if ($n -ne $t) { [IO.File]::WriteAllText($h, $n) }
Get-Item $d -ErrorAction SilentlyContinue | ForEach-Object FullName
Get-Service mainplane* -ErrorAction SilentlyContinue | ForEach-Object Name
'wiped'`,
	}
	// seed makes a machine a harness at prev (%[2]s) in one line and gives it
	// a user's data: the OpenAI key (%[3]s) and an Anthropic one, and a
	// session (%[4]s) that ran a command on admin (%[5]s). Its last line is
	// the session's id.
	seed = map[bool]string{
		false: `curl -fsSL %[1]s%[2]s/install.sh | sh -s -- server >/dev/null || exit 1
PATH=/usr/local/bin:$PATH
for i in $(seq 90); do mainplane workers | grep -q '^admin ' && break; sleep 1; done
mainplane key openai '%[3]s' >/dev/null && mainplane key anthropic sk-ant-e2e-unused >/dev/null && echo keys-ok
id=$(echo '%[4]s' | mainplane new) || exit 1
mainplane message $id '%[5]s' >/dev/null
for i in $(seq 180); do mainplane tail $id | grep -qx 42 && { echo ran-ok; break; }; sleep 1; done
echo "id $id"`,
		true: `& ([scriptblock]::Create((irm %[1]s%[2]s/install.ps1))) server *> $null
if ($LASTEXITCODE) { exit $LASTEXITCODE }
$m = "$env:ProgramFiles\mainplane\mainplane.exe"
for ($i = 0; $i -lt 90 -and !(& $m workers | Select-String '^admin '); $i++) { Start-Sleep 1 }
& $m key openai '%[3]s' > $null; $k = $LASTEXITCODE; & $m key anthropic sk-ant-e2e-unused > $null; if (!$k -and !$LASTEXITCODE) { 'keys-ok' }
$id = '%[4]s' | & $m new
if (!$id) { exit 1 }
& $m message $id '%[5]s' > $null
for ($i = 0; $i -lt 180; $i++) { if (& $m tail $id | Where-Object { $_ -eq '42' }) { 'ran-ok'; break }; Start-Sleep 1 }
"id $id"`,
	}
	// upgraded updates the seeded harness to v (%[1]s), prints its version
	// first, then what of the data v kept, then steps the session (%[2]s)
	// with a line (%[3]s) whose answer is "continued".
	upgraded = map[bool]string{
		false: `PATH=/usr/local/bin:$PATH
sudo mainplane-server update %[1]s >/dev/null 2>&1
mainplane-server version
for i in $(seq 60); do mainplane providers >/dev/null 2>&1 && break; sleep 1; done
p=$(mainplane providers); echo "$p" | grep -q openai && echo "$p" | grep -q anthropic && echo providers-ok
mainplane tail %[2]s | grep -qx 42 && echo kept-ok
mainplane message %[2]s '%[3]s' >/dev/null
for i in $(seq 180); do mainplane tail %[2]s | grep -qix continued && { echo stepped-ok; break; }; sleep 1; done`,
		true: `& "$env:ProgramFiles\mainplane\mainplane-server.exe" update %[1]s *> $null
& "$env:ProgramFiles\mainplane\mainplane-server.exe" version
$m = "$env:ProgramFiles\mainplane\mainplane.exe"
for ($i = 0; $i -lt 60; $i++) { & $m providers *> $null; if (!$LASTEXITCODE) { break }; Start-Sleep 1 }
$p = & $m providers | Out-String; if ($p -match 'openai' -and $p -match 'anthropic') { 'providers-ok' }
if (& $m tail %[2]s | Where-Object { $_ -eq '42' }) { 'kept-ok' }
& $m message %[2]s '%[3]s' > $null
for ($i = 0; $i -lt 180; $i++) { if (& $m tail %[2]s | Where-Object { $_ -eq 'continued' }) { 'stepped-ok'; break }; Start-Sleep 1 }`,
	}
	// No provider key: install works without one; the quickstart sets one.
	// Workers reach the harness on the mesh only: /worker, with a good key, is 404
	// at the tunnel's URL, which status shows: the login here names none, since
	// the CLI on the harness's machine reaches it on loopback.
	// The install makes the machine the worker admin, which joins once it
	// finds the harness through the pointer. Dir and every file in it are the
	// operator's, with sessions in it: a file root wrote is one the harness
	// may not read.
	serverInstall = map[bool]string{
		false: `curl -fsSL %[1]s%[2]s/install.sh | sh -s -- server || exit 1
/usr/local/bin/mainplane workers && echo workers-ok
for i in $(seq 180); do /usr/local/bin/mainplane workers | grep -q '^admin ' && { echo admin-ok; break; }; sleep 1; done
d=/var/lib/mainplane-server; [ -d $d ] || d="/Library/Application Support/mainplane-server"
root=$(find "$d" ! -user "$(id -un)" 2>&1)
[ -z "$root" ] && cat "$d/config.json" >/dev/null && touch "$d/config.json" "$d/sessions/e2e" && rm "$d/sessions/e2e" && echo dir-ok || echo "not the operator's: $root"
u=$(/usr/local/bin/mainplane status | sed -n 's/^mainplane-server url: //p')
for i in $(seq 60); do
c=$(curl -s -o /dev/null -w '%%{http_code}' -H "Authorization: Bearer $(sed 's/.*"key":"\([^"]*\)".*/\1/' ~/.mainplane/login.json)" "$u/worker")
[ "$c" = 000 ] || break; sleep 2; done # 000: a resolver that does not have the new name yet
echo "worker-$c"`,
		true: `& ([scriptblock]::Create((irm %[1]s%[2]s/install.ps1))) server
if ($LASTEXITCODE) { exit $LASTEXITCODE }
mainplane workers
if (!$LASTEXITCODE) { 'workers-ok' }
for ($i = 0; $i -lt 180; $i++) { if (mainplane workers | Select-String '^admin ') { 'admin-ok'; break }; Start-Sleep 1 }
$d = "$env:ProgramData\mainplane-server"
if ((Test-Path "$d\sessions") -and ((Get-Acl $d).Access | Where-Object { $_.IdentityReference.Value -like "*\$env:USERNAME" -and $_.FileSystemRights -eq 'FullControl' -and $_.AccessControlType -eq 'Allow' })) { 'dir-ok' }
$u = (mainplane status | Select-String '^mainplane-server url: (.+)').Matches.Groups[1].Value
$k = (Get-Content "$HOME\.mainplane\login.json" | ConvertFrom-Json).key
for ($i = 0; $i -lt 60; $i++) {
try { Invoke-WebRequest "$u/worker" -Headers @{ Authorization = "Bearer $k" } -UseBasicParsing | Out-Null; $c = 200 } catch { $c = [int]$_.Exception.Response.StatusCode }
if ($c) { break }; Start-Sleep 2 }
"worker-$c"
` + oneCLI,
	}
	// serverUpdate first waits until v no longer holds its tunnel for new: some
	// of Cloudflare's resolvers miss the name for a minute after it is
	// published, and a prev before v0.7.0 drops the tunnel on such a miss.
	serverUpdate = map[bool]string{
		false: `b=/usr/local/bin/mainplane-server
d=/var/lib/mainplane-server; [ -d $d ] || d="/Library/Application Support/mainplane-server"
for i in $(seq 180); do grep -q Pending "$d/tunnel.json" || break; sleep 1; done
sudo $b update %[1]s >/dev/null 2>&1
$b version
systemctl is-active mainplane-server 2>/dev/null || { sudo launchctl print system/ai.mainplane.server >/dev/null 2>&1 && echo active; }`,
		true: `$b = "$env:ProgramFiles\mainplane\mainplane-server.exe"
for ($i = 0; $i -lt 180 -and (Select-String -Quiet Pending "$env:ProgramData\mainplane-server\tunnel.json"); $i++) { Start-Sleep 1 }
& $b update %[1]s *> $null; & $b version; if ((Get-Service mainplane-server).Status -eq 'Running') { 'active' }`,
	}
	// tuiQuickstart drives the TUI on a Linux harness just installed, with no
	// provider, in tmux, as its operator: plain mainplane opens the
	// quickstart, an OpenAI key (%[1]s) set meanwhile asks the data sharing
	// question, declined, then the workers step shows the join line (%[2]s)
	// and admin, the connectors step a minted key tui-1, Esc skips the drives step, and it ends on a
	// new session with the first message typed, not sent. Then, with a
	// provider, plain mainplane opens on a session, with no quickstart and
	// no question.
	tuiQuickstart = `command -v tmux >/dev/null || sudo apt-get install -y tmux >/dev/null 2>&1
shot() { sleep $1; tmux capture-pane -p -t qs; }
tmux new-session -d -s qs -x 120 -y 40 /usr/local/bin/mainplane
shot 4 | grep -q 'Press any key' && echo splash-ok
tmux send-keys -t qs x
shot 4 | grep -q 'Connect a model provider to begin' && echo providers-ok
/usr/local/bin/mainplane key openai '%[1]s' >/dev/null
shot 3 | grep -q 'Help improve Mainplane' && echo sharing-ok
tmux send-keys -t qs Escape
s=$(shot 2); echo "$s" | grep -q 'OPTIONAL: Connect workers' && echo connected-ok
echo "$s" | grep -qF -- '-- %[2]s' && echo "$s" | grep -q 'Connected: admin' && echo workers-ok
tmux send-keys -t qs Enter
shot 3 | grep -q 'mp_key_' && sudo -n /usr/local/bin/mainplane-server key list | grep -qx tui-1 && echo connectors-ok
tmux send-keys -t qs Enter
shot 2 | grep -q 'Host a shared drive' && echo drives-ok
tmux send-keys -t qs Escape
shot 3 | grep -q 'Quickly explain to me how Mainplane works' && echo session-ok
tmux kill-session -t qs
tmux new-session -d -s qs -x 120 -y 40 /usr/local/bin/mainplane
s=$(shot 4); echo "$s" | grep -q 'Ask anything' && ! echo "$s" | grep -q 'Press any key' && ! echo "$s" | grep -q 'Help improve Mainplane' && echo again-ok
tmux kill-session -t qs
[ -z "$(/usr/local/bin/mainplane sessions)" ] && echo unsent-ok`
	// heldUpdate updates the harness to %[1]s, then to %[2]s, each with one
	// more TUI started from Program Files before it and left running, and
	// waits for the worker to follow and run. A worker updates itself with
	// its own code, so the update to %[1]s is v's: it must move the binary a
	// TUI runs aside. The one back is prev's, which before release.Aside
	// renamed to .old: it passes when v's left .old free for it. Each line is the release
	// asked for, the worker's, the service's state and the TUIs still running.
	heldUpdate = `$m = "$env:ProgramFiles\mainplane\mainplane.exe"
$held = @()
foreach ($u in '%[1]s', '%[2]s') {
	$held += Start-Process $m -WindowStyle Hidden -PassThru
	Start-Sleep 5
	& "$env:ProgramFiles\mainplane\mainplane-server.exe" update $u *> $null
	for ($i = 0; $i -lt 180; $i++) { $v = & $m version; $s = (Get-Service mainplaned).Status; if ($v -eq $u -and $s -eq 'Running') { break }; Start-Sleep 1 }
	"$u $v $s $(@($held | Where-Object { !$_.HasExited }).Count)"
}
$kids = Get-CimInstance Win32_Process | Where-Object { $held.Id -contains $_.ParentProcessId } | ForEach-Object ProcessId
$held.Id + $kids | ForEach-Object { Stop-Process -Id $_ -Force -ErrorAction SilentlyContinue }`
	// The harness uninstall elevates itself and takes the worker admin with
	// it. What is left of either, the worker's state, the mesh and drives
	// (%s, from meshGone and drivesGone) is printed before clean.
	uninstall = map[bool]string{
		false: `/usr/local/bin/mainplane-server uninstall >/dev/null || exit 1
ls /usr/local/bin | grep mainplane
ls /etc/systemd/system/mainplane* /Library/LaunchDaemons/ai.mainplane.* 2>/dev/null
ls -d /var/lib/mainplane "/Library/Application Support/mainplane" /var/run/mainplaned.sock 2>/dev/null
%s
echo clean`,
		true: `& "$env:ProgramFiles\mainplane\mainplane-server.exe" uninstall *> $null; if ($LASTEXITCODE) { exit 1 }
Get-Service mainplane* -ErrorAction SilentlyContinue | ForEach-Object Name
Get-ChildItem "$env:ProgramFiles\mainplane", "$env:LOCALAPPDATA\Programs\mainplane" -ErrorAction SilentlyContinue | ForEach-Object FullName
Get-Item "$env:ProgramData\mainplane" -ErrorAction SilentlyContinue | ForEach-Object FullName
%s
'clean'`,
	}
	// tunnelOnly empties Dir after an uninstall but for its quick tunnel, for
	// the next install there, and prints what is left.
	tunnelOnly = map[bool]string{
		false: `d=/var/lib/mainplane-server; [ -d $d ] || d="/Library/Application Support/mainplane-server"
sudo rm -rf ~/.mainplane
sudo find "$d" -mindepth 1 ! -path "$d/tunnel.json" -delete
sudo ls -A "$d"`,
		true: `$d = "$env:ProgramData\mainplane-server"
Remove-Item "$HOME\.mainplane" -Recurse -Force -ErrorAction SilentlyContinue
Get-ChildItem $d -Force | Where-Object Name -ne tunnel.json | Remove-Item -Recurse -Force
Get-ChildItem $d -Force | ForEach-Object Name`,
	}
	// migrated prints ok when a config from v0.6 was brought to accounts and the
	// one before it kept.
	migrated = map[bool]string{
		false: `d=/var/lib/mainplane-server; [ -d $d ] || d="/Library/Application Support/mainplane-server"
grep -q '"version": 1' "$d/config.json" && grep -q '"accounts"' "$d/config.json" && ! grep -q '"accounts"' "$d/config.json.v0" && echo ok`,
		true: `$d = "$env:ProgramData\mainplane-server"
if ((Select-String -Quiet '"version": 1' "$d\config.json") -and (Select-String -Quiet '"accounts"' "$d\config.json") -and (Test-Path "$d\config.json.v0") -and !(Select-String -Quiet '"accounts"' "$d\config.json.v0")) { 'ok' }`,
	}
	// meshUp prints the mesh interface and its fd7c address, only when the
	// rest is there too: on Linux the rule ahead of Tailscale's table, on
	// Windows the firewall rule that lets peers in.
	meshUp = map[string]string{
		"linux":   `ip -6 rule | grep -q 'lookup 5200' && ip -6 -o addr show dev mainplane0 scope global | awk '{print $2, $4}'`,
		"darwin":  `ifconfig | awk '/^utun/ {i = $1} /inet6 fd7c/ {print i, $2}'`,
		"windows": `if (Get-NetFirewallRule -DisplayName Mainplane -ErrorAction SilentlyContinue) { Get-NetIPAddress -InterfaceAlias Mainplane -AddressFamily IPv6 | Where-Object IPAddress -like 'fd7c*' | ForEach-Object { "Mainplane $($_.IPAddress)" } }`,
	}
	// meshGone prints what is left of the mesh's interface, address, route,
	// rule and firewall rule.
	meshGone = map[string]string{
		"linux":   `ip link show mainplane0 2>/dev/null; ip -6 rule | grep 'lookup 5200'; ip -6 route show table 5200 2>/dev/null`,
		"darwin":  `ifconfig | grep 'inet6 fd7c'; netstat -rn -f inet6 | grep '^fd7c'`,
		"windows": `Get-NetAdapter -Name Mainplane -ErrorAction SilentlyContinue | ForEach-Object Name; Get-NetRoute -AddressFamily IPv6 | Where-Object DestinationPrefix -like 'fd7c*' | ForEach-Object DestinationPrefix; Get-NetFirewallRule -DisplayName Mainplane -ErrorAction SilentlyContinue | ForEach-Object DisplayName`,
	}
	// drivesGone prints what is left of drives after uninstall: our exports
	// and nfs.conf (the smbd unit and state are under the paths uninstall
	// lists), a mount, or, from the operator's logon session, where a
	// scheduled task runs, a mapping or credential of a mesh name.
	drivesGone = map[string]string{
		"linux":  `ls /etc/exports.d/mainplane.exports /etc/nfs.conf.d/mainplane.conf 2>/dev/null; grep ' /drives/' /proc/mounts`,
		"darwin": `mount | grep fd7c`,
		"windows": `$f = "$env:ProgramData\mainplane-e2e.txt"
$a = New-ScheduledTaskAction -Execute cmd.exe -Argument "/c (net use & cmdkey /list) | findstr /i mainplane.net > $f"
Register-ScheduledTask mainplane-e2e -Action $a -Principal (New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Limited) -Settings (New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries) -Force | Out-Null
Start-ScheduledTask mainplane-e2e
for ($i = 0; $i -lt 50 -and !((Test-Path $f) -and (Get-ScheduledTask mainplane-e2e).State -eq 'Ready'); $i++) { Start-Sleep -Milliseconds 200 }
Unregister-ScheduledTask mainplane-e2e -Confirm:$false
if (Test-Path $f) { Get-Content $f; Remove-Item $f } else { 'no probe ran in the operator session' }`,
	}
	// sessionsDrive gives the worker admin the sessions drive in the
	// harness config, which the harness reads when it changes, and prints
	// its mount options, that it lists, and that a write is refused. The
	// first time, admin installs the NFS server and Samba.
	sessionsDrive = `d=/var/lib/mainplane-server/config.json
python3 -c 'import json, sys; c = json.load(open(sys.argv[1])); c["drives"] = {"sessions": {"workers": ["admin"]}}; open(sys.argv[1], "w").write(json.dumps(c))' $d
for i in $(seq 300); do findmnt -n /drives/sessions >/dev/null && break; sleep 1; done
findmnt -n -o OPTIONS /drives/sessions | cut -d, -f1
ls /drives/sessions >/dev/null && echo listed
touch /drives/sessions/e2e 2>&1 | grep -q 'Read-only file system' && echo refused`
	// sessionsKept prints ok once admin, updated, has the sessions drive.
	sessionsKept = `for i in $(seq 60); do findmnt -n /drives/sessions >/dev/null && ls /drives/sessions | grep -q . && { echo ok; break; }; sleep 1; done`
	hostsFile    = map[bool]string{false: `cat /etc/hosts`, true: `[IO.File]::ReadAllText("$env:SystemRoot\System32\drivers\etc\hosts")`}
	tailscale    = map[string]string{
		"linux":   `tailscale status >/dev/null && echo ok`,
		"darwin":  `/Applications/Tailscale.app/Contents/MacOS/Tailscale status >/dev/null && echo ok`,
		"windows": `& "$env:ProgramFiles\Tailscale\tailscale.exe" status *> $null; if (!$LASTEXITCODE) { 'ok' }`,
	}
	// Run by a worker, as its operator. A ping reply line has the peer's
	// fd7c address and a time; each command ends within seconds.
	ping      = map[string]string{"linux": "ping -6 -c 3 -W 2 %s", "darwin": "ping6 -c 3 %s", "windows": "ping -6 -n 3 -w 2000 %s"}
	status    = map[bool]string{false: "/usr/local/bin/mainplane status", true: `& "$env:ProgramFiles\mainplane\mainplane.exe" status`}
	hostsPath = map[bool]string{false: "/etc/hosts", true: `C:\Windows\System32\drivers\etc\hosts`}
	// Run by a worker on a drive, as its operator. A macOS fcntl lock over
	// NFS is a lock on the server, as is a Windows byte-range lock through
	// Samba's posix locking, so each refuses the other. qqlss is macOS's
	// struct flock: start, len, pid, type, whence. A holder makes <file>.held
	// once it has the lock and holds it 20s, past driveLag, so the other
	// worker sees that file in time to try.
	put      = map[bool]string{false: `printf %%s '%[2]s' > '%[1]s'`, true: `[IO.File]::WriteAllText('%[1]s', '%[2]s')`}
	cat      = map[bool]string{false: `cat '%s'`, true: `[IO.File]::ReadAllText('%s')`}
	exists   = map[bool]string{false: `test -e '%s' && echo yes`, true: `if (Test-Path '%s') { 'yes' }`}
	lockHold = map[string]string{
		"darwin":  `perl -MFcntl -e 'open(F, ">>", $ARGV[0]) or die $!; my $l = pack("qqlss", 0, 0, 0, F_WRLCK, 0); fcntl(F, F_SETLKW, $l) or die $!; open(M, ">", "$ARGV[0].held") or die $!; close(M); sleep 20' '%s'`,
		"windows": `$f = [IO.File]::Open('%[1]s', 'OpenOrCreate', 'ReadWrite', 'ReadWrite'); $f.Lock(0, 1); [IO.File]::WriteAllText('%[1]s.held', ''); Start-Sleep 20; $f.Close()`,
	}
	lockTry = map[string]string{
		"darwin":  `perl -MFcntl -e 'open(F, ">>", $ARGV[0]) or die $!; my $l = pack("qqlss", 0, 0, 0, F_WRLCK, 0); print fcntl(F, F_SETLK, $l) ? "locked" : $!{EAGAIN} ? "refused" : "error: $!"' '%s'`,
		"windows": `$f = [IO.File]::Open('%s', 'OpenOrCreate', 'ReadWrite', 'ReadWrite'); try { $f.Lock(0, 1); 'locked' } catch [IO.IOException] { 'refused' } finally { $f.Close() }`,
	}
	// unmounted prints what is left of a drive on a client, from the
	// operator's session.
	unmounted = map[string]string{
		"darwin":  `mount | grep mainplane.net`,
		"windows": `net use | Select-String mainplane.net; cmdkey /list | Select-String mainplane.net`,
	}
	// unserved prints what is left of serving on a server that serves nothing.
	unserved = `ls /etc/exports.d/mainplane.exports /etc/systemd/system/mainplane-smbd.service 2>/dev/null; grep ' /drives/' /proc/mounts`
	// quickstart is docs/self-hosting.md's steps after the login line: an OpenAI key
	// (%[1]s), a session on admin (%[2]s), and chat with no id, which follows
	// the newest session, posts the line (%[3]s) and ends with stdin. Then the
	// session once its step is done. /usr/local/bin is not on a macOS ssh PATH.
	quickstart = map[bool]string{
		false: `PATH=/usr/local/bin:$PATH
mainplane key openai '%[1]s' && echo key-ok
id=$(echo '%[2]s' | mainplane new) || exit 1
echo '%[3]s' | mainplane chat | sed -n 1p | grep -qx "$id" && echo chat-ok
for i in $(seq 180); do mainplane info $id | grep -Eq '"status": "(closed|failed)"' && break; sleep 1; done
mainplane tail $id`,
		true: `mainplane key openai '%[1]s'; if (!$LASTEXITCODE) { 'key-ok' }
$id = '%[2]s' | mainplane new
if (!$id) { exit 1 }
if (@('%[3]s' | mainplane chat)[0] -eq $id) { 'chat-ok' }
for ($i = 0; $i -lt 180 -and (mainplane info $id | Out-String) -notmatch '"status": "(closed|failed)"'; $i++) { Start-Sleep 1 }
mainplane tail $id`,
	}
	// docs/self-hosting.md's session, the same as prev takes it, which knows no tools,
	// a line whose answer runs a command on admin, and one for the session
	// again after an update.
	prevSession = `{"model":"openai/gpt-6.2-sol","context_limit":200000,"workers":[{"name":"admin"}],"params":{"reasoning":{"effort":"medium","summary":"auto"}}}`
	again       = `Reply with only the word continued.`
	session     = `{"model":"openai/gpt-6.2-sol","tools":"patch","context_limit":250000,"workers":[{"name":"admin"}],"params":{"reasoning":{"effort":"medium","summary":"auto"}}}`
	ask         = `With the run tool on worker admin, print 6*7 using its shell. Then reply with only the number.`
	// oneCLI prints every mainplane on a Windows machine: the PATH's and this
	// user's own copy. oneWin is its line when the only one is the machine's.
	oneWin = "cli C:\\Program Files\\mainplane\\mainplane.exe\n"
	oneCLI = `"cli $((@((Get-Command mainplane -All).Source) + @((Get-Item "$env:LOCALAPPDATA\Programs\mainplane\mainplane.exe" -ErrorAction SilentlyContinue).FullName) | Sort-Object -Unique) -join ',')"`
	// workerUninstall takes a worker and its CLI off a second machine.
	workerUninstall = map[bool]string{false: `/usr/local/bin/mainplane uninstall`, true: `& "$env:ProgramFiles\mainplane\mainplane.exe" uninstall`}
)

const (
	service = `$s = Get-CimInstance Win32_Service -Filter "Name='mainplaned'"
"$($s.StartName) $($s.State) $($s.StartMode)"
((Get-Acl "$env:ProgramData\mainplane").Access | ForEach-Object { $_.IdentityReference.Value }) -join ','
Stop-Process -Id $s.ProcessId -Force
$t = Get-Date
do { Start-Sleep -Milliseconds 200; $p = (Get-CimInstance Win32_Service -Filter "Name='mainplaned'").ProcessId } while (($p -eq 0 -or $p -eq $s.ProcessId) -and ((Get-Date) - $t).TotalSeconds -lt 30)
if ($p -ne 0 -and $p -ne $s.ProcessId) { 'restarted' }`
	defender = `@(Get-MpThreatDetection | Where-Object InitialDetectionTime -gt ([datetime]::Parse('%s'))).Count`
)

// failed is set by check, which goroutines call: mu holds it and keeps each
// line whole.
var (
	failed bool
	mu     sync.Mutex
)

// stamp is the wall time each line starts with, the same in the run and its
// phases, so a log shows where the time goes.
func stamp() string { return time.Now().Format("15:04:05") }

func check(who, what string, ok bool, detail string) {
	mu.Lock()
	defer mu.Unlock()
	mark := "PASS"
	if !ok {
		mark, failed = "FAIL", true
	}
	fmt.Printf("%s %s  %-8s %-46s %s\n", stamp(), mark, who, what, strings.ReplaceAll(strings.TrimSpace(detail), "\n", " | "))
}

// each runs f for every OS at once and waits for all: what a machine does
// alone need not wait on the others.
func each(oses []string, f func(o string)) {
	var wg sync.WaitGroup
	for _, o := range oses {
		wg.Go(func() { f(o) })
	}
	wg.Wait()
}

func main() {
	switch {
	case len(os.Args) >= 8 && os.Args[1] == "phase":
		phase(os.Args[2], os.Args[3], os.Args[4], os.Args[5], strings.Split(os.Args[6], ","), os.Args[7], strings.Join(os.Args[8:], " "))
	case len(os.Args) >= 5:
		run(os.Args[1], os.Args[2], os.Args[3], os.Args[4:])
	default:
		fmt.Fprintln(os.Stderr, "usage: e2e <v> <prev> <port> <os>=<ssh target>...")
		os.Exit(2)
	}
	if failed {
		fmt.Println("FAIL")
		os.Exit(1)
	}
	fmt.Println("ALL PASS")
}

func run(v, prev, port string, targets []string) {
	start := time.Now()
	ssh := map[string]string{}
	for _, t := range targets {
		o, host, _ := strings.Cut(t, "=")
		ssh[o] = host
	}
	oses := slices.Sorted(maps.Keys(ssh))
	// each phase reads hosts files over ssh too
	if err := os.Setenv("E2E_TARGETS", strings.Join(targets, " ")); err != nil {
		log.Fatal(err)
	}
	llm := os.Getenv("OPENAI_API_KEY")
	if llm == "" {
		log.Fatal("OPENAI_API_KEY is not set: infisical run --env=dev --path=/llm -- task e2e -- ...")
	}
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	// Each run's mesh starts empty, so workers keep their hostnames and each
	// hosts block holds this run's nodes only.
	saved := filepath.Join(dir(), "tunnel.json")
	if err := errors.Join(dropOld(saved), os.RemoveAll(filepath.Join(dir(), "nodes.json")), os.RemoveAll(filepath.Join(dir(), "mesh"))); err != nil {
		log.Fatal(err)
	}
	// the tunnel outlives every phase, so the URL on the pointer holds; its
	// cloudflared is stopped before any exit, or it outlives the run.
	ctx, cancel := context.WithCancel(context.Background())
	urls, done := make(chan string, 1), make(chan error, 1)
	go func() {
		done <- tunnel.Quick(ctx, dir(), "http://127.0.0.1:"+port, func(url string) {
			select {
			case urls <- url:
			default:
			}
		}, func(err error) { fmt.Printf("%s == tunnel: %v\n", stamp(), err) })
	}()
	stop := func() {
		cancel()
		<-done
		_ = os.Chtimes(saved, time.Time{}, time.Now())
	}
	defer stop()
	var url string
	select {
	case url = <-urls:
	case err := <-done:
		log.Fatal(err)
	}
	fmt.Printf("%s == tunnel %s\n", stamp(), url)
	k := key()
	// each run claims a network name of its own, which frees the last run's on the pointer
	network, code := fmt.Sprintf("e2e-%d", time.Now().Unix()), auth.NewCode()
	if err := errors.Join(pointer.Publish(ctx, k, url), pointer.Claim(ctx, k, network)); err != nil {
		stop()
		log.Fatal(err)
	}
	each(oses, func(o string) {
		out, err := remote(o, ssh[o], wipe[o == "windows"])
		check(o, "wiped: nothing of mainplane left", err == nil && strings.TrimSpace(out) == "wiped", out)
	})
	hosts := map[string][]string{} // each machine's hosts lines before the mesh
	var hostsMu sync.Mutex
	each(oses, func(o string) {
		out, err := remote(o, ssh[o], hostsFile[o == "windows"])
		rest, _ := hostsLines(out)
		hostsMu.Lock()
		hosts[o] = rest
		hostsMu.Unlock()
		check(o, "hosts file read before install", err == nil, fmt.Sprint(err))
	})
	// install runs while the phase waits for every worker: a worker joins
	// with the device code at the harness's POST /join, so the install waits
	// until the phase listens.
	harnessAt := func(ver string, install func(), mode ...string) {
		cmd := exec.Command(exe, append([]string{"phase", "127.0.0.1:" + port, url, code, ver, strings.Join(oses, ",")}, mode...)...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		err := cmd.Start()
		if err == nil && install != nil {
			for t := time.Now(); time.Since(t) < listenWait; time.Sleep(200 * time.Millisecond) {
				if c, err := net.Dial("tcp", "127.0.0.1:"+port); err == nil {
					_ = c.Close()
					break
				}
			}
			install()
		}
		// a later phase waits on the same workers, so one failed ends the run
		if err != nil || cmd.Wait() != nil {
			stop()
			fmt.Println("FAIL")
			os.Exit(1)
		}
	}
	harnessAt(v, func() {
		each(oses, func(o string) {
			out, err := remote(o, ssh[o], fmt.Sprintf(install[o == "windows"], release.DL, v, network+" "+code))
			check(o, "install "+v, err == nil && strings.Contains(out, v), last(out))
		})
	}, "check")
	each(oses, func(o string) { joined(o, ssh[o], hosts[o], len(oses)+1) })
	harnessAt(v, nil, "restart")
	if t, ok := ssh["windows"]; ok {
		out, _ := remote("windows", t, service)
		l := strings.Split(strings.TrimSpace(out), "\n")
		l = append(l, "", "", "")
		check("windows", "service: LocalSystem, running, automatic", strings.TrimSpace(l[0]) == "LocalSystem Running Auto", l[0])
		check("windows", "service: state dir SYSTEM and Administrators", strings.TrimSpace(l[1]) == `NT AUTHORITY\SYSTEM,BUILTIN\Administrators`, l[1])
		check("windows", "service: killed, restarted", strings.TrimSpace(l[2]) == "restarted", l[2])
	}
	harnessAt(prev, nil, "connect", "mount")
	harnessAt(v, nil, "connect", "kept")
	harnessAt(missing, nil, "refused", "404")
	gone := oses[len(oses)-1]
	harnessAt(v, nil, "remove", gone)
	out, err := remote(gone, ssh[gone], meshGone[gone]+"\n"+status[gone == "windows"])
	check(gone, "removed: interface, route, rule gone; status says so", err == nil && strings.HasSuffix(strings.TrimSpace(out), "removed from the mesh by its server"), out)
	hostsCheck(gone, ssh[gone], "removed: hosts block gone, other lines kept", hosts[gone], 0)
	// Every machine but the last becomes a harness at once, and the last runs
	// the quickstart against each in turn: one machine is one worker. Then
	// the last becomes one, with the first, a harness no more, running it.
	q := oses[len(oses)-1]
	var qMu sync.Mutex
	each(oses[:len(oses)-1], func(o string) { server(ssh, o, q, &qMu, v, prev, llm, hosts[o]) })
	server(ssh, q, oses[0], &qMu, v, prev, llm, hosts[q])
	if t, ok := ssh["windows"]; ok {
		out, err := remote("windows", t, fmt.Sprintf(defender, start.Format(time.RFC3339)))
		check("windows", "Defender: no detection since the run began", err == nil && strings.TrimSpace(out) == "0", out)
	}
	fmt.Printf("%s == %s in all\n", stamp(), time.Since(start).Round(time.Second))
}

// upgrade makes o a harness at prev with a user's data, on the quick tunnel of
// the harness just uninstalled there, updates it to v, and checks v kept the
// providers and the session and steps it, and on Linux admin's sessions drive.
// Then that harness is uninstalled, and wipe takes its Dir.
func upgrade(ssh map[string]string, o, v, prev, llm string) {
	win := o == "windows"
	out, err := remote(o, ssh[o], tunnelOnly[win])
	check(o, "upgrade: Dir empty but for the tunnel", err == nil && strings.TrimSpace(out) == "tunnel.json", out)
	out, err = remote(o, ssh[o], fmt.Sprintf(seed[win], release.DL, prev, llm, prevSession, ask))
	id := strings.TrimPrefix(last(out), "id ")
	check(o, "upgrade: harness at "+prev+", keys and a session that ran", err == nil && strings.Contains(out, "keys-ok") && strings.Contains(out, "ran-ok") && id != "", out)
	if o == "linux" {
		got, err := remote(o, ssh[o], sessionsDrive)
		check(o, "upgrade: sessions drive on admin at "+prev, err == nil && strings.Join(strings.Fields(got), " ") == "ro listed refused", got)
	}
	out, err = remote(o, ssh[o], fmt.Sprintf(upgraded[win], v, id, again))
	f := strings.Fields(out)
	check(o, "upgrade: harness updated to "+v, err == nil && len(f) > 0 && f[0] == v, out)
	check(o, "upgrade: both providers kept", strings.Contains(out, "providers-ok"), out)
	check(o, "upgrade: the session kept", strings.Contains(out, "kept-ok"), out)
	check(o, "upgrade: the session steps at "+v, strings.Contains(out, "stepped-ok"), out)
	if o == "linux" {
		got, err := remote(o, ssh[o], sessionsKept)
		check(o, "upgrade: sessions drive kept", err == nil && strings.TrimSpace(got) == "ok", got)
	}
	if strings.HasPrefix(prev, "v0.6.") {
		got, err := remote(o, ssh[o], migrated[win])
		check(o, "upgrade: config has accounts, the old one kept", err == nil && strings.TrimSpace(got) == "ok", got)
	}
	out, err = remote(o, ssh[o], fmt.Sprintf(uninstall[win], meshGone[o]+"\n"+drivesGone[o]))
	check(o, "upgrade: uninstall leaves nothing", err == nil && strings.TrimSpace(out) == "clean", out)
	out, err = remote(o, ssh[o], wipe[win])
	check(o, "upgrade: wiped, Dir gone", err == nil && strings.TrimSpace(out) == "wiped", out)
}

// server makes o a harness in one line, a first install from no Dir, runs the steps
// without the quickstart (docs/self-hosting.md) against it on q, holding qMu while q is its worker, then
// updates it to prev and back and uninstalls it. Then upgrade. before is o's
// hosts lines from before the run.
func server(ssh map[string]string, o, q string, qMu *sync.Mutex, v, prev, llm string, before []string) {
	win := o == "windows"
	out, err := remote(o, ssh[o], fmt.Sprintf(serverInstall[win], release.DL, v))
	check(o, "harness installed in one line, CLI logged in", err == nil && strings.Contains(out, "mainplane "+v+" installed") && strings.Contains(out, "mp_key_") && strings.Contains(out, "workers-ok"), last(out))
	check(o, "harness: /worker is gone (404)", strings.Contains(out, "worker-404"), last(out))
	check(o, "harness: worker admin joined", strings.Contains(out, "admin-ok"), last(out))
	check(o, "harness: Dir the operator's, sessions in it", strings.Contains(out, "dir-ok"), last(out))
	if o == "linux" {
		got, err := remote(o, ssh[o], sessionsDrive)
		check(o, "harness: sessions drive on admin, read-only", err == nil && strings.Join(strings.Fields(got), " ") == "ro listed refused", got)
	}
	if o == "linux" {
		join := joinLine.FindString(out)
		got, err := remote(o, ssh[o], fmt.Sprintf(tuiQuickstart, llm, join))
		for _, step := range []string{"splash", "providers", "sharing", "connected", "workers", "connectors", "drives", "session", "again", "unsent"} {
			check(o, "TUI quickstart: "+step, err == nil && strings.Contains(got, step+"-ok"), got)
		}
	}
	quick(ssh, q, o, v, llm, out, qMu)
	// A harness before v0.5.0 finds its files elsewhere in Dir and stops,
	// so prev is checked to be placed, and v to run again.
	for _, u := range []string{prev, v} {
		out, err = remote(o, ssh[o], fmt.Sprintf(serverUpdate[win], u))
		f := strings.Fields(out)
		// prev only placed: before v0.5.0 a harness stops on this Dir, so systemctl fails the script
		check(o, "harness updated to "+u, len(f) > 0 && f[0] == u && (u == prev || err == nil && strings.Join(f, " ") == u+" active"), out)
	}
	if win {
		out, err = remote(o, ssh[o], fmt.Sprintf(heldUpdate, prev, v))
		want := fmt.Sprintf("%[1]s %[1]s Running 1\n%[2]s %[2]s Running 2", prev, v)
		check(o, "harness updated to "+prev+" and back with TUIs held from Program Files", err == nil && strings.TrimSpace(out) == want, out)
	}
	out, err = remote(o, ssh[o], fmt.Sprintf(uninstall[win], meshGone[o]+"\n"+drivesGone[o]))
	check(o, "uninstall: no service, binary, state, mesh or drive left", err == nil && strings.TrimSpace(out) == "clean", out)
	hostsCheck(o, ssh[o], "uninstall: hosts block gone, other lines kept", before, 0)
	out, err = remote(o, ssh[o], tailscale[o])
	check(o, "tailscale status works after uninstall", err == nil && strings.TrimSpace(out) == "ok", out)
	upgrade(ssh, o, v, prev, llm)
}

// joinLine finds the network name and device code in what an install printed.
var joinLine = regexp.MustCompile(`[a-z0-9-]+ [0-9A-Z]{4}-[0-9A-Z]{4}`)

// quick runs the steps without the quickstart (docs/self-hosting.md) against the harness just installed on o,
// with the tokens its install printed (out) in lines pointed at v. On o the
// worker and login lines find it already both. On q each runs twice, the
// second time with nothing to do, then step 3 in the login line's shell, and
// q's worker goes again, all holding qMu.
func quick(ssh map[string]string, q, o, v, llm, out string, qMu *sync.Mutex) {
	join, key := joinLine.FindString(out), regexp.MustCompile(`mp_key_\S+`).FindString(out)
	if o == "windows" {
		check(o, "harness: one mainplane, in Program Files", strings.Contains(out, oneWin), last(out))
	}
	line := func(m, token string) (string, error) {
		return remote(m, ssh[m], fmt.Sprintf(install[m == "windows"], release.DL, v, token))
	}
	got, err := line(o, join)
	check(o, "quickstart: worker line, already worker admin", err == nil && strings.Contains(got, "this machine is already worker admin of this mainplane-server"), last(got))
	got, err = line(o, key)
	check(o, "quickstart: login line, already logged in", err == nil && strings.Contains(got, "already logged in to this mainplane-server"), last(got))
	if q == o {
		return
	}
	qMu.Lock()
	defer qMu.Unlock()
	win := q == "windows"
	got, err = line(q, join)
	check(q, "quickstart: worker line joins "+o, err == nil, last(got))
	// the worker says it is joined once the harness has registered it
	for i := 0; i < 180 && !strings.Contains(got, "this machine"); i++ {
		time.Sleep(time.Second)
		got, _ = remote(q, ssh[q], status[win])
	}
	got, err = line(q, join)
	check(q, "quickstart: worker line again, already worker", err == nil && strings.Contains(got, "this machine is already worker "), last(got))
	got, err = line(q, key)
	check(q, "quickstart: login line logs in", err == nil && strings.Contains(got, "logged in"), last(got))
	script := fmt.Sprintf(install[win], release.DL, v, key) + "\n" + fmt.Sprintf(quickstart[win], llm, session, ask)
	if win {
		script += "\n" + oneCLI
	}
	got, err = remote(q, ssh[q], script)
	check(q, "quickstart: login line again, already logged in", strings.Contains(got, "already logged in to this mainplane-server"), fmt.Sprint(err))
	check(q, "quickstart: key, new, chat with no id follows it", strings.Contains(got, "key-ok") && strings.Contains(got, "chat-ok"), fmt.Sprint(err))
	check(q, "quickstart: the session ran 6*7 on admin, said 42", strings.Contains(got, "exit=0\n42\n") && strings.Contains(got, "  text\n42\n"), got)
	if win {
		check(q, "quickstart: one mainplane, in Program Files", strings.Contains(got, oneWin), last(got))
	}
	got, err = remote(q, ssh[q], workerUninstall[win])
	check(q, "quickstart: worker uninstalled", err == nil && strings.Contains(got, "mainplane uninstalled"), last(got))
}

// remote runs script on a machine: sh on Linux and macOS, and Windows
// PowerShell on Windows, encoded so the ssh server's cmd leaves it alone.
func remote(goos, target, script string) (string, error) {
	cmd := exec.Command("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=30", target, "sh -s")
	cmd.Stdin = strings.NewReader(script)
	if goos == "windows" {
		u := utf16.Encode([]rune("$ProgressPreference = 'SilentlyContinue'\n" + script))
		b := make([]byte, 2*len(u))
		for i, c := range u {
			binary.LittleEndian.PutUint16(b[2*i:], c)
		}
		cmd = exec.Command("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=30", target, "powershell -NoProfile -EncodedCommand "+base64.StdEncoding.EncodeToString(b))
	}
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	return strings.ReplaceAll(string(out), "\r", ""), err
}

func last(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return l[len(l)-1]
}

// joined checks machine o is on the mesh as its operator would look: the
// interface with its address, a hosts block of n nodes with every other line
// as before, and Tailscale working beside it.
func joined(o, target string, before []string, n int) {
	out, err := remote(o, target, meshUp[o])
	check(o, "mesh: interface up with an fd7c address", err == nil && strings.Contains(out, " fd7c:"), out)
	hostsCheck(o, target, "mesh: hosts block of every node, other lines kept", before, n)
	out, err = remote(o, target, tailscale[o])
	check(o, "tailscale status works beside the mesh", err == nil && strings.TrimSpace(out) == "ok", out)
}

// hostsCheck checks the hosts file on o: every line outside the block as
// before, and n lines in the block, each an fd7c address, the long name and the short name if the machine does not use it.
func hostsCheck(o, target, what string, before []string, n int) {
	out, err := remote(o, target, hostsFile[o == "windows"])
	rest, block := hostsLines(out)
	ok := err == nil && slices.Equal(rest, before) && len(block) == n
	for _, l := range block {
		f := strings.Fields(l) // the short name is left out when the machine uses it (#475)
		ok = ok && strings.HasPrefix(l, "fd7c:") && (len(f) == 2 || len(f) == 3)
	}
	check(o, what, ok, fmt.Sprintf("block %q; %d other lines, %d before %v", block, len(rest), len(before), err))
}

// hostsLines splits a hosts file into the lines outside the mainplane block
// and those in it, blank lines and line ends aside: Tailscale on Windows
// rewrites the file with CRLF.
func hostsLines(s string) (rest, block []string) {
	in := false
	for _, l := range strings.Split(strings.TrimPrefix(s, "\ufeff"), "\n") {
		switch l = strings.TrimSpace(l); {
		case l == "# mainplane begin":
			in = true
		case l == "# mainplane end":
			in = false
		case l == "":
		case in:
			block = append(block, l)
		default:
			rest = append(rest, l)
		}
	}
	return rest, block
}

// names is each node's long name in a hosts block, by name. The name is
// taken from the long name, since the block leaves out a short name that the
// machine already uses (#475).
func names(block []string) map[string]string {
	m := map[string]string{}
	for _, l := range block {
		if f := strings.Fields(l); len(f) >= 2 {
			if n, _, ok := strings.Cut(f[1], "--"); ok {
				m[n] = f[1]
			}
		}
	}
	return m
}

// dir is this user's own, so no one else can plant the cloudflared fetch
// runs from it, or read the harness key.
func dir() string {
	cache, err := os.UserCacheDir()
	if err != nil {
		log.Fatal(err)
	}
	return filepath.Join(cache, "mainplane-e2e")
}

// dropOld removes the quick tunnel saved in file by a run that ended over 5
// minutes ago, which is the file's time. Cloudflare drops one after about 10
// minutes without a connection, and a run keeps the first URL it gets.
func dropOld(file string) error {
	if s, err := os.Stat(file); err == nil && time.Since(s.ModTime()) > 5*time.Minute {
		return os.Remove(file)
	}
	return nil
}

// key is the run's harness key, the same in every phase.
func key() ed25519.PrivateKey {
	k, err := pointer.Key(filepath.Join(dir(), "harness.key"))
	if err != nil {
		log.Fatal(err)
	}
	return k
}

// phase is a harness at version v, reached at url, until one worker for each
// OS connects, or is refused with text, then checks each in full when mode
// is check. As the real one, it coordinates and relays the mesh, and its own
// node there, with its keys in dir, takes the workers. Its log, the mesh's
// mostly, goes to harness.log in dir.
func phase(listen, url, code, v string, oses []string, mode, text string) {
	version.V = v
	f, err := os.OpenFile(filepath.Join(dir(), "harness.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		log.Fatal(err)
	}
	log.SetOutput(f)
	die := log.New(os.Stderr, "", log.LstdFlags) // the gate sees why a phase ended
	secret := auth.Secret(key(), code)
	coord, err := coordinator.New(dir(), key(), listen, func(s, _ string) (string, error) {
		if s != secret {
			return "", errors.New("join secret refused")
		}
		return "", nil
	})
	if err != nil {
		die.Fatal(err)
	}
	coord.Relay(url)
	derp := relay.New()
	derp.SetVerifyClientFunc(coord.Known)
	mux := http.NewServeMux()
	mux.Handle("/id", pointer.ID(key(), func() string { return url }, coord.Public().String()))
	mux.Handle("POST /join", auth.JoinHandler(key(), pointer.Encode(key()), func() (string, error) { return code, nil }, &auth.Limit{}))
	p := harness.NewPool(coord.Desired, func(string) string { return "" })
	coord.Gone = p.Drop
	coord.Handle(mux)
	relay.Handle(mux, derp)
	if text == "kept" { // as a harness's config says before any worker is back
		b, err := os.ReadFile(served())
		if err != nil {
			die.Fatal(err)
		}
		coord.SetDrives(map[string]coordinator.Drive{driveName: {Server: string(b), Workers: []string{"*"}}})
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		die.Fatal(err)
	}
	go func() { die.Fatal(http.Serve(ln, mux)) }()
	go func() {
		ls, err := coord.Listen(context.Background(), filepath.Join(dir(), "mesh"), "http://"+listen, worker.Port)
		if err == nil {
			err = p.Serve(ls[0], coord.Node)
		}
		die.Fatal(err)
	}()
	fmt.Printf("%s == harness %s: %s %s\n", stamp(), v, mode, text)
	start := time.Now()
	got := map[string]api.Listed{}
	for len(got) < len(oses) {
		if time.Since(start) > phaseWait {
			check(strings.Join(oses, ","), "every worker in "+phaseWait.String(), false, fmt.Sprint(p.List()))
			os.Exit(1)
		}
		time.Sleep(time.Second)
		for _, l := range p.List() {
			ok := l.Refused == ""
			if mode == "refused" {
				ok = strings.Contains(l.Refused, text)
			}
			if _, seen := got[l.OS]; ok && !seen && slices.Contains(oses, l.OS) {
				got[l.OS] = l
				what := map[string]string{"refused": "listed refused", "restart": "back within " + restartWait.String() + " at " + v}[mode]
				check(l.OS, cmp.Or(what, "connected at "+v), mode != "restart" || time.Since(start) < restartWait, fmt.Sprintf("%.0fs %s %s %s", time.Since(start).Seconds(), l.Name, l.Version, l.Refused))
			}
		}
	}
	if mode == "check" {
		unlinked(p, got, oses)
	}
	link(coord, p, got, oses)
	switch mode {
	case "check":
		each(oses, func(o string) {
			r, ok := p.Get(got[o].Name)
			check(o, "still connected", ok, got[o].Name)
			if ok {
				checks(r, o)
			}
		})
		mesh(p, got, oses)
		peers, err := ephemeral(listen, secret)
		check("mesh", "an ephemeral node sees only the harness", err == nil && slices.Equal(peers, []string{worker.Harness}), fmt.Sprint(peers, err))
		drives(coord, p, got, oses)
	case "remove":
		remove(coord, p, got, oses, text)
	case "connect":
		driveKept(coord, p, got, oses, text)
	}
	if failed {
		os.Exit(1)
	}
	os.Exit(0)
}

// checks is what a worker must do and refuse over the protocol.
func checks(r *harness.Remote, goos string) {
	ctx := context.Background()
	defer func() { _ = r.Kill(ctx, "e2e") }()
	sh := func(code string) (string, error) {
		o, err := r.Run(ctx, "e2e", "", code, 0)
		if err == nil && o.Exit != 0 {
			err = fmt.Errorf("exit %d", o.Exit)
		}
		return strings.ReplaceAll(string(o.Body), "\r", ""), err
	}
	scratch := r.Scratch
	file := path.Join(strings.ReplaceAll(scratch, `\`, "/"), "e2e", "hello.txt")
	big := "seq 1 60000"
	if goos == "windows" {
		big = "1..60000"
		out, err := sh("whoami; $HOME; (Get-Location).Path")
		l := strings.Fields(out)
		check(goos, "run: home is cwd and scratch's parent", err == nil && len(l) == 3 && l[1] == l[2] && strings.EqualFold(l[1]+`\.mainplane`, scratch), fmt.Sprint(out, err))
		out, _ = sh("(Get-Process -Id $PID).SessionId")
		check(goos, "run: in a logon session, not session 0", strings.TrimSpace(out) != "0", out)
		out, _ = sh("whoami /groups | Select-String 'Mandatory Level' | ForEach-Object { ($_ -split '\\s{2,}')[0] }")
		check(goos, "run: unelevated", strings.Contains(out, "Medium"), out)
		out, _ = sh("$p = Start-Process charmap -PassThru; Start-Sleep 3; $p.Refresh(); $p.MainWindowHandle -ne 0; Stop-Process $p")
		check(goos, "run: a GUI window shows on the desktop", strings.TrimSpace(out) == "True", out)
		_, err = r.Read(ctx, `C:\ProgramData\mainplane\join`)
		check(goos, "read the service's join token refused", err != nil, fmt.Sprint(err))
		err = r.Write(ctx, `C:\Program Files\mainplane\mainplane.exe`, []byte("x"))
		check(goos, "write the service binary refused", err != nil, fmt.Sprint(err))
	} else {
		out, err := sh("id -un; id -u; echo $HOME; pwd")
		l := strings.Fields(out)
		check(goos, "run: not root", err == nil && len(l) == 4 && l[1] != "0", out)
		check(goos, "run: home is cwd and scratch's parent", len(l) == 4 && l[2] == l[3] && path.Dir(scratch) == l[2], out)
		_, err = r.Read(ctx, map[string]string{"linux": "/var/lib/mainplane/join", "darwin": "/Library/Application Support/mainplane/join"}[goos])
		check(goos, "read the service's join token refused", err != nil, fmt.Sprint(err))
		err = r.Write(ctx, "/usr/local/bin/mainplane-e2e", []byte("x"))
		check(goos, "write /usr/local/bin refused", err != nil, fmt.Sprint(err))
		out, _ = sh("echo x > /usr/local/bin/mainplane 2>&1; echo $?")
		check(goos, "run: replace the binary refused", strings.TrimSpace(last(out)) != "0", out)
	}
	err := r.Write(ctx, file, []byte("hi from the harness\n"))
	check(goos, "write to scratch", err == nil, fmt.Sprint(err))
	b, err := r.Read(ctx, file)
	check(goos, "read it back", err == nil && string(b) == "hi from the harness\n", fmt.Sprintf("%q %v", b, err))
	o, err := r.Run(ctx, "e2e", "", big, 0)
	check(goos, "big output spills to a file", err == nil && o.Full != "", o.Full)
	b, err = r.Read(ctx, o.Full)
	check(goos, "spill file readable", err == nil && strings.Count(string(b), "\n") >= 60000, fmt.Sprintf("%d bytes %v", len(b), err))
	js := func(code string) (string, error) {
		o, err := r.Run(ctx, "e2e", "js", code, 0)
		if err == nil && o.Exit != 0 {
			err = fmt.Errorf("exit %d", o.Exit)
		}
		return strings.TrimSpace(strings.ReplaceAll(string(o.Body), "\r", "")), err
	}
	check(goos, "js: listed", slices.Contains(r.Interps, "js"), strings.Join(r.Interps, " "))
	out, err := js("globalThis.n = 41; return process.versions.bun")
	check(goos, "js: runs the pinned Bun", err == nil && out == worker.BunVersion, fmt.Sprint(out, err))
	out, err = js("return n + 1")
	check(goos, "js: globalThis lasts between runs", err == nil && out == "42", fmt.Sprint(out, err))
	out, err = js(fmt.Sprintf("const cdp = await import(%q); return typeof cdp.connect", scratch+"/js/cdp.js"))
	check(goos, "js: cdp.js imports", err == nil && out == "function", fmt.Sprint(out, err))
	out, err = js(fmt.Sprintf(`const video = await import(%q), tiny = %q
const p = Bun.spawnSync([await video.ffmpeg(), "-nostdin", "-y", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=160x120:rate=10:duration=3", "-c:v", "mjpeg", tiny])
if (p.exitCode) throw new Error(p.stderr.toString())
const [head, ...images] = (await video.grid(tiny)).split("\n")
return head.split(",")[0] + ", " + images.length + " image of " + (await import("node:fs")).statSync(images[0]).size + " bytes"`, scratch+"/js/video.js", scratch+"/e2e-video.mov"))
	check(goos, "js: video.js makes a grid of a tiny mp4", err == nil && strings.HasPrefix(out, "3 frames at 1 fps from 0 to 3 s, 1 image of ") && !strings.HasSuffix(out, " 0 bytes"), fmt.Sprint(out, err))
	if goos != "windows" {
		bun := path.Join(scratch, "js", "bun")
		out, _ := sh("stat -c %U " + file + " " + o.Full + " " + bun + " 2>/dev/null || stat -f %Su " + file + " " + o.Full + " " + bun + "; id -un")
		f := strings.Fields(out)
		check(goos, "written, spilled, and js files owned by the operator", len(f) == 4 && f[0] == f[3] && f[1] == f[3] && f[2] == f[3], out)
	}
}

// mesh checks the workers on the mesh, each as its operator: it reaches every
// other worker by the long name in its hosts block, which on Windows is the
// name Tailscale's do not shadow, and mainplane status lists every node with
// its harness responsive. No node offers a Tailscale or mesh address as an endpoint,
// in the registry or as a direct path. One machine at a time: two peers that
// first ping each other at once wait 5-10s for a path, past ping's deadline.
func mesh(p *harness.Pool, got map[string]api.Listed, oses []string) {
	ctx := context.Background()
	var bad []string
	for _, o := range oses {
		r, ok := p.Get(got[o].Name)
		if !ok {
			continue // "still connected" failed
		}
		win := o == "windows"
		sh := func(code string) string {
			out, _ := r.Run(ctx, "e2e-mesh", "", code, 0)
			return strings.ReplaceAll(string(out.Body), "\r", "")
		}
		b, err := r.Read(ctx, hostsPath[win])
		_, block := hostsLines(string(b))
		long := names(block)
		want := []string{worker.Harness}
		for _, q := range oses {
			if q == o {
				continue
			}
			want = append(want, got[q].Name)
			out := sh(fmt.Sprintf(ping[o], long[got[q].Name]))
			replied := slices.ContainsFunc(strings.Split(out, "\n"), func(l string) bool { return strings.Contains(l, "fd7c:") && strings.Contains(l, "time") })
			check(o, "mesh: reach "+q+" as "+long[got[q].Name], err == nil && replied, last(out))
		}
		out := sh(status[win])
		listed, paths := parseStatus(out)
		ok = strings.Contains(out, "this machine") && !strings.Contains(out, "server unresponsive")
		for _, n := range want {
			ok = ok && listed[n]
		}
		check(o, "mesh: status lists every node, harness responsive", ok, out)
		for _, s := range paths {
			if a, err := netip.ParseAddrPort(s); err != nil || tailnet(a.Addr()) {
				bad = append(bad, o+" path "+s)
			}
		}
	}
	b, err := os.ReadFile(filepath.Join(dir(), "nodes.json"))
	var st struct {
		Nodes []struct {
			Name      string
			Endpoints []netip.AddrPort
		}
	}
	err = errors.Join(err, json.Unmarshal(b, &st))
	n := 0
	for _, nd := range st.Nodes {
		for _, e := range nd.Endpoints {
			if n++; tailnet(e.Addr()) {
				bad = append(bad, nd.Name+" endpoint "+e.String())
			}
		}
	}
	check("mesh", "no endpoint in Tailscale's ranges or the mesh", err == nil && n > 0 && len(bad) == 0, fmt.Sprint(n, " endpoints ", bad, err))
}

// unlinked checks that each worker, with no links, has only itself and the
// harness in its hosts block, once the block is written.
func unlinked(p *harness.Pool, got map[string]api.Listed, oses []string) {
	for _, o := range oses {
		r, ok := p.Get(got[o].Name)
		if !ok {
			continue
		}
		var block []string
		for start := time.Now(); len(block) < 2 && time.Since(start) < removeWait; time.Sleep(200 * time.Millisecond) {
			b, _ := r.Read(context.Background(), hostsPath[o == "windows"])
			_, block = hostsLines(string(b))
		}
		_, h := names(block)[worker.Harness]
		check(o, "mesh: no links, sees only the harness", len(block) == 2 && h, fmt.Sprint(block))
	}
}

// link makes every worker see every other, as links in a config do, and
// waits until each one's hosts block lists every node. It reads the block over
// ssh, not through the worker: a prev worker may be one that cannot read files
// as its operator, as v0.5.3 on macOS 26.6 cannot (#122).
func link(coord *coordinator.Coordinator, p *harness.Pool, got map[string]api.Listed, oses []string) {
	var pairs [][2]string
	for _, a := range oses {
		for _, b := range oses {
			if a < b {
				pairs = append(pairs, [2]string{got[a].Name, got[b].Name})
			}
		}
	}
	coord.Link(pairs)
	ssh := map[string]string{}
	for _, t := range strings.Fields(os.Getenv("E2E_TARGETS")) {
		o, host, _ := strings.Cut(t, "=")
		ssh[o] = host
	}
	for _, o := range oses {
		var block []string
		var err error
		for start := time.Now(); len(block) != len(oses)+1 && time.Since(start) < removeWait; time.Sleep(200 * time.Millisecond) {
			var out string
			out, err = remote(o, ssh[o], hostsFile[o == "windows"])
			_, block = hostsLines(out)
		}
		check(o, "mesh: linked, sees every node", len(block) == len(oses)+1, fmt.Sprint(block, err))
	}
}

// drives checks a drive the Linux worker serves to every worker: mounted at
// its OS's path on each, a file written on each read on every other, a lock
// held on the macOS client refusing the Windows client's and the other way,
// then removal.
func drives(coord *coordinator.Coordinator, p *harness.Pool, got map[string]api.Listed, oses []string) {
	if !slices.Contains(oses, "linux") {
		return
	}
	d := drive{coord: coord, p: p, got: got, at: map[string]string{}, session: "e2e-drives"}
	var all []string
	for _, o := range oses {
		all = append(all, got[o].Name)
	}
	d.set(all...)
	d.mount(oses, "")
	if slices.Contains(oses, "darwin") && slices.Contains(oses, "windows") {
		each([]string{"darwin", "windows"}, func(h string) { d.lock(h, map[string]string{"darwin": "windows", "windows": "darwin"}[h]) })
	}
	d.remove(oses)
}

// served is the file with the name of the worker that serves the drive at
// prev, for the phase at v.
func served() string { return filepath.Join(dir(), "drive-server") }

// driveKept leaves a drive mounted on every worker at prev (text mount), and
// checks at v (text kept), which the workers updated to with the drive
// mounted, that each still has it, its files, and new ones. Then it goes.
func driveKept(coord *coordinator.Coordinator, p *harness.Pool, got map[string]api.Listed, oses []string, text string) {
	if !slices.Contains(oses, "linux") {
		return
	}
	d := drive{coord: coord, p: p, got: got, at: map[string]string{}, session: "e2e-" + text}
	if text == "mount" {
		err := os.WriteFile(served(), []byte(got["linux"].Name), 0o600)
		check("drive", "its server kept for the next phase", err == nil, fmt.Sprint(err))
		d.set("*")
		d.mount(oses, "-prev")
		d.kill(oses)
		return
	}
	d.find(oses) // before mount's writes: the files from prev
	d.reads(oses, "-prev")
	d.mount(oses, "-kept")
	d.remove(oses)
}

// find waits for the drive on every worker, at its OS's path.
func (d drive) find(oses []string) {
	for _, o := range oses {
		m, ok := d.wait(o, false)
		want := map[string]string{"linux": "/drives/" + driveName, "darwin": "/Volumes/" + driveName}[o]
		d.at[o] = m.Path + "/"
		if o == "windows" {
			want, d.at[o] = m.Path, m.Path
			ok = ok && len(m.Path) == 3 && strings.HasSuffix(m.Path, `:\`)
		}
		check(o, "drive: mounted at its OS's path", ok && m.Path == want, fmt.Sprint(m))
	}
}

// mount finds the drive, writes a file on each worker, named with tag, and
// reads it on every other.
func (d drive) mount(oses []string, tag string) {
	d.find(oses)
	for _, o := range oses {
		_, err := d.sh(o, fmt.Sprintf(put[o == "windows"], d.at[o]+o+tag+".txt", "from "+o+tag))
		check(o, "drive: write a file", err == nil, fmt.Sprint(err))
	}
	d.reads(oses, tag)
}

// reads checks every worker reads what every other wrote with tag.
func (d drive) reads(oses []string, tag string) {
	each(oses, func(o string) {
		for _, q := range oses {
			if q != o {
				d.read(o, q+tag)
			}
		}
	})
}

// remove takes the drive away: the clients' mounts and mappings go, then the
// server's exports, smbd and bind mount.
func (d drive) remove(oses []string) {
	d.kill(oses)         // nothing of ours holds the drive open
	d.session += "-gone" // a killed session's next run begins with "environment was reset"
	d.set(d.got["linux"].Name)
	for _, o := range oses {
		if o != "linux" {
			_, ok := d.wait(o, true)
			out, err := d.sh(o, unmounted[o])
			check(o, "drive: removed from it, unmounted", ok && out == "", fmt.Sprint(out, err))
		}
	}
	d.set()
	_, ok := d.wait("linux", true)
	out, err := d.sh("linux", unserved)
	check("linux", "drive: serves none, no exports, smbd or mount", ok && out == "", fmt.Sprint(out, err))
	d.kill(oses)
}

// The drive the e2e func serves.
const driveName = "e2e"

type drive struct {
	coord   *coordinator.Coordinator
	p       *harness.Pool
	got     map[string]api.Listed
	at      map[string]string // the drive's path on each OS, with its separator
	session string            // the session its shells run in
}

// set serves the drive from the Linux worker to workers, none: no drive.
func (d drive) set(workers ...string) {
	ds := map[string]coordinator.Drive{}
	if len(workers) > 0 {
		ds[driveName] = coordinator.Drive{Server: d.got["linux"].Name, Workers: workers}
	}
	for _, err := range d.coord.SetDrives(ds) {
		check("drive", "config applied", false, err.Error())
	}
	d.p.Resend()
}

func (d drive) sh(o, code string) (string, error) {
	r, ok := d.p.Get(d.got[o].Name)
	if !ok {
		return "", errors.New("not connected")
	}
	out, err := r.Run(context.Background(), d.session, "", code, 0)
	if err == nil && out.Exit != 0 {
		err = fmt.Errorf("exit %d", out.Exit)
	}
	return strings.TrimSpace(strings.ReplaceAll(string(out.Body), "\r", "")), err
}

func (d drive) kill(oses []string) {
	for _, o := range oses {
		if r, ok := d.p.Get(d.got[o].Name); ok {
			_ = r.Kill(context.Background(), d.session)
			_ = r.Kill(context.Background(), d.session+"-hold")
		}
	}
}

// wait is o's mount of the drive once it is mounted, or, when gone, once o
// has nothing of it.
func (d drive) wait(o string, gone bool) (worker.Drive, bool) {
	for start := time.Now(); time.Since(start) < driveWait; time.Sleep(time.Second) {
		r, ok := d.p.Get(d.got[o].Name)
		if !ok {
			break
		}
		ds := r.Drives()
		i := slices.IndexFunc(ds, func(m worker.Drive) bool { return m.Name == driveName && (gone || !m.Serve) })
		if gone && i < 0 {
			return worker.Drive{}, true
		}
		if !gone && i >= 0 && ds[i].State == worker.Mounted {
			return ds[i], true
		}
	}
	return worker.Drive{}, false
}

// read checks o reads the file q wrote, within driveLag.
func (d drive) read(o, q string) {
	var out string
	for start := time.Now(); out != "from "+q && time.Since(start) < driveLag; time.Sleep(time.Second) {
		out, _ = d.sh(o, fmt.Sprintf(cat[o == "windows"], d.at[o]+q+".txt"))
	}
	check(o, "drive: reads what "+q+" wrote", out == "from "+q, out)
}

// lock checks a lock h holds refuses t's, once t sees h has it, and t
// takes it once h let go. h holds it in a session of its own, so t's lock
// on h, checked at the same time, does not wait behind it.
func (d drive) lock(h, t string) {
	f := "lock-" + h
	held := make(chan error, 1)
	go func() {
		hold := d
		hold.session += "-hold"
		_, err := hold.sh(h, fmt.Sprintf(lockHold[h], d.at[h]+f))
		held <- err
	}()
	var seen string
	for start := time.Now(); seen != "yes" && time.Since(start) < lockWait; time.Sleep(time.Second) {
		seen, _ = d.sh(t, fmt.Sprintf(exists[t == "windows"], d.at[t]+f+".held"))
	}
	busy, _ := d.sh(t, fmt.Sprintf(lockTry[t], d.at[t]+f))
	err := <-held
	free, _ := d.sh(t, fmt.Sprintf(lockTry[t], d.at[t]+f))
	check(t, "drive: lock refused while "+h+" holds one", seen == "yes" && err == nil && busy == "refused" && free == "locked", fmt.Sprint(seen, " ", busy, " then ", free, " ", err))
}

// tailnet is whether a is in Tailscale's ranges or the mesh's own: a path
// over either would ride a tunnel inside a tunnel.
func tailnet(a netip.Addr) bool { return tsaddr.IsTailscaleIP(a) || mpmesh.Prefix.Contains(a) }

// parseStatus reads mainplane status: the names on it, and each direct path.
func parseStatus(out string) (listed map[string]bool, paths []string) {
	listed = map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) > 0 {
			listed[f[0]] = true
		}
		if len(f) >= 4 && f[2] == "direct" {
			paths = append(paths, strings.TrimSuffix(f[3], ","))
		}
	}
	return listed, paths
}

// ephemeral joins a node that asks to be ephemeral, in userspace in this
// process, and returns the names of the peers it sees. Persistent workers
// must not see it either, which each one's hosts block shows after the phase.
func ephemeral(listen, secret string) ([]string, error) {
	d := filepath.Join(dir(), "ephemeral")
	if err := os.RemoveAll(d); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := &tsnet.Server{Dir: d, Hostname: "e2e-ephemeral", ControlURL: "http://" + listen, AuthKey: secret, Ephemeral: true, Logf: log.Printf, UserLogf: log.Printf}
	defer func() { _ = s.Close() }()
	if _, err := s.Up(ctx); err != nil {
		return nil, err
	}
	lc, err := s.LocalClient()
	if err != nil {
		return nil, err
	}
	st, err := lc.Status(ctx)
	if err != nil {
		return nil, err
	}
	var peers []string
	for _, p := range st.Peer {
		peers = append(peers, p.HostName)
	}
	return peers, nil
}

// remove takes the worker on goos off the mesh, as mainplane worker remove
// does. Every other worker's hosts block loses it within removeWait, and it
// does not come back to the pool.
func remove(coord *coordinator.Coordinator, p *harness.Pool, got map[string]api.Listed, oses []string, goos string) {
	ctx := context.Background()
	name := got[goos].Name
	err := coord.Remove(name)
	p.Drop(name)
	check(goos, "worker remove "+name, err == nil, fmt.Sprint(err))
	start := time.Now()
	for _, o := range oses {
		r, ok := p.Get(got[o].Name)
		if o == goos || !ok {
			continue
		}
		lost := false
		for !lost && time.Since(start) < removeWait {
			b, err := r.Read(ctx, hostsPath[o == "windows"])
			_, block := hostsLines(string(b))
			if _, in := names(block)[name]; err == nil && !in {
				lost = true
			} else {
				time.Sleep(200 * time.Millisecond)
			}
		}
		check(o, "mesh: "+name+" gone from the hosts block", lost, fmt.Sprintf("%.1fs", time.Since(start).Seconds()))
	}
	time.Sleep(linger)
	_, back := p.Get(name)
	check(goos, "removed: not back in the pool", !back, name)
}
