package faults

import (
	"runtime"
	"sync/atomic"
)

// CPUBurn keeps every core busy until stopped.
type CPUBurn struct {
	stop *atomic.Bool
}

func (*CPUBurn) Name() Name          { return NameCPU }
func (*CPUBurn) Description() string { return "Spin every CPU core at 100%" }

func (c *CPUBurn) Start() error {
	stop := new(atomic.Bool)
	c.stop = stop
	for range runtime.NumCPU() {
		go func() {
			for !stop.Load() {
			}
		}()
	}
	return nil
}

func (c *CPUBurn) Stop() error {
	if c.stop != nil {
		c.stop.Store(true)
		c.stop = nil
	}
	return nil
}
