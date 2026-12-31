#!/bin/sh
# Ends the enrollment and puts the DNS settings back before the package is removed, and does
# nothing on an upgrade. It never fails: half of a package is worse than a report
# (dev-docs/device-agent.md 11.9).
set -u
case "${1-}" in
	upgrade | failed-upgrade | deconfigure | 1) exit 0 ;; # rpm passes how many packages stay
esac

state=/var/lib/kudurru-agent
# A shell runs an empty file, which a power cut can leave, without an error. So the files
# say whether the program did its work.
if ! /usr/bin/kudurru-agent uninstall --package || [ -e "$state/state.json" ] || [ -e "$state/journal.json" ]; then
	# Without the program: the files in the state folder are enough.
	if command -v systemctl >/dev/null 2>&1; then
		systemctl stop kudurru-agent.service >/dev/null 2>&1
	fi
	rm -f "$state/sticky"
	/usr/lib/kudurru-agent/restore-dns.sh
	# The enrollment and the copies stay. The next installation starts the service again, which
	# goes on with both.
	if [ -d "$state" ]; then
		: >"$state/removed"
	fi
	echo "kudurru-agent: the agent could not end its enrollment, so $state stays. The DNS settings were restored from the copy there; look at /etc/resolv.conf." >&2
fi
if command -v systemctl >/dev/null 2>&1; then
	systemctl disable --now --quiet kudurru-agent.service >/dev/null 2>&1
fi
exit 0
