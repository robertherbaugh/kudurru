#!/bin/sh
# Starts the service after an installation, and again after an upgrade (deb and rpm). It
# runs idle and changes no DNS setting before the computer is enrolled
# (dev-docs/device-agent.md 15.1).
set -u
unit=kudurru-agent.service

if ! command -v systemctl >/dev/null 2>&1; then
	echo 'kudurru-agent: there is no systemd here; start "kudurru-agent run" at every boot yourself.' >&2
	exit 0
fi

# A copy of the program from "kudurru-agent install" has a unit in /etc, which would hide the
# one of this package and go on starting the old program. The enrollment stays.
copy=/opt/kudurru-agent/bin/kudurru-agent
own=/etc/systemd/system/$unit
if [ -f "$own" ] && [ ! -L "$own" ] && grep -q "^ExecStart=$copy " "$own"; then
	was=$(systemctl is-enabled "$unit" 2>/dev/null)
	systemctl disable --quiet "$unit" || true
	rm -f "$own" /etc/udev/rules.d/80-kudurru-agent.rules /etc/systemd/network/00-kudurru-agent.network
	rm -rf /opt/kudurru-agent
	[ "$was" != enabled ] || systemctl enable --quiet "$unit" || true
fi

# The state folder is there after the first start and goes with the removal. So a service
# that an administrator has turned off stays off after an upgrade. A removal that had to
# leave the folder has turned the service off itself, and left a note there.
state=/var/lib/kudurru-agent
fresh=no
if [ ! -e "$state" ] || [ -e "$state/removed" ]; then
	fresh=yes
	rm -f "$state/removed"
	systemctl enable --quiet "$unit" || true
fi

# In a chroot or an image build the service starts at the first boot.
[ -d /run/systemd/system ] || exit 0

systemctl daemon-reload || true
if command -v udevadm >/dev/null 2>&1; then
	udevadm control --reload >/dev/null 2>&1 || true
fi
if systemctl is-active --quiet systemd-networkd.service; then
	networkctl reload >/dev/null 2>&1 || true
fi
if [ "$fresh" = yes ]; then
	known=no
	[ ! -e "$state/secret.bin" ] || known=yes
	systemctl start "$unit" || true
	if [ "$known" = yes ]; then
		echo 'kudurru-agent: the service runs with the enrollment of the last installation; see "kudurru-agent status".'
	elif grep -q '"EnrollmentLink": *"[^"]' /etc/kudurru-agent/managed.json 2>/dev/null; then
		echo 'kudurru-agent: the service enrolls this computer with the link in /etc/kudurru-agent/managed.json; see "kudurru-agent status".'
	else
		echo 'kudurru-agent: the service runs and has changed no DNS setting. To enroll this computer: sudo kudurru-agent enroll -'
	fi
else
	systemctl try-restart "$unit" || true
fi
exit 0
