#!/usr/bin/env bash
# Machines for the system tests of the Kudurru Agent (dev-docs/device-agent.md 16.1 and
# 16.2): a Linux with systemd as process 1 that nobody needs afterwards. It is a virtual
# machine in a container, which needs no KVM and no rights but those of Docker. In CI it is a
# privileged container, which starts sooner, and the virtual machine only where systemd does
# not run in one: such a systemd can reach the kernel of the host, so it is for hosts that
# nobody needs afterwards either. KUDURRU_AGENT_MACHINE=container or vm decides.
#
#   hack/agent-machine.sh image debian|fedora      builds the image and prints its name
#   hack/agent-machine.sh up NAME debian|fedora    starts a machine and prints its kind
#   hack/agent-machine.sh copy NAME FOLDER FILE... copies files into a folder of it
#   hack/agent-machine.sh exec NAME COMMAND...     runs a command as root
#   hack/agent-machine.sh down NAME
set -euo pipefail

die() { echo "agent-machine: $*" >&2; exit 1; }

image() {
	local name="kudurru-agent-test-$1"
	case "$1" in
		debian)
			docker build -q -t "$name" - >/dev/null <<-'END'
				FROM debian:13
				RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
				    systemd systemd-resolved systemd-sysv libnss-resolve udev dbus kmod nftables iproute2 procps \
				    sudo jq ca-certificates network-manager openssh-server >/dev/null \
				 && apt-get clean && rm -rf /var/lib/apt/lists \
				 && systemctl enable ssh systemd-networkd systemd-resolved && systemctl disable NetworkManager
				CMD ["/sbin/init"]
			END
			;;
		fedora)
			docker build -q -t "$name" - >/dev/null <<-'END'
				FROM fedora:44
				RUN dnf install -y --setopt=install_weak_deps=False systemd systemd-resolved systemd-networkd systemd-udev \
				    dbus kmod nftables iproute procps-ng util-linux sudo jq NetworkManager openssh-server >/dev/null \
				 && dnf clean all >/dev/null \
				 && systemctl enable sshd systemd-networkd systemd-resolved && systemctl disable NetworkManager
				CMD ["/sbin/init"]
			END
			;;
		*) die "there is no image $1" ;;
	esac
	echo "$name"
}

# The virtual machine: QEMU, and a kernel for every root file system.
vm_image() {
	docker build -q -t kudurru-agent-test-vm - >/dev/null <<-'END'
		FROM debian:13
		RUN mkdir -p /etc/initramfs-tools/conf.d && echo MODULES=list >/etc/initramfs-tools/conf.d/small \
		 && apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
		    qemu-system-x86 e2fsprogs openssh-client initramfs-tools linux-image-cloud-amd64 >/dev/null \
		 && printf 'virtio_pci\nvirtio_blk\next4\n' >>/etc/initramfs-tools/modules && update-initramfs -u >/dev/null \
		 && apt-get clean && rm -rf /var/lib/apt/lists \
		 && ssh-keygen -q -t ed25519 -N '' -f /key
	END
}

boot() {
	cat <<-'END'
		set -eu
		mkdir /fs
		tar -C /fs -xf -
		mkdir -p /fs/usr/lib/modules
		cp -a /usr/lib/modules/. /fs/usr/lib/modules/
		rm -f /fs/.dockerenv
		echo agent-test >/fs/etc/hostname
		printf '127.0.0.1 localhost agent-test\n' >/fs/etc/hosts
		ln -sf /run/systemd/resolve/stub-resolv.conf /fs/etc/resolv.conf
		echo '/dev/vda / ext4 defaults 0 1' >/fs/etc/fstab
		# The way in for this script. It is neither the network nor the DNS of the test.
		printf '[Match]\nName=en* eth*\n[Network]\nDHCP=ipv4\n[DHCPv4]\nUseDNS=no\nUseGateway=no\n' >/fs/etc/systemd/network/80-test.network
		mkdir -p /fs/root/.ssh && chmod 700 /fs/root/.ssh && cp /key.pub /fs/root/.ssh/authorized_keys
		chmod 600 /fs/root/.ssh/authorized_keys
		[ -c /fs/dev/null ] || mknod -m 666 /fs/dev/null c 1 3
		chroot /fs ssh-keygen -A >/dev/null
		mke2fs -q -t ext4 -d /fs /disk.img 3000M
		rm -rf /fs
		accel=tcg,thread=multi
		[ ! -w /dev/kvm ] || accel=kvm
		exec qemu-system-x86_64 -machine q35 -accel "$accel" -cpu max -smp 4 -m 1536 -nographic \
			-kernel /boot/vmlinuz-* -initrd /boot/initrd.img-* \
			-append 'root=/dev/vda rw console=ttyS0 systemd.show_status=0 selinux=0 quiet' \
			-drive file=/disk.img,format=raw,if=virtio,cache=unsafe \
			-netdev user,id=n0,hostfwd=tcp:127.0.0.1:22-:22 -device virtio-net-pci,netdev=n0,romfile= </dev/null
	END
}

kind() { docker inspect -f '{{index .Config.Labels "kudurru.agent.machine"}}' "$1"; }

run_in() {
	local name=$1 line
	shift
	if [ "$(kind "$name")" = container ]; then
		docker exec -i "$name" "$@"
		return
	fi
	printf -v line '%q ' "$@"
	docker exec -i "$name" ssh -q -i /key -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
		-o ConnectTimeout=5 root@127.0.0.1 "$line"
}

ready() {
	local name=$1 limit=$2 state
	for ((i = 0; i < limit; i++)); do
		state=$(run_in "$name" systemctl is-system-running </dev/null 2>/dev/null || true)
		case "$state" in running | degraded) return 0 ;; esac
		[ "$(docker inspect -f '{{.State.Running}}' "$name")" = true ] || return 1
		sleep 1
	done
	return 1
}

up() {
	local name=$1 image=$2 want=${KUDURRU_AGENT_MACHINE:-}
	local -a kvm=()
	if [ -z "$want" ] && [ "${CI:-}" != true ] && [ "$(uname -m)" = x86_64 ]; then want=vm; fi
	image=$(image "$image")
	docker rm -f "$name" >/dev/null 2>&1 || true
	if [ "$want" != vm ]; then
		docker run -d --name "$name" --label kudurru.agent.machine=container --privileged --cgroupns=private \
			--tmpfs /run --tmpfs /run/lock "$image" >/dev/null
		if ready "$name" 30; then
			# Docker mounts a file there; the test wants what an installation has. The
			# restart makes systemd-resolved forget the servers in that file.
			docker exec "$name" sh -c 'umount /etc/resolv.conf && ln -sf /run/systemd/resolve/stub-resolv.conf /etc/resolv.conf &&
				systemctl restart systemd-resolved'
			echo container
			return
		fi
		docker rm -f "$name" >/dev/null
		[ "$want" != container ] || die "systemd does not start in a container here"
	fi
	[ "$(uname -m)" = x86_64 ] || die "the virtual machine is for x86-64 only"
	vm_image
	[ ! -e /dev/kvm ] || kvm=(--device /dev/kvm)
	docker create --name "$name-files" "$image" >/dev/null
	docker create -i --name "$name" --network none --label kudurru.agent.machine=vm "${kvm[@]}" kudurru-agent-test-vm sh -c "$(boot)" >/dev/null
	docker export "$name-files" | docker start -i "$name" >/dev/null 2>&1 &
	disown
	sleep 5
	if ! ready "$name" 300; then
		docker logs "$name" 2>&1 | tail -30 >&2
		docker rm -f "$name" "$name-files" >/dev/null
		die "the virtual machine did not start"
	fi
	docker rm -f "$name-files" >/dev/null
	echo vm
}

copy() {
	local name=$1 folder=$2 file
	shift 2
	run_in "$name" mkdir -p "$folder"
	for file in "$@"; do
		tar -C "$(dirname "$file")" -cf - "$(basename "$file")" | run_in "$name" tar -C "$folder" -xf -
	done
}

case "${1-}" in
	image) image "$2" ;;
	up) up "$2" "$3" ;;
	copy | exec)
		what=$1
		shift
		if [ "$what" = copy ]; then copy "$@"; else run_in "$@"; fi
		;;
	down) docker rm -f "$2" "$2-files" >/dev/null 2>&1 || true ;;
	*) die "see the head of this file for its commands" ;;
esac
