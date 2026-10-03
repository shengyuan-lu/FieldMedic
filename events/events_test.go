package events

import "testing"

func TestSinceAndCap(t *testing.T) {
	l := NewLog(2)
	for range 3 {
		l.Add("observe", "", nil)
	}
	if got := l.Since(0); len(got) != 2 || got[0].ID != 2 {
		t.Fatalf("got %+v", got)
	}
	if got := l.Since(3); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}
