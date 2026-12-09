package main

import (
	"fmt"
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
	pool        sync.Pool
	prevNetRx   uint64
	prevNetTx   uint64
	prevDiskRd  uint64
	prevDiskWr  uint64
	prevTime    time.Time
	initialized bool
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
	p.PerCoreCPU = p.PerCoreCPU[:0]
	p.Disks = p.Disks[:0]
	p.TopProcesses = p.TopProcesses[:0]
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
		Version:       "1.0.0",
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
	if vm, err := mem.VirtualMemory(); err == nil && vm != nil {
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
	if procs, err := process.Processes(); err == nil {
		p.ProcessCount = len(procs)
		type procSnap struct {
			info shared.ProcessInfo
		}
		snaps := make([]shared.ProcessInfo, 0, len(procs))
		for _, pr := range procs {
			name, _ := pr.Name()
			if name == "" {
				continue
			}
			cpuPct, _ := pr.CPUPercent()
			memInfo, _ := pr.MemoryInfo()
			var memMB float64
			if memInfo != nil {
				memMB = round2(float64(memInfo.RSS) / (1024 * 1024))
			}
			statuses, _ := pr.Status()
			st := "S"
			if len(statuses) > 0 {
				st = statuses[0]
			}
			snaps = append(snaps, shared.ProcessInfo{
				PID:        pr.Pid,
				Name:       name,
				CPUPercent: round2(cpuPct),
				MemMB:      memMB,
				Status:     st,
			})
		}
		sort.Slice(snaps, func(i, j int) bool {
			if snaps[i].CPUPercent != snaps[j].CPUPercent {
				return snaps[i].CPUPercent > snaps[j].CPUPercent
			}
			return snaps[i].MemMB > snaps[j].MemMB
		})
		limit := 8
		if len(snaps) < limit {
			limit = len(snaps)
		}
		p.TopProcesses = append(p.TopProcesses, snaps[:limit]...)
	}

	return p
}

func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}
