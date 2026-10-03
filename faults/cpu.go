package faults

import "runtime"

// CPUBurn keeps every core busy until stopped.
type CPUBurn struct {
	stop chan struct{}
}

func (*CPUBurn) Name() string        { return "cpu" }
func (*CPUBurn) Description() string { return "Spin every CPU core at 100%" }

func (c *CPUBurn) Start() error {
	c.stop = make(chan struct{})
	for range runtime.NumCPU() {
		go spin(c.stop)
	}
	return nil
}

func (c *CPUBurn) Stop() error {
	if c.stop != nil {
		close(c.stop)
		c.stop = nil
	}
	return nil
}

func spin(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		default:
		}
	}
}
