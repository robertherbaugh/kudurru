package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// deviceScale is the number of devices to measure with, from KUDURRU_DEVICES_SCALE.
func deviceScale(t *testing.T) int {
	t.Helper()
	total, err := strconv.Atoi(os.Getenv("KUDURRU_DEVICES_SCALE"))
	if err != nil || total < 500 {
		t.Skip("set KUDURRU_DEVICES_SCALE=10000 to measure")
	}
	return total
}

// TestDevicesScale measures a SQLite node at the size of dev-docs/device-agent.md 18:
// 500 enrollments in a row, then as many devices as KUDURRU_DEVICES_SCALE says
// (10000), and what a change costs with them. It is a measurement: it fails only
// when a step fails, and prints its numbers with -v.
func TestDevicesScale(t *testing.T) {
	total := deviceScale(t)
	logged, _ := serveLog(t)
	t.Cleanup(func() {
		seen := map[string]int{}
		for line := range strings.Lines(string(logged())) {
			var entry struct {
				Level, Msg, Error string
			}
			if json.Unmarshal([]byte(line), &entry) == nil && entry.Level != "INFO" {
				seen[entry.Level+" "+entry.Msg+": "+entry.Error]++
			}
		}
		for message, count := range seen {
			t.Logf("log %dx %s", count, message)
		}
	})
	n := startDevicesNode(t, total+10, func(cfg *config.Config) { cfg.Querylog.Enabled = false })
	measureDevices(t, n.deviceAdmin, total)
}

// TestRunServeKubeDevicesScale measures the same with one replica on Kubernetes, where every
// device is a Secret and the client of the API server allows 50 requests a second.
func TestRunServeKubeDevicesScale(t *testing.T) {
	total := deviceScale(t)
	cluster := startDevicesCluster(t)
	cfg := cluster.config("kudurru-0")
	startLicensedMount(t, cfg, deviceSeatsKey(t, total+10))
	admin := newDeviceAdmin(t, cfg.Listeners.API.Address, kubeDevicesPassword)
	cluster.settings(cfg, kubeDevicesOn(cfg))
	admin.awaitListener(api.DeviceListenerListening)
	awaitDeviceZone(t, cfg.Listeners.DNS[0].Address)
	measureDevices(t, admin, total)
}

func measureDevices(t *testing.T, n *deviceAdmin, total int) {
	t.Helper()
	t.Logf("no devices: heap %d MiB", heapMiB())
	link := n.token(map[string]any{"maxUses": total + 10, "expiresIn": "24h", "replaceSameMachine": false}).Link

	enroll := func(i int) time.Duration {
		l := newLaptop(t, link, fmt.Sprintf("scale-%05d", i))
		defer l.transport.CloseIdleConnections()
		start := time.Now()
		l.enroll()
		return time.Since(start)
	}
	var row []time.Duration
	start := time.Now()
	for i := range 500 {
		row = append(row, enroll(i))
	}
	t.Logf("500 enrollments in a row: %v, each p50 %v p95 %v max %v", time.Since(start).Round(time.Millisecond), percentile(row, 50), percentile(row, 95), percentile(row, 100))

	start = time.Now()
	work := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var together []time.Duration
	for range 50 {
		wg.Go(func() {
			for i := range work {
				d := enroll(i)
				mu.Lock()
				together = append(together, d)
				mu.Unlock()
			}
		})
	}
	last1000 := time.Now()
	for i := 500; i < total; i++ {
		work <- i
		if (i+1)%1000 == 0 {
			t.Logf("%d devices: the last ones took %v, heap %d MiB", i+1, time.Since(last1000).Round(time.Millisecond), heapMiB())
			last1000 = time.Now()
		}
	}
	close(work)
	wg.Wait()
	took := time.Since(start)
	t.Logf("%d enrollments, 50 at a time: %v (%.0f/s), each p50 %v p95 %v max %v", len(together), took.Round(time.Millisecond), float64(len(together))/took.Seconds(), percentile(together, 50), percentile(together, 95), percentile(together, 100))

	t.Logf("%d devices: heap %d MiB", total, heapMiB())
	last := newLaptop(t, link, "scale-last")
	start = time.Now()
	last.enroll()
	t.Logf("one more enrollment: %v", time.Since(start).Round(time.Millisecond))
	last.resolves()
	var queries []time.Duration
	for range 500 {
		start = time.Now()
		if _, err := last.ask("www.devices.test."); err != nil {
			t.Fatal(err)
		}
		queries = append(queries, time.Since(start))
	}
	t.Logf("one query on an open connection: p50 %v p95 %v", percentile(queries, 50), percentile(queries, 95))
	start = time.Now()
	n.await(http.MethodGet, "/devices?limit=100", nil, http.StatusOK, nil)
	t.Logf("a page of the device list: %v", time.Since(start).Round(time.Millisecond))
	start = time.Now()
	n.await(http.MethodDelete, "/devices/"+last.device.ID, nil, http.StatusNoContent, nil)
	t.Logf("revoke: %v", time.Since(start).Round(time.Millisecond))
	last.refused(deviceproto.RefusalUnknown)
	t.Logf("revoke to refusal: %v", time.Since(start).Round(time.Millisecond))
}

func percentile(d []time.Duration, p int) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := slices.Clone(d)
	slices.Sort(s)
	return s[(len(s)-1)*p/100].Round(10 * time.Microsecond)
}

func heapMiB() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc >> 20
}
