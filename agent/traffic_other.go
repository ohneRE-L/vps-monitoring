//go:build !windows && !linux

package main

import "context"

func (m *trafficMeter) observe(context.Context) error { return errTrafficUnsupported }
