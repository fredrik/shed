package vm

// shedian is the plain one: Debian 13 as upstream ships it, plus the
// little that a machine you ssh into needs and a container image leaves
// out. No toolchains, no shell setup, no opinions -- that is sheduntu's
// job. Reach for it when you want to see how something behaves on a clean
// Debian, or to build up from nothing.
//
// Compared with booting debian:13 straight from the registry, it has the
// dev login user with passwordless sudo (so sessions do not land in a
// root shell), TLS roots and curl, and the handful of tools (ps, ip,
// ping, less, an editor, an ssh client) the container image strips.
//
// It is one of shed's baked images; baked.go has the machinery and the
// cache-key rules. Debian point releases are picked up by bumping
// version.
var shedian = bakedImage{
	name:    "shedian",
	base:    "debian:13",
	version: "v1", // bump to force a rebake (e.g. for a Debian point release)
	script:  func() string { return spliceTerminfo(shedianScript) },
}

const shedianScript = `set -eux
apt-get update
apt-get install -y --no-install-recommends \
  ca-certificates curl sudo procps less nano \
  iproute2 iputils-ping openssh-client
apt-get clean

# Ghostty's terminfo, system-wide, for the reason sheduntu's recipe gives:
# without it a VM recreated under a name Ghostty has cached gets
# TERM=xterm-ghostty with nothing to back it. This is about being
# reachable over ssh, not taste, so the plain image has it too.
tic -x -o /usr/share/terminfo - <<'TERMINFO'
@@XTERM_GHOSTTY_TERMINFO@@
TERMINFO

# The default login user: uid 1000, passwordless sudo, and Debian's own
# bash with Debian's own skel -- nothing of ours in the home directory.
useradd -m -u 1000 -s /bin/bash dev
usermod -aG sudo dev
echo 'dev ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/dev
chmod 440 /etc/sudoers.d/dev

# printf %b for the escapes: the agent writes this file verbatim, and only
# to pty sessions, so the colour is safe.
printf '%b' '
  \033[1;36mshedian\033[0m \033[2m-- Debian 13 (shed build), Linux <kernel>\033[0m

  This microVM is yours: persistent disk, apt works.
  Read more about shedian at https://github.com/fredrik/shed

' > /etc/motd
`
