package main

import (
	"testing"
	"time"
)

func TestSummary(t *testing.T) {
	a, b := &stream{}, &stream{}
	a.Sent = 4
	a.Received = 3
	a.lat = []float64{4, 1, 3}
	a.Duplicate = 2
	a.pending = map[uint32]time.Time{4: {}}
	b.Sent = 1
	b.Received = 1
	b.lat = []float64{2}
	b.SendErrors = 1
	r := summary([]*stream{a, b}, 2)
	if r.Lost != 1 || r.Timeout != 1 || r.TxPPS != 2.5 || r.RxPPS != 2 || r.P50us != 3 || r.P95us != 4 || r.P99us != 4 || r.SendErrors != 1 || r.Duplicate != 2 || r.Mbps != 0.001024 {
		t.Fatal(r)
	}
}
