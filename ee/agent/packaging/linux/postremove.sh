#!/bin/sh
# Forgets the service after a removal. What "kudurru-agent uninstall" could not delete goes
# with "purge". The managed policy in /etc/kudurru-agent belongs to the administrator.
set -u
case "${1-}" in
	purge) rm -rf /var/lib/kudurru-agent ;;
	remove | 0) ;;
	*) exit 0 ;; # an upgrade
esac
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
	systemctl daemon-reload || true
	systemctl reset-failed kudurru-agent.service >/dev/null 2>&1 || true
fi
exit 0
