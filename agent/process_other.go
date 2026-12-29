//go:build !linux

package main

import (
	"github.com/shirou/gopsutil/v3/process"
	"server-monitor/shared"
)

func processList() ([]*process.Process, error) { return process.Processes() }

func readProcess(pr *process.Process) (shared.ProcessInfo, processSample, bool) {
	return readGenericProcess(pr)
}
