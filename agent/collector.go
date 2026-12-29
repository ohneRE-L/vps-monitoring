package main

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/net"
	"github.com/shirou/gopsutil/v3/process"

	"server-monitor/shared"
)

// Collector gathers OS & hardware metrics via gopsutil using sync.Pool to minimize GC pressure.
type Collector struct {
	processTimes    map[int32]processSample
	lastProcesses   []shared.ProcessInfo
	lastProcessTime time.Time
	processCount    int
	self            shared.ProcessInfo
	pool            sync.Pool
	prevNetRx       uint64
	prevNetTx       uint64
	prevDiskRd      uint64
	prevDiskWr      uint64
	prevTime        time.Time
	initialized     bool
}

func NewCollector() *Collector {
	return &Collector{
		pool: sync.Pool{
			New: func() any {
				return &shared.TelemetryPayload{
					PerCoreCPU:   make([]float64, 0, runtime.NumCPU()),
					Disks:        make([]shared.DiskPartition, 0, 4),
					TopProcesses: make([]shared.ProcessInfo, 0, 10),
				}
			},
		},
	}
}

func (c *Collector) Acquire() *shared.TelemetryPayload {
	p := c.pool.Get().(*shared.TelemetryPayload)
	perCore := p.PerCoreCPU[:0]
	disks := p.Disks[:0]
	procs := p.TopProcesses[:0]
	*p = shared.TelemetryPayload{
		PerCoreCPU:   perCore,
		Disks:        disks,
		TopProcesses: procs,
	}
	return p
}

func (c *Collector) Release(p *shared.TelemetryPayload) {
	if p != nil {
		c.pool.Put(p)
	}
}

func (c *Collector) HostInfo() shared.AgentHello {
	hi, _ := host.Info()
	vm, _ := mem.VirtualMemory()
	cores, _ := cpu.Counts(true)

	hostname := "unknown"
	osName := runtime.GOOS
	osVer := runtime.GOARCH
	kernelVer := ""
	if hi != nil {
		if hi.Hostname != "" {
			hostname = hi.Hostname
		}
		if hi.Platform != "" {
			osName = hi.Platform
		}
		if hi.PlatformVersion != "" {
			osVer = hi.PlatformVersion
		}
		if hi.KernelVersion != "" {
			kernelVer = hi.KernelVersion
			osVer = fmt.Sprintf("%s (kernel %s)", osVer, kernelVer)
		}
	}
	var memMB int64
	if vm != nil {
		memMB = int64(vm.Total / (1024 * 1024))
	}

	return shared.AgentHello{
		Version:       "1.3.0",
		Hostname:      hostname,
		OSName:        osName,
		OSVersion:     osVer,
		KernelVersion: kernelVer,
		CPUCores:      cores,
		MemTotalMB:    memMB,
	}
}

func (c *Collector) Collect() *shared.TelemetryPayload {
	now := time.Now().UTC()
	p := c.Acquire()
	p.Timestamp = now

	// CPU
	if total, err := cpu.Percent(0, false); err == nil && len(total) > 0 {
		p.CPUPercent = round2(total[0])
	}
	if perCore, err := cpu.Percent(0, true); err == nil {
		for _, v := range perCore {
			p.PerCoreCPU = append(p.PerCoreCPU, round2(v))
		}
	}
	if la, err := load.Avg(); err == nil && la != nil {
		p.LoadAvg1 = round2(la.Load1)
		p.LoadAvg5 = round2(la.Load5)
		p.LoadAvg15 = round2(la.Load15)
	}

	// Memory & Swap
	p.MemAvailableMB = 0
	if vm, err := mem.VirtualMemory(); err == nil && vm != nil {
		p.MemAvailableMB = round2(float64(vm.Available) / (1024 * 1024))
		p.MemUsedMB = round2(float64(vm.Used) / (1024 * 1024))
		p.MemTotalMB = round2(float64(vm.Total) / (1024 * 1024))
		p.MemPercent = round2(vm.UsedPercent)
	}
	if sw, err := mem.SwapMemory(); err == nil && sw != nil {
		p.SwapUsedMB = round2(float64(sw.Used) / (1024 * 1024))
		p.SwapTotalMB = round2(float64(sw.Total) / (1024 * 1024))
	}

	// Disk usage (root/C:\ summary + all mounted partitions)
	rootPath := "/"
	if runtime.GOOS == "windows" {
		rootPath = "C:\\"
	}
	if du, err := disk.Usage(rootPath); err == nil && du != nil {
		p.DiskUsedGB = round2(float64(du.Used) / (1024 * 1024 * 1024))
		p.DiskTotalGB = round2(float64(du.Total) / (1024 * 1024 * 1024))
		p.DiskPercent = round2(du.UsedPercent)
	}
	if parts, err := disk.Partitions(false); err == nil {
		seen := make(map[string]bool, len(parts))
		for _, part := range parts {
			mp := part.Mountpoint
			if mp == "" || seen[mp] {
				continue
			}
			if runtime.GOOS != "windows" && (strings.HasPrefix(mp, "/snap") || strings.HasPrefix(mp, "/run") || strings.HasPrefix(mp, "/sys") || strings.HasPrefix(mp, "/proc") || strings.HasPrefix(mp, "/dev")) {
				continue
			}
			seen[mp] = true
			if du, err := disk.Usage(mp); err == nil && du != nil && du.Total > 0 {
				p.Disks = append(p.Disks, shared.DiskPartition{
					FreeBytes:   du.Free,
					Mountpoint:  mp,
					UsedGB:      round2(float64(du.Used) / (1024 * 1024 * 1024)),
					TotalGB:     round2(float64(du.Total) / (1024 * 1024 * 1024)),
					UsedPercent: round2(du.UsedPercent),
				})
			}
		}
	}

	// Disk I/O rates
	var totalRd, totalWr uint64
	if ioMap, err := disk.IOCounters(); err == nil {
		for _, io := range ioMap {
			totalRd += io.ReadBytes
			totalWr += io.WriteBytes
		}
	}

	// Network I/O rates
	var totalRx, totalTx, rxPkts, txPkts uint64
	if netCounters, err := net.IOCounters(false); err == nil && len(netCounters) > 0 {
		totalRx = netCounters[0].BytesRecv
		totalTx = netCounters[0].BytesSent
		rxPkts = netCounters[0].PacketsRecv
		txPkts = netCounters[0].PacketsSent
	}
	p.NetRxPackets = rxPkts
	p.NetTxPackets = txPkts

	if c.initialized {
		dt := now.Sub(c.prevTime).Seconds()
		if dt > 0.1 {
			if totalRx >= c.prevNetRx {
				p.NetRxMBps = round2(float64(totalRx-c.prevNetRx) / dt / (1024 * 1024))
			}
			if totalTx >= c.prevNetTx {
				p.NetTxMBps = round2(float64(totalTx-c.prevNetTx) / dt / (1024 * 1024))
			}
			if totalRd >= c.prevDiskRd {
				p.DiskReadMBps = round2(float64(totalRd-c.prevDiskRd) / dt / (1024 * 1024))
			}
			if totalWr >= c.prevDiskWr {
				p.DiskWriteMBps = round2(float64(totalWr-c.prevDiskWr) / dt / (1024 * 1024))
			}
		}
	}
	c.prevNetRx = totalRx
	c.prevNetTx = totalTx
	c.prevDiskRd = totalRd
	c.prevDiskWr = totalWr
	c.prevTime = now
	c.initialized = true

	// Uptime & Processes
	if up, err := host.Uptime(); err == nil {
		p.UptimeSec = up
	}
	if now.Sub(c.lastProcessTime) >= 5*time.Second {
		c.sampleProcesses(now)
	}
	p.ProcessCount = c.processCount
	p.TopProcesses = append(p.TopProcesses, c.lastProcesses...)
	p.AgentCPUPercent = c.self.CPUPercent
	p.AgentMemMB = c.self.MemMB
	return p
}

type processSample struct {
	started    int64
	cpuSeconds float64
}

func (c *Collector) sampleProcesses(now time.Time) {
	procs, err := processList()
	if err != nil {
		return
	}
	c.processCount = len(procs)
	elapsed := now.Sub(c.lastProcessTime).Seconds()
	c.lastProcessTime = now
	next := make(map[int32]processSample, len(procs))
	snaps := make([]shared.ProcessInfo, 0, len(procs))
	for _, pr := range procs {
		info, sample, ok := readProcess(pr)
		if !ok {
			continue
		}
		next[pr.Pid] = sample
		if prev, ok := c.processTimes[pr.Pid]; ok && prev.started == sample.started && elapsed > 0 {
			info.CPUPercent = round2(max(0, (sample.cpuSeconds-prev.cpuSeconds)*100/elapsed))
		}
		if pr.Pid == int32(os.Getpid()) {
			c.self = info
		}
		snaps = append(snaps, info)
	}
	c.processTimes = next
	sort.Slice(snaps, func(i, j int) bool {
		if snaps[i].CPUPercent != snaps[j].CPUPercent {
			return snaps[i].CPUPercent > snaps[j].CPUPercent
		}
		return snaps[i].MemMB > snaps[j].MemMB
	})
	c.lastProcesses = append(c.lastProcesses[:0], snaps[:min(8, len(snaps))]...)
}

func readGenericProcess(pr *process.Process) (shared.ProcessInfo, processSample, bool) {
	name, err := pr.Name()
	if err != nil || name == "" {
		return shared.ProcessInfo{}, processSample{}, false
	}
	start, err := pr.CreateTime()
	if err != nil {
		return shared.ProcessInfo{}, processSample{}, false
	}
	times, err := pr.Times()
	if err != nil {
		return shared.ProcessInfo{}, processSample{}, false
	}
	info := shared.ProcessInfo{PID: pr.Pid, Name: name}
	if memory, err := pr.MemoryInfo(); err == nil && memory != nil {
		info.MemMB = round2(float64(memory.RSS) / (1024 * 1024))
	}
	if states, err := pr.Status(); err == nil && len(states) > 0 {
		info.Status = states[0]
	}
	return info, processSample{started: start, cpuSeconds: times.User + times.System}, true
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
