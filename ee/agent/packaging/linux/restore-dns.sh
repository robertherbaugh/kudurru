#!/bin/sh
# Puts the DNS settings back after the agent has ended, without the agent
# (dev-docs/device-agent.md 13). systemd runs it after every end, a crash included. In a
# closed group it does nothing: names must not reach the network's DNS. Only
# "kudurru-agent uninstall", "leave" or "restore" end that.
#
# What other programs wrote is copied here and never run, sourced or expanded (11.10,
# rule 4). The agent keeps the copies in its state folder, which only root can open.
set -u
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
umask 022

state=/var/lib/kudurru-agent
resolv=/etc/resolv.conf
saved=$state/resolv.conf.saved
marker='# Written by the Kudurru Agent, which puts the original back when it stops.'

if [ -e "$state/sticky" ]; then
	exit 0
fi

say() { printf 'kudurru-agent: %s\n' "$1" >&2; }

# ours reports whether /etc/resolv.conf is still the file of the agent.
ours() {
	[ -f "$resolv" ] && [ ! -L "$resolv" ] || return 1
	first=
	IFS= read -r first <"$resolv" || [ -n "$first" ] || return 1
	[ "$first" = "$marker" ]
}

# What a kill in the middle of writing left behind.
rm -f "$resolv".kudurru-*

if ours; then
	new=$resolv.kudurru-restore
	if [ -f "$saved" ] || [ -L "$saved" ]; then
		if cp -P -p "$saved" "$new" && mv -f "$new" "$resolv" 2>/dev/null; then
			say 'the DNS settings are as they were'
		else
			# Something is mounted there, or the disk is full, so the file can only be written in
			# place. It is longer than the original and gets shorter last: emptied first, it could
			# stay empty.
			rm -f "$new"
			if [ ! -L "$saved" ] && cat "$saved" 1<>"$resolv" && truncate -r "$saved" "$resolv"; then
				chmod --reference="$saved" "$resolv" 2>/dev/null
				say 'the DNS settings are as they were'
			else
				say "$resolv could not be restored"
			fi
		fi
		if [ -e /sys/fs/selinux/enforce ] && command -v restorecon >/dev/null; then
			restorecon "$resolv"
		fi
	elif [ -e "$state/resolv.conf.absent" ]; then
		rm -f "$resolv"
	fi
fi

# The packet filter of strict mode, and the link of a group that was closed before.
if command -v nft >/dev/null && nft list table inet kudurru_agent >/dev/null 2>&1; then
	nft delete table inet kudurru_agent
fi
if [ -e /sys/class/net/kudurru0 ] && command -v ip >/dev/null; then
	ip link delete kudurru0 2>/dev/null
fi
exit 0
