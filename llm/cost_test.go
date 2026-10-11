package llm

import (
	"math"
	"testing"
)

func TestCost(t *testing.T) {
	c, ok := Cost(map[string]Usage{"openai/gpt-oss-120b": {Input: 1_000_000, Output: 1_000_000}, "openai/gpt-oss-20b": {Input: 2_000_000}})
	if !ok || math.Abs(c-1.10) > 1e-9 {
		t.Fatalf("cost %v, %v", c, ok)
	}
	if _, ok := Cost(map[string]Usage{"mystery": {Input: 1}}); ok {
		t.Fatal("priced a model with no known price")
	}
	if _, ok := Cost(map[string]Usage{"mystery": {}}); !ok {
		t.Fatal("an unused model shouldn't make the cost unknown")
	}
}
