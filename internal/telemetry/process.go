package telemetry

import (
	"bufio"
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	otelruntime "go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"
)

// startProcessMetrics reports Go runtime metrics through OTel, so they are
// pushed over OTLP too (the go_* series on /metrics come from the Prometheus
// client's default registry and only exist on scrape). It also reports CPU
// use against the container's CPU quota and how often the kernel throttled
// the process for exceeding it. On a small hosted plan that throttling is
// often the real limit on throughput.
func startProcessMetrics() error {
	if err := otelruntime.Start(otelruntime.WithMinimumReadMemStatsInterval(10 * time.Second)); err != nil {
		return err
	}

	cpuTime, _ := meter.Float64ObservableCounter("process.cpu.time",
		otelmetric.WithDescription("CPU time used by the process, user plus system"), otelmetric.WithUnit("s"))
	cpuLimit, _ := meter.Float64ObservableGauge("process.cpu.limit",
		otelmetric.WithDescription("CPU cores the container may use (cgroup quota), or the host's core count if unlimited"))
	gomaxprocs, _ := meter.Int64ObservableGauge("runtime.go.gomaxprocs",
		otelmetric.WithDescription("GOMAXPROCS: OS threads that may run Go code at once"))
	rss, _ := meter.Int64ObservableGauge("process.memory.rss",
		otelmetric.WithDescription("Resident memory of the process"), otelmetric.WithUnit("By"))
	memLimit, _ := meter.Int64ObservableGauge("process.memory.limit",
		otelmetric.WithDescription("Container memory limit (cgroup), when one is set"), otelmetric.WithUnit("By"))
	throttledPeriods, _ := meter.Int64ObservableCounter("container.cpu.throttled.periods",
		otelmetric.WithDescription("Scheduler periods in which the container hit its CPU quota"))
	throttledTime, _ := meter.Float64ObservableCounter("container.cpu.throttled.time",
		otelmetric.WithDescription("Time the container was paused for exceeding its CPU quota"), otelmetric.WithUnit("s"))

	userAttr := otelmetric.WithAttributes(attribute.String("state", "user"))
	sysAttr := otelmetric.WithAttributes(attribute.String("state", "system"))

	_, err := meter.RegisterCallback(func(_ context.Context, o otelmetric.Observer) error {
		var ru syscall.Rusage
		if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) == nil {
			o.ObserveFloat64(cpuTime, tvSeconds(ru.Utime), userAttr)
			o.ObserveFloat64(cpuTime, tvSeconds(ru.Stime), sysAttr)
		}
		o.ObserveFloat64(cpuLimit, cgroupCPULimit())
		o.ObserveInt64(gomaxprocs, int64(runtime.GOMAXPROCS(0)))
		if v, ok := procStatusBytes("VmRSS:"); ok {
			o.ObserveInt64(rss, v)
		}
		if v, ok := cgroupMemoryLimit(); ok {
			o.ObserveInt64(memLimit, v)
		}
		if st, ok := cgroupCPUStat(); ok {
			o.ObserveInt64(throttledPeriods, st["nr_throttled"])
			o.ObserveFloat64(throttledTime, float64(st["throttled_usec"])/1e6)
		}
		return nil
	}, cpuTime, cpuLimit, gomaxprocs, rss, memLimit, throttledPeriods, throttledTime)
	return err
}

func tvSeconds(tv syscall.Timeval) float64 {
	return float64(tv.Sec) + float64(tv.Usec)/1e6
}

// cgroupCPULimit reads the cgroup v2 quota ("max 100000" means unlimited),
// then the cgroup v1 files, and falls back to the host's core count.
func cgroupCPULimit() float64 {
	if b, err := os.ReadFile("/sys/fs/cgroup/cpu.max"); err == nil {
		f := strings.Fields(string(b))
		if len(f) == 2 && f[0] != "max" {
			q, err1 := strconv.ParseFloat(f[0], 64)
			p, err2 := strconv.ParseFloat(f[1], 64)
			if err1 == nil && err2 == nil && p > 0 {
				return q / p
			}
		}
		return float64(runtime.NumCPU())
	}
	q, err1 := readInt("/sys/fs/cgroup/cpu/cpu.cfs_quota_us")
	p, err2 := readInt("/sys/fs/cgroup/cpu/cpu.cfs_period_us")
	if err1 == nil && err2 == nil && q > 0 && p > 0 {
		return float64(q) / float64(p)
	}
	return float64(runtime.NumCPU())
}

func cgroupMemoryLimit() (int64, bool) {
	for _, path := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		if v, err := readInt(path); err == nil && v > 0 && v < 1<<60 {
			return v, true
		}
	}
	return 0, false
}

// cgroupCPUStat returns nr_throttled and throttled_usec. cgroup v1 reports
// throttled_time in nanoseconds, so it is converted to the v2 name and unit.
func cgroupCPUStat() (map[string]int64, bool) {
	out := map[string]int64{}
	for _, path := range []string{"/sys/fs/cgroup/cpu.stat", "/sys/fs/cgroup/cpu/cpu.stat"} {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			kv := strings.Fields(sc.Text())
			if len(kv) != 2 {
				continue
			}
			v, err := strconv.ParseInt(kv[1], 10, 64)
			if err != nil {
				continue
			}
			switch kv[0] {
			case "nr_throttled", "throttled_usec":
				out[kv[0]] = v
			case "throttled_time":
				out["throttled_usec"] = v / 1000
			}
		}
		f.Close()
		if _, ok := out["nr_throttled"]; ok {
			return out, true
		}
	}
	return nil, false
}

func procStatusBytes(field string) (int64, bool) {
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, field) {
			fs := strings.Fields(line[len(field):])
			if len(fs) >= 1 {
				kb, err := strconv.ParseInt(fs[0], 10, 64)
				return kb * 1024, err == nil
			}
		}
	}
	return 0, false
}

func readInt(path string) (int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
}
