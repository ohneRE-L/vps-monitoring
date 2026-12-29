package main

import (
	"os"
	"strconv"
	"strings"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/process"
	"server-monitor/shared"
)

func processList() ([]*process.Process, error) {
	pids, err := process.Pids()
	if err != nil {
		return nil, err
	}
	list := make([]*process.Process, len(pids))
	for i, pid := range pids {
		list[i] = &process.Process{Pid: pid}
	}
	return list, nil
}

func readProcess(pr *process.Process) (shared.ProcessInfo, processSample, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(int(pr.Pid)) + "/stat")
	if err != nil {
		return shared.ProcessInfo{}, processSample{}, false
	}
	line := string(raw)
	// comm may contain spaces and parentheses. The remaining fields start
	// at field 3 (state), followed by CPU ticks, start time and RSS pages.
	left, right := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if left < 0 || right <= left {
		return shared.ProcessInfo{}, processSample{}, false
	}
	fields := strings.Fields(line[right+1:])
	if len(fields) < 22 {
		return shared.ProcessInfo{}, processSample{}, false
	}
	user, e1 := strconv.ParseInt(fields[11], 10, 64)
	system, e2 := strconv.ParseInt(fields[12], 10, 64)
	start, e3 := strconv.ParseInt(fields[19], 10, 64)
	rss, e4 := strconv.ParseInt(fields[21], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
		return shared.ProcessInfo{}, processSample{}, false
	}
	info := shared.ProcessInfo{PID: pr.Pid, Name: line[left+1 : right], Status: fields[0], MemMB: round2(float64(rss) * float64(os.Getpagesize()) / (1024 * 1024))}
	return info, processSample{started: start, cpuSeconds: float64(user+system) / cpu.ClocksPerSec}, true
}
