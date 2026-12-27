package deploy_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/internal/auth/tokens"
	"github.com/robertherbaugh/kudurru/internal/dnsserver"
)

// chartCase is one values permutation of deploy/helm/kudurru.
type chartCase struct {
	name   string
	values string // YAML
	// wantKind is the kind of the kudurru workload.
	wantKind string
	// check runs case-specific assertions.
	check func(t *testing.T, r *rendered)
}

const releaseNS = "kudurru-system"

// chartCases is the render matrix of the deploy package: every mode, the
// split Service, each edge mode with each store mode, each VIP provider,
// hostNetwork, persistence on and off, ingress, monitoring, network policy,
// encrypted transports and seeds. The CI helm job runs it and kubeconform.
var chartCases = []chartCase{
	{name: "default", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		r.wantStore(t, "kube")
		r.wantObject(t, "ClusterRole", "kudurru")
		r.wantObject(t, "Role", "kudurru")
		r.wantObject(t, "PodDisruptionBudget", "kudurru")
		// D386: SubjectAccessReview by default, no impersonate grant.
		if rules := fmt.Sprint(dig(r.object(t, "ClusterRole", "kudurru"), "rules")); strings.Contains(rules, "impersonate") {
			t.Errorf("the default ClusterRole grants impersonate: %s", rules)
		}
		if m := r.config(t).Auth.Kubernetes.Mode; m != "sar" {
			t.Errorf("default auth.kubernetes.mode = %q, want sar", m)
		}
		// D402: no read access to external zone sources by default.
		if rules := fmt.Sprint(dig(r.object(t, "ClusterRole", "kudurru"), "rules")); strings.Contains(rules, "ingresses") || strings.Contains(rules, "gateway.networking.k8s.io") {
			t.Errorf("the default ClusterRole reads external zone sources: %s", rules)
		}
		if r.config(t).ExternalZones.Enabled {
			t.Error("externalZones.enabled is on by default")
		}
		r.wantObject(t, "Secret", "kudurru-encryption-key")
		r.wantObject(t, "Secret", "kudurru-admin")
		svc := r.object(t, "Service", "kudurru-dns")
		if n := len(list(dig(svc, "spec", "ports"))); n != 2 {
			t.Errorf("mixed dns Service has %d ports, want udp+tcp", n)
		}
		if dig(r.pod(t), "spec", "subdomain") != "kudurru-headless" {
			t.Errorf("Deployment pods need subdomain=kudurru-headless for <pod>.<headless> lookups")
		}
		if dig(r.pod(t), "spec", "dnsPolicy") != "Default" {
			t.Errorf("dnsPolicy must be Default for the DNS server itself")
		}
		if dig(r.pod(t), "spec", "securityContext", "sysctls", 0, "name") != "net.ipv4.ip_unprivileged_port_start" {
			t.Errorf("uid 65532 binding :53 needs the ip_unprivileged_port_start sysctl")
		}
	}},
	{name: "standalone", values: "mode: standalone", wantKind: "StatefulSet", check: func(t *testing.T, r *rendered) {
		r.wantStore(t, "sqlite")
		r.wantNoKind(t, "ClusterRole")
		r.wantNoKind(t, "Role")
		r.wantNoKind(t, "PodDisruptionBudget")
		w := r.workload(t)
		if dig(w, "spec", "replicas") != 1 {
			t.Errorf("standalone runs exactly one replica, got %v", dig(w, "spec", "replicas"))
		}
		if len(list(dig(w, "spec", "volumeClaimTemplates"))) != 1 {
			t.Errorf("standalone needs the data volumeClaimTemplate")
		}
		if dig(r.pod(t), "spec", "automountServiceAccountToken") != false {
			t.Errorf("standalone pods need no ServiceAccount token")
		}
	}},
	{name: "standalone-no-persistence", values: "mode: standalone\npersistence: {standalone: {enabled: false}}", wantKind: "StatefulSet", check: func(t *testing.T, r *rendered) {
		if len(list(dig(r.workload(t), "spec", "volumeClaimTemplates"))) != 0 {
			t.Errorf("persistence.standalone.enabled=false must not request a claim")
		}
		r.wantVolume(t, "data", "emptyDir")
	}},
	{name: "split-protocols", values: "service: {dns: {splitProtocols: true}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		r.wantNoObject(t, "Service", "kudurru-dns")
		for _, n := range []string{"kudurru-dns-udp", "kudurru-dns-tcp"} {
			svc := r.object(t, "Service", n)
			if str(dig(svc, "metadata", "annotations", "metallb.io/allow-shared-ip")) == "" {
				t.Errorf("%s lacks metallb.io/allow-shared-ip", n)
			}
		}
	}},
	{name: "edge-deployment", values: "edge: {enabled: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		d := r.wantEdge(t, "Deployment")
		if slices.Contains(list(r.container(t, mapOf(dig(d, "spec", "template")), "dnsdist")["args"]), any("--dnsdist-user=953:953")) {
			t.Errorf("the default edge runs as 953 from the start; no root start")
		}
		r.wantObject(t, "PodDisruptionBudget", "kudurru-edge")
		r.wantObject(t, "Secret", "kudurru-proxy-protocol")
		cfg := r.config(t)
		if cfg.Listeners.DNS[0].Address != "0.0.0.0:5353" || cfg.Listeners.ProxyProtocolSecretFile == "" || len(cfg.Listeners.ProxyProtocolFrom) == 0 {
			t.Errorf("behind the edge kudurru listens on :5353 with the PROXYv2 CIDR and TLV secret, got %+v", cfg.Listeners)
		}
		args := r.edgeArgs(t)
		if !slices.Contains(args, "--backends-from=endpointslice:kudurru-system/kudurru-headless") {
			t.Errorf("edge args lack the endpointslice backends: %v", args)
		}
	}},
	{name: "edge-deployment-pod-cidr", values: "edge: {enabled: true, mode: deployment, existingSecret: my-proxy, proxyProtocolFrom: ['172.16.0.0/16', 'fd00::/64']}", wantKind: "Deployment"},
	{name: "edge-sidecar", values: "edge: {enabled: true, mode: sidecar}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		r.wantNoObject(t, "Deployment", "kudurru-edge")
		cfg := r.config(t)
		if cfg.Listeners.DNS[0].Address != "127.0.0.1:5353" || cfg.Listeners.ProxyProtocolSecretFile != "" || !slices.Equal(cfg.Listeners.ProxyProtocolFrom, []string{"127.0.0.1/32"}) {
			t.Errorf("sidecar: kudurru on loopback :5353, loopback PROXYv2 without a secret; got %+v", cfg.Listeners)
		}
		if r.container(t, r.pod(t), "dnsdist") == nil {
			t.Errorf("sidecar mode needs the dnsdist container in the kudurru pod")
		}
	}},
	{name: "edge-daemonset", values: "edge: {enabled: true, mode: daemonset}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		ds := r.wantEdge(t, "DaemonSet")
		// On the host network 953 cannot bind :53 (no sysctl): root start.
		if c := r.container(t, mapOf(dig(ds, "spec", "template")), "dnsdist"); dig(c, "securityContext", "runAsUser") != 0 {
			t.Errorf("the hostNetwork edge must start dnsdist as root and drop to 953")
		}
		if dig(ds, "spec", "updateStrategy", "type") != "RollingUpdate" || dig(ds, "spec", "updateStrategy", "rollingUpdate", "maxUnavailable") != 1 {
			t.Errorf("updateStrategy = %v", dig(ds, "spec", "updateStrategy"))
		}
		r.wantObject(t, "PodDisruptionBudget", "kudurru-edge")
	}},
	{name: "edge-daemonset-on-delete", values: "edge: {enabled: true, mode: daemonset, updateStrategy: {type: OnDelete}, podDisruptionBudget: {enabled: false}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		ds := r.wantEdge(t, "DaemonSet")
		if s := mapOf(dig(ds, "spec", "updateStrategy")); len(s) != 1 || s["type"] != "OnDelete" {
			t.Errorf("updateStrategy = %v, want only type OnDelete", s)
		}
		r.wantNoObject(t, "PodDisruptionBudget", "kudurru-edge")
	}},
	{name: "readiness-delay", values: "probes: {readiness: {initialDelaySeconds: 60}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		if got := dig(r.container(t, r.pod(t), "kudurru"), "readinessProbe", "initialDelaySeconds"); got != 60 {
			t.Errorf("readinessProbe.initialDelaySeconds = %v, want 60", got)
		}
	}},
	{name: "edge-ebpf", values: "edge: {enabled: true, dynblocks: {enabled: true}, ebpf: {enabled: true}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		d := r.wantEdge(t, "Deployment")
		pod := mapOf(dig(d, "spec", "template"))
		c := r.container(t, pod, "dnsdist")
		caps := list(dig(c, "securityContext", "capabilities", "add"))
		if dig(c, "securityContext", "runAsUser") != 0 || !slices.Contains(caps, any("BPF")) || !slices.Contains(caps, any("SYS_ADMIN")) {
			t.Errorf("eBPF: dnsdist starts as root with BPF and SYS_ADMIN, got %v", c["securityContext"])
		}
		if dig(pod, "spec", "securityContext", "runAsNonRoot") != false {
			t.Errorf("eBPF: the edge pod cannot require runAsNonRoot")
		}
		if !slices.Contains(list(c["args"]), any("--ebpf")) {
			t.Errorf("eBPF: args lack --ebpf")
		}
	}},
	{name: "edge-ebpf-sidecar", values: "edge: {enabled: true, mode: sidecar, ebpf: {enabled: true}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		pod := r.pod(t)
		if dig(r.container(t, pod, "dnsdist"), "securityContext", "runAsUser") != 0 {
			t.Errorf("eBPF sidecar: dnsdist starts as root")
		}
		if dig(r.container(t, pod, "kudurru"), "securityContext", "runAsUser") != 65532 {
			t.Errorf("the kudurru container stays uid 65532 next to a root dnsdist")
		}
	}},
	{name: "edge-sidecar-host-network", values: "edge: {enabled: true, mode: sidecar}\nhostNetwork: {enabled: true}", wantKind: "DaemonSet", check: func(t *testing.T, r *rendered) {
		if dig(r.container(t, r.pod(t), "dnsdist"), "securityContext", "runAsUser") != 0 {
			t.Errorf("a dnsdist sidecar on the host network starts as root")
		}
	}},
	{name: "edge-deployment-standalone", values: "mode: standalone\nedge: {enabled: true}", wantKind: "StatefulSet", check: func(t *testing.T, r *rendered) {
		r.wantEdge(t, "Deployment")
		r.wantStore(t, "sqlite")
	}},
	{name: "edge-sidecar-standalone", values: "mode: standalone\nedge: {enabled: true, mode: sidecar}", wantKind: "StatefulSet"},
	{name: "edge-daemonset-standalone", values: "mode: standalone\nedge: {enabled: true, mode: daemonset}", wantKind: "StatefulSet", check: func(t *testing.T, r *rendered) {
		r.wantEdge(t, "DaemonSet")
	}},
	{name: "central-database", values: "database: {existingSecret: pg-app}\nconfig: {settings: {database: {querylog: {facts: false}}}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		r.wantVolume(t, "database", "secret")
		if !slices.Contains(r.envNames(t), "KUDURRU_DATABASE__DSN_FILE") {
			t.Errorf("no KUDURRU_DATABASE__DSN_FILE with database.existingSecret")
		}
	}},
	{name: "central-database-cluster-dns", values: "database: {existingSecret: pg-app, clusterDNS: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		if got := dig(r.pod(t), "spec", "dnsPolicy"); got != "ClusterFirst" {
			t.Errorf("dnsPolicy = %v, want ClusterFirst with database.clusterDNS", got)
		}
	}},
	{name: "cluster-dns-without-database", values: "database: {clusterDNS: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		if got := dig(r.pod(t), "spec", "dnsPolicy"); got != "Default" {
			t.Errorf("dnsPolicy = %v, want Default: clusterDNS only applies with a database", got)
		}
	}},
	{name: "vip-none", values: "vip: {provider: none}", wantKind: "Deployment"},
	{name: "vip-kube-vip", values: "vip: {provider: kube-vip, address: 10.0.0.53}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		if v := dig(r.object(t, "Service", "kudurru-dns"), "metadata", "annotations", "kube-vip.io/loadbalancerIPs"); v != "10.0.0.53" {
			t.Errorf("kube-vip annotation = %v", v)
		}
	}},
	{name: "vip-metallb-split", values: "vip: {provider: metallb, address: 10.0.0.53, metallbPool: lan}\nservice: {dns: {splitProtocols: true}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		for _, n := range []string{"kudurru-dns-udp", "kudurru-dns-tcp"} {
			a := mapOf(dig(r.object(t, "Service", n), "metadata", "annotations"))
			if a["metallb.io/loadBalancerIPs"] != "10.0.0.53" || a["metallb.io/address-pool"] != "lan" || a["metallb.io/allow-shared-ip"] == nil {
				t.Errorf("%s: MetalLB annotations = %v", n, a)
			}
		}
	}},
	{name: "vip-keepalived", values: "edge: {enabled: true}\nvip: {provider: keepalived, address: 10.0.0.53/24, keepalived: {interface: eth0}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		ds := r.wantEdge(t, "DaemonSet")
		pod := mapOf(dig(ds, "spec", "template"))
		if dig(pod, "spec", "hostNetwork") != true {
			t.Errorf("keepalived edge must use hostNetwork")
		}
		k := r.container(t, pod, "keepalived")
		if k == nil {
			t.Fatal("keepalived container missing")
		}
		caps := list(dig(k, "securityContext", "capabilities", "add"))
		for _, c := range []string{"NET_ADMIN", "NET_RAW", "NET_BROADCAST", "SETUID", "SETGID", "KILL", "CHOWN", "DAC_OVERRIDE"} {
			if !slices.Contains(caps, any(c)) {
				t.Errorf("keepalived lacks %s", c)
			}
		}
		if len(caps) != 8 || !slices.Equal(list(dig(k, "securityContext", "capabilities", "drop")), []any{"ALL"}) {
			t.Error("keepalived capabilities must stay limited to networking and its unprivileged script identity")
		}
		for probe, path := range map[string]string{"readinessProbe": "/healthz/ready", "livenessProbe": "/healthz/live"} {
			if dig(k, probe, "httpGet", "path") != path || dig(k, probe, "httpGet", "port") != "vip-health" {
				t.Errorf("keepalived %s = %v", probe, k[probe])
			}
		}
		if !slices.Contains(list(k["args"]), any("--vip=dns=10.0.0.53/24@eth0#53")) {
			t.Errorf("keepalived args = %v", k["args"])
		}
		if dig(pod, "spec", "nodeSelector", "kudurru.io/vip") != "true" {
			t.Errorf("keepalived DaemonSet must run on the kudurru.io/vip nodes")
		}
		r.wantObject(t, "Secret", "kudurru-vrrp")
		r.wantObject(t, "ClusterRole", "kudurru-edge-nodes")
	}},
	{name: "host-network", values: "hostNetwork: {enabled: true}", wantKind: "DaemonSet", check: func(t *testing.T, r *rendered) {
		pod := r.pod(t)
		if dig(pod, "spec", "hostNetwork") != true || dig(pod, "spec", "dnsPolicy") != "ClusterFirstWithHostNet" {
			t.Errorf("hostNetwork pods need hostNetwork and ClusterFirstWithHostNet")
		}
		if dig(pod, "spec", "topologySpreadConstraints") != nil {
			t.Errorf("a DaemonSet needs no topology spread")
		}
		if dig(pod, "spec", "securityContext", "sysctls") != nil {
			t.Errorf("hostNetwork pods cannot set namespaced sysctls")
		}
		// Without the sysctl, :53 needs the file capability of the
		// -hostnetwork image, which needs NET_BIND_SERVICE in the bounding set.
		c := r.container(t, pod, "kudurru")
		if img := str(c["image"]); !strings.HasSuffix(img, "-hostnetwork") {
			t.Errorf("hostNetwork pods need the -hostnetwork image, got %s", img)
		}
		if !slices.Contains(list(dig(c, "securityContext", "capabilities", "add")), any("NET_BIND_SERVICE")) {
			t.Errorf("the -hostnetwork image needs NET_BIND_SERVICE added")
		}
	}},
	{name: "host-network-plain-image", values: "hostNetwork: {enabled: true, imageTagSuffix: ''}\nimage: {tag: 9.9.9}", wantKind: "DaemonSet", check: func(t *testing.T, r *rendered) {
		if img := str(r.container(t, r.pod(t), "kudurru")["image"]); img != "ghcr.io/robertherbaugh/kudurru:9.9.9" {
			t.Errorf("imageTagSuffix '' keeps the plain tag, got %s", img)
		}
	}},
	{name: "host-network-standalone", values: "mode: standalone\nhostNetwork: {enabled: true}", wantKind: "StatefulSet"},
	{name: "persistence-querylog", values: "persistence: {querylog: {enabled: true, size: 20Gi}}", wantKind: "StatefulSet", check: func(t *testing.T, r *rendered) {
		vct := mapOf(dig(r.workload(t), "spec", "volumeClaimTemplates", 0))
		if dig(vct, "spec", "resources", "requests", "storage") != "20Gi" {
			t.Errorf("querylog claim = %v", vct)
		}
		r.wantStore(t, "kube")
	}},
	{name: "persistence-local", values: "persistence: {local: {enabled: true}}\npriorityClassName: system-cluster-critical", wantKind: "StatefulSet", check: func(t *testing.T, r *rendered) {
		if dig(r.pod(t), "spec", "priorityClassName") != "system-cluster-critical" {
			t.Errorf("priorityClassName not set")
		}
	}},
	{name: "ingress", values: "ingress: {enabled: true, className: nginx, host: dns.example.com, tls: [{secretName: dns-tls, hosts: [dns.example.com]}]}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		ing := r.object(t, "Ingress", "kudurru")
		if dig(ing, "spec", "rules", 0, "host") != "dns.example.com" {
			t.Errorf("ingress host = %v", dig(ing, "spec", "rules", 0, "host"))
		}
	}},
	{name: "traefik-ingressroute-sticky", values: "service: {api: {port: 8090}}\ningress: {enabled: true, kind: IngressRoute, className: traefik, host: dns.example.com, traefik: {entryPoints: [websecure, dmz-websecure], tls: {secretName: dns-tls}}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		route := r.object(t, "IngressRoute", "kudurru")
		r.wantNoKind(t, "Ingress")
		if route["apiVersion"] != "traefik.io/v1alpha1" || dig(route, "metadata", "annotations", "kubernetes.io/ingress.class") != "traefik" {
			t.Errorf("IngressRoute metadata = %v", route)
		}
		if len(list(dig(route, "spec", "entryPoints"))) != 2 || dig(route, "spec", "tls", "secretName") != "dns-tls" || dig(route, "spec", "routes", 0, "match") != "Host(`dns.example.com`)" {
			t.Errorf("IngressRoute routing = %v", route)
		}
		backend := mapOf(dig(route, "spec", "routes", 0, "services", 0))
		if backend["name"] != "kudurru-api" || backend["port"] != 8090 || backend["nativeLB"] != false {
			t.Errorf("IngressRoute backend = %v", backend)
		}
		cookie := mapOf(dig(backend, "sticky", "cookie"))
		if cookie["name"] != "kudurru_instance" || cookie["secure"] != true || cookie["httpOnly"] != true || cookie["sameSite"] != "lax" {
			t.Errorf("sticky cookie = %v", cookie)
		}
	}},
	{name: "traefik-ingressroute-sticky-disabled", values: "ingress: {enabled: true, kind: IngressRoute, host: dns.example.com, traefik: {sticky: {enabled: false}}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		route := r.object(t, "IngressRoute", "kudurru")
		if dig(route, "spec", "routes", 0, "services", 0, "sticky") != nil || mapOf(dig(route, "spec", "tls")) == nil {
			t.Errorf("disabled affinity/default TLS = %v", route)
		}
	}},
	{name: "traefik-ingress-sticky", values: "ingress: {enabled: true, className: traefik, host: dns.example.com}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		r.wantObject(t, "Ingress", "kudurru")
		ann := mapOf(dig(r.object(t, "Service", "kudurru-api"), "metadata", "annotations"))
		for key, want := range map[string]string{"cookie": "true", "cookie.name": "kudurru_instance", "cookie.secure": "true", "cookie.httponly": "true", "cookie.samesite": "lax"} {
			if ann["traefik.ingress.kubernetes.io/service.sticky."+key] != want {
				t.Errorf("Traefik annotations = %v", ann)
			}
		}
		if ann["traefik.ingress.kubernetes.io/service.nativelb"] != "false" {
			t.Errorf("Traefik must route directly to pods: %v", ann)
		}
	}},
	{name: "traefik-sticky-annotation-override", values: "ingress: {enabled: true, className: traefik, host: dns.example.com}\nservice: {api: {annotations: {traefik.ingress.kubernetes.io/service.sticky.cookie.name: custom-cookie, example.com/custom: kept}}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		ann := mapOf(dig(r.object(t, "Service", "kudurru-api"), "metadata", "annotations"))
		if ann["traefik.ingress.kubernetes.io/service.sticky.cookie.name"] != "custom-cookie" || ann["example.com/custom"] != "kept" {
			t.Errorf("explicit annotations were overwritten: %v", ann)
		}
	}},
	{name: "api-session-affinity", values: "service: {api: {type: NodePort, sessionAffinity: ClientIP, sessionAffinityConfig: {clientIP: {timeoutSeconds: 600}}}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		svc := r.object(t, "Service", "kudurru-api")
		if dig(svc, "spec", "sessionAffinity") != "ClientIP" || dig(svc, "spec", "sessionAffinityConfig", "clientIP", "timeoutSeconds") != 600 {
			t.Errorf("API affinity = %v", dig(svc, "spec"))
		}
		if dig(r.object(t, "Service", "kudurru-dns"), "spec", "sessionAffinity") != nil {
			t.Error("API affinity changed DNS routing")
		}
	}},
	{name: "api-session-affinity-none", values: "service: {api: {sessionAffinity: None}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		svc := r.object(t, "Service", "kudurru-api")
		if dig(svc, "spec", "sessionAffinityConfig") != nil {
			t.Errorf("disabled API affinity must omit its configuration: %v", dig(svc, "spec"))
		}
	}},
	{name: "agent-ingress", values: "agentIngress: {enabled: true, className: nginx, host: agent.example.com, annotations: {example.com/custom: kept}, tls: [{secretName: agent-tls, hosts: [agent.example.com]}]}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		// The dashboard's own Ingress stays off; the agent one routes its prefix.
		r.wantNoObject(t, "Ingress", "kudurru")
		ing := r.object(t, "Ingress", "kudurru-agent")
		if dig(ing, "spec", "rules", 0, "host") != "agent.example.com" || dig(ing, "spec", "ingressClassName") != "nginx" || dig(ing, "spec", "tls", 0, "secretName") != "agent-tls" || dig(ing, "metadata", "annotations", "example.com/custom") != "kept" {
			t.Errorf("agent Ingress = %v", ing)
		}
		if r.config(t).Listeners.Devices.Address != "0.0.0.0:8443" || strings.Contains(r.settingsFile(t), "devices") {
			t.Errorf("the agent Ingress alone turns nothing on")
		}
	}},
	{name: "agent-ingress-and-dashboard", values: "edge: {enabled: true, tlsSecretName: dns-tls, devices: allow}\nservice: {doh: {enabled: true}}\ningress: {enabled: true, className: internal, host: dns.example.com}\nagentIngress: {enabled: true, className: public, host: dns.example.com}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		r.wantObject(t, "Ingress", "kudurru")
		r.wantObject(t, "Ingress", "kudurru-agent")
		if args := r.edgeArgs(t); !slices.Contains(args, "--devices=allow") {
			t.Errorf("edge args lack --devices=allow: %v", args)
		}
	}},
	{name: "agent-ingressroute", values: "service: {api: {port: 8090}}\nagentIngress: {enabled: true, kind: IngressRoute, className: traefik, host: agent.example.com, traefik: {entryPoints: [websecure, dmz-websecure], tls: {secretName: agent-tls}}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		route := r.object(t, "IngressRoute", "kudurru-agent")
		if route["apiVersion"] != "traefik.io/v1alpha1" || dig(route, "metadata", "annotations", "kubernetes.io/ingress.class") != "traefik" || len(list(dig(route, "spec", "entryPoints"))) != 2 || dig(route, "spec", "tls", "secretName") != "agent-tls" {
			t.Errorf("agent IngressRoute = %v", route)
		}
		if dig(route, "spec", "routes", 0, "services", 0, "port") != 8090 {
			t.Errorf("agent IngressRoute backend = %v", dig(route, "spec", "routes", 0))
		}
	}},
	{name: "devices", values: "dns: {devices: {enabled: true, http3: true}}\nservice: {dns: {splitProtocols: true}}\nnetworkPolicy: {enabled: true}\nconfig: {settings: {devices: {defaultGroup: default/laptops, endpoints: [{id: home, dns: 'https://192.0.2.53:8443/dns-query', scope: lan}]}}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		if l := r.config(t).Listeners.Devices; l.Address != "0.0.0.0:8443" || !l.HTTP3 {
			t.Errorf("devices listener = %+v", l)
		}
		s := r.settings(t)
		if !s.Devices.Enabled || s.Devices.DefaultGroup != "default/laptops" || len(s.Devices.Endpoints) != 1 {
			t.Errorf("devices settings = %+v", s.Devices)
		}
		for name, port := range map[string][2]string{"kudurru-dns-tcp": {"devices", "TCP"}, "kudurru-dns-udp": {"devices-http3", "UDP"}} {
			r.wantServicePort(t, name, port[0], port[1], 8443)
		}
		r.wantNoObject(t, "Service", "kudurru-devices")
		r.wantPortOpen(t, "kudurru", 8443, "TCP", "UDP")
	}},
	{name: "devices-off", values: "networkPolicy: {enabled: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		if strings.Contains(r.settingsFile(t), "devices") {
			t.Errorf("settings name devices while dns.devices is off:\n%s", r.settingsFile(t))
		}
		if ports := r.openPorts(t, "kudurru"); slices.Contains(ports, "8443/TCP") {
			t.Errorf("the NetworkPolicy opens the devices port while dns.devices is off: %v", ports)
		}
	}},
	{name: "devices-edge", values: "dns: {devices: {enabled: true, port: 9443, service: {loadBalancerIP: 192.0.2.60, annotations: {metallb.io/address-pool: lan}}}}\nedge: {enabled: true}\nnetworkPolicy: {enabled: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		// The edge does not serve this listener: a Service of its own selects
		// the kudurru pods.
		for _, p := range list(dig(r.object(t, "Service", "kudurru-dns"), "spec", "ports")) {
			if mapOf(p)["port"] == 9443 {
				t.Errorf("the dns Service sends devices to the edge: %v", p)
			}
		}
		svc := r.object(t, "Service", "kudurru-devices")
		if dig(svc, "spec", "selector", "app.kubernetes.io/component") != "dns" || dig(svc, "spec", "loadBalancerIP") != "192.0.2.60" || dig(svc, "spec", "externalTrafficPolicy") != "Local" || dig(svc, "metadata", "annotations", "metallb.io/address-pool") != "lan" {
			t.Errorf("devices Service = %v", svc)
		}
		r.wantServicePort(t, "kudurru-devices", "devices", "TCP", 9443)
		r.wantPortOpen(t, "kudurru", 9443, "TCP")
		if ports := r.openPorts(t, "kudurru-edge"); slices.Contains(ports, "9443/TCP") {
			t.Errorf("the edge's NetworkPolicy opens the devices port: %v", ports)
		}
	}},
	{name: "devices-sidecar", values: "dns: {devices: {enabled: true}}\nedge: {enabled: true, mode: sidecar, devices: off}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		r.wantServicePort(t, "kudurru-dns", "devices", "TCP", 8443)
	}},
	{name: "devices-standalone-low-port", values: "mode: standalone\nlisten: {port: 1053}\ndns: {devices: {enabled: true, port: 443}}", wantKind: "StatefulSet", check: func(t *testing.T, r *rendered) {
		if dig(r.pod(t), "spec", "securityContext", "sysctls", 0, "name") != "net.ipv4.ip_unprivileged_port_start" {
			t.Errorf("uid 65532 binding :443 needs the ip_unprivileged_port_start sysctl")
		}
	}},
	{name: "edge-devices-only", values: "edge: {enabled: true, mode: daemonset, tlsSecretName: dns-tls, devices: only}\nservice: {doh3: {enabled: true}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		c := r.container(t, mapOf(dig(r.wantEdge(t, "DaemonSet"), "spec", "template")), "dnsdist")
		if !slices.Contains(list(c["args"]), any("--devices=only")) {
			t.Errorf("edge args lack --devices=only: %v", c["args"])
		}
	}},
	{name: "monitoring", values: "serviceMonitor: {enabled: true}\npodMonitor: {enabled: true}\nprometheusRule: {enabled: true}\ngrafanaDashboard: {enabled: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		r.wantObject(t, "ServiceMonitor", "kudurru")
		r.wantObject(t, "PodMonitor", "kudurru")
		rule := r.object(t, "PrometheusRule", "kudurru")
		if len(list(dig(rule, "spec", "groups"))) == 0 {
			t.Errorf("PrometheusRule has no groups")
		}
		cm := r.object(t, "ConfigMap", "kudurru-dashboard")
		if !strings.Contains(str(dig(cm, "data", "kudurru-overview.json")), `"uid": "kudurru-overview"`) {
			t.Errorf("dashboard ConfigMap does not carry the dashboard JSON")
		}
	}},
	{name: "monitoring-edge", values: "serviceMonitor: {enabled: true, labels: {release: prom}}\nedge: {enabled: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		// The supervisor's :8084 /metrics feeds the edge row and KudurruEdgeBackendDown.
		pm := r.object(t, "PodMonitor", "kudurru-edge")
		if dig(pm, "spec", "selector", "matchLabels", "app.kubernetes.io/component") != "edge" || dig(pm, "spec", "podMetricsEndpoints", 0, "port") != "edge-ready" {
			t.Errorf("edge PodMonitor = %v", pm["spec"])
		}
		if dig(pm, "metadata", "labels", "release") != "prom" {
			t.Errorf("the edge PodMonitor carries the monitor labels")
		}
		r.wantNoObject(t, "PodMonitor", "kudurru")
	}},
	{name: "monitoring-keepalived", values: "podMonitor: {enabled: true}\nedge: {enabled: true}\nvip: {provider: keepalived, address: 10.0.0.53/24, keepalived: {interface: eth0}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		// `kudurru vip run` :8085 feeds the VIP row and KudurruVIPNoMaster.
		pm := r.object(t, "PodMonitor", "kudurru-edge")
		if dig(pm, "spec", "podMetricsEndpoints", 1, "port") != "vip-health" {
			t.Errorf("keepalived: the edge PodMonitor must scrape vip-health, got %v", dig(pm, "spec", "podMetricsEndpoints"))
		}
	}},
	{name: "monitoring-sidecar", values: "podMonitor: {enabled: true}\nedge: {enabled: true, mode: sidecar}\nnetworkPolicy: {enabled: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		pm := r.object(t, "PodMonitor", "kudurru-edge")
		if dig(pm, "spec", "selector", "matchLabels", "app.kubernetes.io/component") != "dns" {
			t.Errorf("sidecar: the edge PodMonitor selects the kudurru pods, got %v", dig(pm, "spec", "selector"))
		}
		admitted := false
		for _, rule := range list(dig(r.object(t, "NetworkPolicy", "kudurru"), "spec", "ingress")) {
			for _, p := range list(mapOf(rule)["ports"]) {
				admitted = admitted || mapOf(p)["port"] == 8084
			}
		}
		if !admitted {
			t.Errorf("sidecar: the NetworkPolicy must admit the supervisor's :8084 (probes, metrics)")
		}
	}},
	{name: "network-policy", values: "networkPolicy: {enabled: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		np := r.object(t, "NetworkPolicy", "kudurru")
		r.wantPortOnlyFrom(t, np, 8082, "dns")
	}},
	{name: "network-policy-edge", values: "networkPolicy: {enabled: true}\nedge: {enabled: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		np := r.object(t, "NetworkPolicy", "kudurru")
		r.wantPortOnlyFrom(t, np, 5353, "edge")
		r.wantPortOnlyFrom(t, np, 8082, "dns", "edge")
		r.wantObject(t, "NetworkPolicy", "kudurru-edge")
	}},
	{name: "network-policy-keepalived", values: "networkPolicy: {enabled: true}\nedge: {enabled: true}\nvip: {provider: keepalived, address: 10.0.0.53/24, keepalived: {interface: eth0}}", wantKind: "Deployment"},
	{name: "network-policy-sidecar", values: "networkPolicy: {enabled: true}\nedge: {enabled: true, mode: sidecar}", wantKind: "Deployment"},
	{name: "encrypted-transports", values: "tls: {secretName: dns-tls}\nservice: {dot: {enabled: true}, doh: {enabled: true}, doq: {enabled: true}, doh3: {enabled: true}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		cfg := r.config(t)
		if len(cfg.Listeners.DoT) != 1 || len(cfg.Listeners.DoH) != 1 || len(cfg.Listeners.DoQ) != 1 || len(cfg.Listeners.DoH3) != 1 {
			t.Errorf("encrypted listeners missing: %+v", cfg.Listeners)
		}
		if n := len(list(dig(r.object(t, "Service", "kudurru-dns"), "spec", "ports"))); n != 6 {
			t.Errorf("dns Service has %d ports, want 6", n)
		}
	}},
	{name: "encrypted-transports-edge", values: "edge: {enabled: true, tlsSecretName: dns-tls}\nservice: {dot: {enabled: true}, doh: {enabled: true}, doq: {enabled: true}, doh3: {enabled: true}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		if cfg := r.config(t); len(cfg.Listeners.DoT) != 0 {
			t.Errorf("behind the edge, dnsdist terminates TLS; kudurru must not listen on DoT")
		}
		if !slices.Contains(r.edgeArgs(t), "--dot=0.0.0.0:853") {
			t.Errorf("edge lacks --dot: %v", r.edgeArgs(t))
		}
	}},
	{name: "external-dns-webhook", values: "externalDNS: {webhook: {enabled: true}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		if w := r.config(t).ExternalDNS.Webhook; !w.Enabled || w.Listen != ":8888" {
			t.Errorf("webhook = %+v", w)
		}
	}},
	{name: "external-dns-webhook-token", values: "externalDNS: {webhook: {enabled: true}}\nconfig: {node: {externalDNS: {webhook: {tokenFile: /run/secrets/external-dns/token}}}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		if w := r.config(t).ExternalDNS.Webhook; !w.Enabled || w.Listen != ":8888" || w.TokenFile != "/run/secrets/external-dns/token" {
			t.Errorf("webhook = %+v", w)
		}
	}},
	{name: "existing-secrets", values: "auth: {encryptionKeySecret: my-key, encryptionKeyPreviousSecret: my-old-key, bootstrapAdminSecret: my-admin, bootstrapToken: {enabled: true, existingSecret: my-token}}\nedge: {enabled: true, existingSecret: my-proxy}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		r.wantNoKind(t, "Secret")
		env := r.envNames(t)
		for _, want := range []string{"KUDURRU_ENCRYPTION_KEY_PREVIOUS_FILE", "KUDURRU_BOOTSTRAP_TOKEN_FILE"} {
			if !slices.Contains(env, want) {
				t.Errorf("env lacks %s", want)
			}
		}
	}},
	{name: "oidc", values: "auth: {oidc: {providers: [{id: corp, issuer: 'https://login.example.com', clientID: kudurru, clientSecretRef: {name: kudurru-oidc, key: client-secret}, redirectURL: 'https://dns.example.com/api/v1/auth/oidc/corp/callback'}]}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		node := r.nodeFile(t)
		for _, want := range []string{"identityProviders:", "issuer: https://login.example.com", "name: kudurru-oidc"} {
			if !strings.Contains(node, want) {
				t.Errorf("node file lacks %q:\n%s", want, node)
			}
		}
	}},
	{name: "bootstrap-token", values: "auth: {bootstrapToken: {enabled: true}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		secret := r.object(t, "Secret", "kudurru-bootstrap-token")
		enc, _ := dig(secret, "data", "token").(string)
		raw, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			t.Fatalf("token is not base64: %v", err)
		}
		// The generated value must be a wire token kudurru accepts: its id
		// is lower case, which randAlphaNum alone does not give.
		if _, ok := tokens.Parse(string(raw)); !ok {
			t.Errorf("generated bootstrap token %q is not a kudurru token", raw)
		}
	}},
	{name: "seed-objects", values: seedObjects, wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		z := r.object(t, "DNSZone", "home")
		if dig(z, "metadata", "annotations", "helm.sh/hook") != "post-install" || dig(z, "metadata", "namespace") != nil {
			t.Errorf("DNSZone seed: %v", z["metadata"])
		}
		if dig(r.object(t, "BlockList", "ads"), "metadata", "namespace") != releaseNS {
			t.Errorf("namespaced seeds default to the release namespace")
		}
	}},
	{name: "seed-objects-standalone", values: "mode: standalone\n" + seedObjects, wantKind: "StatefulSet", check: func(t *testing.T, r *rendered) {
		r.wantNoKind(t, "DNSZone")
		if cfg := r.config(t); len(cfg.Objects) != 2 {
			t.Errorf("standalone seeds go into the node file's inline objects, got %d", len(cfg.Objects))
		}
	}},
	{name: "settings", values: "config:\n  node: {log: {level: debug}, listeners: {sockets: 2}}\n  settings:\n    cache: {maxEntries: 50000}\n    blocking: {defaultResponse: nxdomain}\n    upstreams: {groups: {default: {servers: ['tls://1.1.1.1'], strategy: strict}}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		cfg := r.config(t)
		if cfg.Log.Level != "debug" || cfg.Listeners.Sockets != 2 {
			t.Errorf("config.node not applied: %+v", cfg)
		}
		if cfg.Cache.MaxEntries == 50000 || cfg.Blocking.DefaultResponse == "nxdomain" {
			t.Errorf("config.settings leaked into the node file; the binary reads the settings file (D106)")
		}
		settings := str(dig(r.object(t, "ConfigMap", "kudurru-settings"), "data", "settings.yaml"))
		if !strings.Contains(settings, "maxEntries: 50000") {
			t.Errorf("settings ConfigMap lacks the cluster keys")
		}
		// The binary layers the mounted settings file over the node file.
		sf := filepath.Join(t.TempDir(), "settings.yaml")
		if err := os.WriteFile(sf, []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
		merged := checkConfig(t, "node file + settings ConfigMap", []byte(r.nodeFile(t)), []string{"KUDURRU_SETTINGS_FILE=" + sf})
		if merged.Cache.MaxEntries != 50000 || merged.Blocking.DefaultResponse != "nxdomain" || merged.Upstreams.Groups["default"].Strategy != "strict" {
			t.Errorf("settings file not applied over the node file: %+v", merged)
		}
	}},
	{name: "block-page", values: "blockPage: {enabled: true, ipv4: 192.0.2.80, https: {enabled: true}, service: {annotations: {metallb.io/loadBalancerIPs: 192.0.2.80}}}\nnetworkPolicy: {enabled: true}\nedge: {enabled: true}\nconfig: {settings: {blocking: {defaultResponse: blockPage}}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		svc := r.object(t, "Service", "kudurru-blockpage")
		if dig(svc, "spec", "loadBalancerIP") != "192.0.2.80" || len(list(dig(svc, "spec", "ports"))) != 2 {
			t.Errorf("block page Service: %v", dig(svc, "spec"))
		}
		if dig(svc, "spec", "selector", "app.kubernetes.io/component") == "edge" {
			t.Errorf("the block page Service must select the kudurru pods, not the edge")
		}
		if cfg := r.config(t); cfg.Listeners.BlockPage.HTTP != ":8090" || cfg.Listeners.BlockPage.HTTPS != ":8493" {
			t.Errorf("listeners.blockPage = %+v", cfg.Listeners.BlockPage)
		}
		settings := str(dig(r.object(t, "ConfigMap", "kudurru-settings"), "data", "settings.yaml"))
		sf := filepath.Join(t.TempDir(), "settings.yaml")
		if err := os.WriteFile(sf, []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
		merged := checkConfig(t, "node file + settings ConfigMap", []byte(r.nodeFile(t)), []string{"KUDURRU_SETTINGS_FILE=" + sf})
		if !merged.BlockPage.Enabled || merged.BlockPage.IPv4 != "192.0.2.80" || merged.Blocking.DefaultResponse != "blockPage" {
			t.Errorf("block page settings: %+v %s", merged.BlockPage, merged.Blocking.DefaultResponse)
		}
		ports := []string{}
		for _, p := range list(dig(r.container(t, r.pod(t), "kudurru"), "ports")) {
			ports = append(ports, str(mapOf(p)["name"]))
		}
		if !slices.Contains(ports, "blockpage-http") || !slices.Contains(ports, "blockpage-tls") {
			t.Errorf("container ports %v", ports)
		}
		if np := r.object(t, "NetworkPolicy", "kudurru"); !strings.Contains(fmt.Sprint(dig(np, "spec", "ingress")), "8090") {
			t.Errorf("NetworkPolicy does not admit the block page port")
		}
	}},
	{name: "dhcp-without-node-ports", values: "dhcp: {enabled: true, serverAddress: 192.0.2.67, service: {allocateLoadBalancerNodePorts: false}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		if got := dig(r.object(t, "Service", "kudurru-dhcp"), "spec", "allocateLoadBalancerNodePorts"); got != false {
			t.Errorf("allocateLoadBalancerNodePorts = %v, want false", got)
		}
	}},
	{name: "dhcp-high-dns-port", values: "listen: {port: 5353}\ndhcp: {enabled: true, serverAddress: 192.0.2.67, service: {annotations: {metallb.io/loadBalancerIPs: 192.0.2.67}}}\nnetworkPolicy: {enabled: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		// DNS on 5353 needs no low port, but DHCP binds UDP 67 as uid 65532.
		if dig(r.pod(t), "spec", "securityContext", "sysctls", 0, "name") != "net.ipv4.ip_unprivileged_port_start" {
			t.Errorf("uid 65532 binding UDP 67 needs the ip_unprivileged_port_start sysctl")
		}
		svc := r.object(t, "Service", "kudurru-dhcp")
		if dig(svc, "spec", "loadBalancerIP") != "192.0.2.67" || dig(svc, "spec", "externalTrafficPolicy") != "Local" ||
			dig(svc, "spec", "selector", "kudurru.io/dhcp-active") != "true" || dig(svc, "spec", "ports", 0, "protocol") != "UDP" {
			t.Errorf("DHCP Service: %v", dig(svc, "spec"))
		}
		if dig(svc, "spec", "allocateLoadBalancerNodePorts") != true {
			t.Errorf("DHCP Service: allocateLoadBalancerNodePorts must keep the default of Kubernetes")
		}
		if cfg := r.config(t); !cfg.DHCP.Enabled || cfg.DHCP.ServerIP != "192.0.2.67" || cfg.DHCP.Interface != "eth0" {
			t.Errorf("node dhcp settings = %+v", cfg.DHCP)
		}
		if role := fmt.Sprint(dig(r.object(t, "Role", "kudurru"), "rules")); !strings.Contains(role, "dhcpleases") || !strings.Contains(role, "pods") {
			t.Errorf("Role lacks the DHCP rules: %s", role)
		}
		r.wantObject(t, "ValidatingAdmissionPolicy", "kudurru-"+releaseNS+"-dhcp-label")
		r.wantObject(t, "ValidatingAdmissionPolicyBinding", "kudurru-"+releaseNS+"-dhcp-label")
		if np := r.object(t, "NetworkPolicy", "kudurru"); !strings.Contains(fmt.Sprint(dig(np, "spec", "ingress")), "67") {
			t.Errorf("NetworkPolicy does not admit UDP 67")
		}
	}},
	{name: "kubernetes-impersonate", values: "auth: {kubernetes: {mode: impersonate}, oidc: {providers: [{id: corp, issuer: 'https://login.example.com', clientID: kudurru, clientSecretRef: {name: kudurru-oidc, key: client-secret}, redirectURL: 'https://dns.example.com/api/v1/auth/oidc/corp/callback'}]}}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		// D386: the impersonate verb only when the mode is set, and the node
		// file carries the mode next to the identity providers.
		var found bool
		for _, rule := range list(dig(r.object(t, "ClusterRole", "kudurru"), "rules")) {
			m := mapOf(rule)
			if slices.Contains(list(m["verbs"]), any("impersonate")) {
				found = true
				if fmt.Sprint(m["apiGroups"]) != "[]" || fmt.Sprint(m["resources"]) != "[users groups serviceaccounts]" || len(list(m["verbs"])) != 1 {
					t.Errorf("impersonate rule %v", m)
				}
			}
		}
		if !found {
			t.Error("auth.kubernetes.mode=impersonate rendered no impersonate rule")
		}
		if rules := fmt.Sprint(dig(r.object(t, "Role", "kudurru"), "rules")); strings.Contains(rules, "impersonate") {
			t.Errorf("the namespaced Role grants impersonate: %s", rules)
		}
		cfg := r.config(t)
		if cfg.Auth.Kubernetes.Mode != "impersonate" || len(cfg.Auth.IdentityProviders) != 1 {
			t.Errorf("node config auth = %+v", cfg.Auth)
		}
	}},
	{name: "kubernetes-external-zones", values: "externalZones: {enabled: true}", wantKind: "Deployment", check: func(t *testing.T, r *rendered) {
		// D402: read-only access to the source kinds only when enabled, in
		// the ClusterRole (sources live in any namespace), and the node file
		// turns the adapter on.
		want := map[string]string{"[networking.k8s.io]": "[ingresses]", "[gateway.networking.k8s.io]": "[gateways httproutes grpcroutes tlsroutes]"}
		for _, rule := range list(dig(r.object(t, "ClusterRole", "kudurru"), "rules")) {
			m := mapOf(rule)
			groups := fmt.Sprint(m["apiGroups"])
			if resources, ok := want[groups]; ok {
				if fmt.Sprint(m["resources"]) != resources || fmt.Sprint(m["verbs"]) != "[get list watch]" {
					t.Errorf("external zone source rule %v", m)
				}
				delete(want, groups)
			}
		}
		if len(want) != 0 {
			t.Errorf("externalZones.enabled rendered no rule for %v", want)
		}
		if rules := fmt.Sprint(dig(r.object(t, "Role", "kudurru"), "rules")); strings.Contains(rules, "ingresses") || strings.Contains(rules, "httproutes") {
			t.Errorf("the namespaced Role reads external zone sources: %s", rules)
		}
		if !r.config(t).ExternalZones.Enabled {
			t.Error("externalZones.enabled did not reach the node config")
		}
	}},
	{name: "everything", values: "edge: {enabled: true, tlsSecretName: dns-tls}\nservice: {dot: {enabled: true}, doh: {enabled: true}}\nvip: {provider: metallb, address: 192.0.2.53}\ningress: {enabled: true, host: dns.example.com}\nserviceMonitor: {enabled: true}\nprometheusRule: {enabled: true}\ngrafanaDashboard: {enabled: true}\nnetworkPolicy: {enabled: true, apiFrom: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: ingress-nginx}}}]}\npriorityClassName: system-cluster-critical\nexternalDNS: {webhook: {enabled: true}}\nauth: {bootstrapToken: {enabled: true}}", wantKind: "Deployment"},
}

const seedObjects = `objects:
  - apiVersion: kudurru.io/v1alpha1
    kind: DNSZone
    metadata: {name: home}
    spec: {zoneName: home.arpa., type: primary}
  - apiVersion: kudurru.io/v1alpha1
    kind: BlockList
    metadata: {name: ads}
    spec: {mode: block, sources: [{url: "https://raw.githubusercontent.com/StevenBlack/hosts/master/hosts"}]}
`

// failCases must not render.
var failCases = []struct{ name, values, want string }{
	{"bad-mode", "mode: docker", "mode must be"},
	{"bad-vip", "vip: {provider: bgp}", "vip.provider must be"},
	{"bad-edge-mode", "edge: {enabled: true, mode: host}", "edge.mode must be"},
	{"keepalived-without-edge", "vip: {provider: keepalived, address: 10.0.0.53/24, keepalived: {interface: eth0}}", "needs edge.enabled"},
	{"keepalived-sidecar", "edge: {enabled: true, mode: sidecar}\nvip: {provider: keepalived, address: 10.0.0.53/24, keepalived: {interface: eth0}}", "sidecar"},
	{"keepalived-without-address", "edge: {enabled: true}\nvip: {provider: keepalived, keepalived: {interface: eth0}}", "vip.address"},
	{"keepalived-not-cidr", "edge: {enabled: true}\nvip: {provider: keepalived, address: 10.0.0.53, keepalived: {interface: eth0}}", "CIDR"},
	{"keepalived-without-interface", "edge: {enabled: true}\nvip: {provider: keepalived, address: 10.0.0.53/24}", "interface"},
	{"metallb-without-address", "vip: {provider: metallb}", "vip.address"},
	{"dot-without-tls", "service: {dot: {enabled: true}}", "tls.secretName"},
	{"dot-edge-without-tls", "edge: {enabled: true}\nservice: {doh: {enabled: true}}", "edge.tlsSecretName"},
	{"hostnetwork-without-net-bind-service", "hostNetwork: {enabled: true}\nsecurityContext: {capabilities: {drop: [ALL], add: []}}", "NET_BIND_SERVICE"},
	{"hostnetwork-persistence", "hostNetwork: {enabled: true}\npersistence: {querylog: {enabled: true}}", "hostNetwork DaemonSet"},
	{"ingress-without-host", "ingress: {enabled: true}", "ingress.host"},
	{"bad-ingress-kind", "ingress: {kind: Gateway}", "ingress.kind"},
	{"traefik-wrong-tls-shape", "ingress: {enabled: true, kind: IngressRoute, host: dns.example.com, tls: [{secretName: dns-tls}]}", "ingress.traefik.tls"},
	{"traefik-without-entrypoints", "ingress: {enabled: true, kind: IngressRoute, host: dns.example.com, traefik: {entryPoints: []}}", "entryPoints"},
	{"traefik-invalid-host-rule", "ingress: {enabled: true, kind: IngressRoute, host: 'dns.example.com` || Path(`/admin'}", "ingress.host"},
	{"traefik-invalid-cookie", "ingress: {enabled: true, kind: IngressRoute, host: dns.example.com, traefik: {sticky: {cookie: {sameSite: invalid}}}}", "sameSite"},
	{"values-of-an-older-chart", "agentIngress: null", "--reset-then-reuse-values"},
	{"agent-ingress-without-host", "agentIngress: {enabled: true}", "agentIngress.host"},
	{"bad-agent-ingress-kind", "agentIngress: {kind: Gateway}", "agentIngress.kind"},
	{"agent-ingressroute-wrong-tls-shape", "agentIngress: {enabled: true, kind: IngressRoute, host: agent.example.com, tls: [{secretName: agent-tls}]}", "agentIngress.traefik.tls"},
	{"agent-ingressroute-without-entrypoints", "agentIngress: {enabled: true, kind: IngressRoute, host: agent.example.com, traefik: {entryPoints: []}}", "agentIngress.traefik.entryPoints"},
	{"agent-ingressroute-invalid-host-rule", "agentIngress: {enabled: true, kind: IngressRoute, host: 'agent.example.com`) || Host(`dns.example.com'}", "agentIngress.host"},
	{"agent-ingress-on-the-dashboard-host", "ingress: {enabled: true, host: dns.example.com}\nagentIngress: {enabled: true, host: dns.example.com}", "publishes the whole dashboard"},
	{"devices-port-of-the-api", "dns: {devices: {enabled: true, port: 8080}}", "already used by the API"},
	{"devices-port-of-doh", "tls: {secretName: dns-tls}\ndns: {devices: {enabled: true, port: 443}}\nservice: {doh: {enabled: true}}", "already used by service.doh"},
	{"devices-port-of-doh3", "tls: {secretName: dns-tls}\ndns: {devices: {enabled: true, port: 443, http3: true}}\nservice: {doh3: {enabled: true}}", "already used by service.doh3"},
	{"bad-devices-port", "dns: {devices: {enabled: true, port: 70000}}", "dns.devices.port must be"},
	{"bad-edge-devices", "edge: {enabled: true, devices: yes-please}", "edge.devices must be off, allow or only"},
	{"edge-devices-sidecar", "edge: {enabled: true, mode: sidecar, tlsSecretName: dns-tls, devices: allow}\nservice: {doh: {enabled: true}}", "no PROXYv2 secret"},
	{"edge-devices-without-doh", "edge: {enabled: true, devices: allow}", "service.doh or service.doh3"},
	{"bad-api-affinity", "service: {api: {sessionAffinity: Cookie}}", "sessionAffinity"},
	{"api-affinity-timeout-zero", "service: {api: {sessionAffinity: ClientIP, sessionAffinityConfig: {clientIP: {timeoutSeconds: 0}}}}", "timeoutSeconds"},
	{"api-affinity-timeout-long", "service: {api: {sessionAffinity: ClientIP, sessionAffinityConfig: {clientIP: {timeoutSeconds: 86401}}}}", "timeoutSeconds"},
	{"short-proxy-secret", "edge: {enabled: true, proxyProtocolSecret: short}", "at least 32 bytes"},
	{"edge-backend-53", "edge: {enabled: true, backendPort: 53}", "backendPort"},
	{"block-page-without-address", "blockPage: {enabled: true}", "blockPage.ipv4 or blockPage.ipv6"},
	{"dhcp-without-address", "dhcp: {enabled: true}", "dhcp.serverAddress"},
	{"dhcp-standalone", "mode: standalone\ndhcp: {enabled: true, serverAddress: 192.0.2.67}", "config.node.dhcp"},
	{"dhcp-cluster-traffic-policy", "dhcp: {enabled: true, serverAddress: 192.0.2.67, service: {externalTrafficPolicy: Cluster}}", "externalTrafficPolicy must be Local"},
	{"bad-kubernetes-mode", "auth: {kubernetes: {mode: impersonation}}", "auth.kubernetes.mode must be sar or impersonate"},
	{"impersonate-standalone", "mode: standalone\nauth: {kubernetes: {mode: impersonate}}", "needs mode kubernetes"},
	{"impersonate-through-config-node", "config: {node: {auth: {kubernetes: {mode: impersonate}}}}", "set auth.kubernetes.mode, not config.node"},
	{"external-zones-standalone", "mode: standalone\nexternalZones: {enabled: true}", "externalZones.enabled reads Kubernetes"},
	{"external-zones-through-config-node", "config: {node: {externalZones: {enabled: true}}}", "set externalZones.enabled, not config.node"},
	{"external-zones-through-config-settings", "config: {settings: {externalZones: {enabled: true}}}", "set externalZones.enabled, not config.settings"},
	{"impersonate-through-config-settings", "config: {settings: {auth: {kubernetes: {mode: impersonate}}}}", "set auth.kubernetes.mode, not config.settings"},
	{"dhcp-hostnetwork", "hostNetwork: {enabled: true}\ndhcp: {enabled: true, serverAddress: 192.0.2.67}", "hostNetwork"},
}

// helmBin returns the helm binary or skips the test.
func helmBin(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("helm")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("helm is required in CI")
		}
		t.Skip("helm not installed; the CI helm job runs the render matrix")
	}
	return p
}

// renderChart runs helm template for a values document.
func renderChart(t *testing.T, values string) ([]byte, error) {
	t.Helper()
	root := repoRoot(t)
	args := []string{"template", "kudurru", filepath.Join(root, "deploy/helm/kudurru"), "--namespace", releaseNS}
	if values != "" {
		f := filepath.Join(t.TempDir(), "values.yaml")
		if err := os.WriteFile(f, []byte(values), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--values", f)
	}
	cmd := exec.Command(helmBin(t), args...) //nolint:gosec // fixed binary, test arguments
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, stderr.String())
	}
	return out, nil
}

func TestChartRenderMatrix(t *testing.T) {
	for _, tc := range chartCases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := renderChart(t, tc.values)
			if err != nil {
				t.Fatalf("helm template: %v", err)
			}
			r := newRendered(t, out)
			r.checkGeneric(t)
			if k := r.workloadKind(t); k != tc.wantKind {
				t.Errorf("kudurru workload is a %s, want %s", k, tc.wantKind)
			}
			listeners := r.config(t).Listeners
			if listeners.ProxyProtocolSecretFile != "" {
				// Stand in for the Secret mounted in the pod, then run
				// the same policy construction as kudurru serve.
				listeners.ProxyProtocolSecretFile = filepath.Join(t.TempDir(), "proxy-secret")
				if err := os.WriteFile(listeners.ProxyProtocolSecretFile, []byte(strings.Repeat("0123456789abcdef", 4)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			policy, err := dnsserver.PolicyFromConfig(listeners)
			if err != nil {
				t.Fatalf("DNS policy rejects rendered listeners: %v", err)
			}
			if policy.Enabled() != (len(listeners.ProxyProtocolFrom) > 0) {
				t.Fatal("DNS policy enabled state does not match proxyProtocolFrom")
			}
			if tc.check != nil {
				tc.check(t, r)
			}
		})
	}
}

func TestChartRejectsInvalidValues(t *testing.T) {
	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := renderChart(t, tc.values)
			if err == nil {
				t.Fatalf("values rendered; want a failure mentioning %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

// TestChartChecksumCoversNodeFileOnly pins D25/D106: a change to the node
// file rolls the pods; settings keys (the hot-reloaded settings ConfigMap)
// and anything else leave the template alone.
func TestChartChecksumCoversNodeFileOnly(t *testing.T) {
	checksum := func(values string) string {
		out, err := renderChart(t, values)
		if err != nil {
			t.Fatal(err)
		}
		r := newRendered(t, out)
		return str(dig(r.pod(t), "metadata", "annotations", "checksum/node-config"))
	}
	base := checksum("")
	if base == "" {
		t.Fatal("no checksum/node-config annotation")
	}
	if got := checksum("config: {node: {log: {level: debug}}}"); got == base {
		t.Errorf("a node key change must roll the pods")
	}
	if got := checksum("serviceMonitor: {enabled: true}\nresources: {requests: {cpu: 200m}}"); got != base {
		t.Errorf("changes outside the node file must not change the checksum")
	}
	if got := checksum("config: {settings: {cache: {maxEntries: 1}}}"); got != base {
		t.Errorf("a settings change must not roll the pods (D106)")
	}
}

// TestChartLint runs helm lint on both charts.
func TestChartLint(t *testing.T) {
	root := repoRoot(t)
	for _, c := range []string{"deploy/helm/kudurru", "deploy/helm/kudurru-crds"} {
		cmd := exec.Command(helmBin(t), "lint", "--strict", filepath.Join(root, c)) //nolint:gosec // fixed binary
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("helm lint %s: %v\n%s", c, err, out)
		}
	}
}

// TestCRDChartMatchesBases keeps deploy/helm/kudurru-crds/templates equal to
// deploy/kustomize/crd/bases (make manifests is the source) plus the
// helm.sh/resource-policy: keep annotation that stops `helm uninstall` from
// deleting the CRDs and with them every kudurru.io object.
func TestCRDChartMatchesBases(t *testing.T) {
	root := repoRoot(t)
	bases, err := filepath.Glob(filepath.Join(root, "deploy/kustomize/crd/bases/*.yaml"))
	if err != nil || len(bases) == 0 {
		t.Fatalf("no CRD bases: %v", err)
	}
	const marker = "    controller-gen.kubebuilder.io/version:"
	for _, b := range bases {
		base, err := os.ReadFile(b) //nolint:gosec // repository file
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		for _, line := range strings.SplitAfter(string(base), "\n") {
			want.WriteString(line)
			if strings.HasPrefix(line, marker) {
				want.WriteString("    helm.sh/resource-policy: keep\n")
			}
		}
		got, err := os.ReadFile(filepath.Join(root, "deploy/helm/kudurru-crds/templates", filepath.Base(b))) //nolint:gosec // repository file
		if err != nil || !bytes.Equal(got, want.Bytes()) {
			t.Errorf("deploy/helm/kudurru-crds/templates/%s differs from deploy/kustomize/crd/bases; run make manifests", filepath.Base(b))
		}
		if !strings.Contains(string(got), "helm.sh/resource-policy: keep") {
			t.Errorf("deploy/helm/kudurru-crds/templates/%s lacks helm.sh/resource-policy: keep", filepath.Base(b))
		}
	}
}
