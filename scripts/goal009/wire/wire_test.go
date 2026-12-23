package wire

import "testing"

func TestAccounting(t *testing.T) {
	var s Stats
	for _, k := range []Key{{1, 2}, {1, 1}, {2, 1}, {1, 1}} {
		b := make([]byte, 64)
		Encode(b, 42, k, true)
		id, got, sink, ok := Decode(b)
		if !ok || id != 42 || got != k || !sink {
			t.Fatal("decode")
		}
		s.Add(got)
		b[24]++
		if _, _, _, ok := Decode(b); ok {
			t.Fatal("corruption")
		}
	}
	if s.Received != 3 || s.Duplicate != 1 || s.Reordered != 1 {
		t.Fatal(s)
	}
}
