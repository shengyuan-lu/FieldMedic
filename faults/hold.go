package faults

import (
	"context"
	"os"
	"runtime"
	"time"

	"github.com/shengyuan-lu/fieldmedic/host"
)

// BurnCPU keeps every core busy until ctx ends.
func BurnCPU(ctx context.Context) {
	for range runtime.NumCPU() {
		go func() {
			for ctx.Err() == nil {
			}
		}()
	}
	<-ctx.Done()
}

const (
	hogChunk = 32 << 20 // memory is taken this much at a time
	pageSize = 4096
)

// HoldMemory takes memory until host usage reaches targetPct, at most maxBytes,
// until ctx ends. Each second it touches every page it holds, so the kernel keeps
// them in RAM rather than swapping them out as the coldest pages on the machine,
// and tops up if usage drifted below the target.
func HoldMemory(ctx context.Context, targetPct float64, maxBytes uint64) {
	h := &hog{target: targetPct, max: maxBytes, chunk: hogChunk, read: host.ReadMemory}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		h.step()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// oomMaxBytes caps ExhaustMemory where no memory limit stops it first.
const oomMaxBytes = 2 << 30

// ExhaustMemory takes memory until the kernel's OOM killer stops this process. It
// volunteers as the first victim, so nothing else dies.
func ExhaustMemory(ctx context.Context) error {
	if err := os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0); err != nil {
		return err
	}
	var held [][]byte
	for size := uint64(0); size < oomMaxBytes; size += hogChunk {
		b := make([]byte, hogChunk)
		for i := 0; i < len(b); i += pageSize {
			b[i] = 1
		}
		held = append(held, b)
	}
	<-ctx.Done()
	runtime.KeepAlive(held)
	return nil
}

type hog struct {
	target     float64
	max, chunk uint64
	read       func() (host.Memory, error)
	held       [][]byte
	size       uint64
}

func (h *hog) step() {
	if m, err := h.read(); err == nil {
		need := bytesToReach(m.TotalBytes-m.AvailableBytes, m.TotalBytes, h.target)
		for need >= h.chunk && h.size+h.chunk <= h.max {
			h.held = append(h.held, make([]byte, h.chunk))
			h.size += h.chunk
			need -= h.chunk
		}
	}
	for _, b := range h.held {
		for i := 0; i < len(b); i += pageSize {
			b[i]++
		}
	}
}
