package faults

import (
	"fmt"
	"runtime/debug"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

// MemoryHog holds enough memory to push host usage to TargetPct, capped at MaxBytes
// so it stays under the injector container's memory limit.
type MemoryHog struct {
	TargetPct float64
	MaxBytes  uint64
	buf       []byte
}

func (*MemoryHog) Name() Name { return NameMemory }

func (m *MemoryHog) Description() string {
	return fmt.Sprintf("Hold memory until host usage reaches %.0f%%", m.TargetPct)
}

func (m *MemoryHog) Start() error {
	info, err := sysinfo.ReadMemory()
	if err != nil {
		return err
	}
	need := min(bytesToReach(info.TotalBytes-info.AvailableBytes, info.TotalBytes, m.TargetPct), m.MaxBytes)
	m.buf = make([]byte, need)
	for i := 0; i < len(m.buf); i += 4096 { // touch each page so it is actually resident
		m.buf[i] = 1
	}
	return nil
}

func (m *MemoryHog) Stop() error {
	m.buf = nil
	debug.FreeOSMemory()
	return nil
}
