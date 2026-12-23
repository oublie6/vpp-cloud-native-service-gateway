// 仅供 Goal009 独立 kind namespace。每个 socket 独立读取，全局在途窗口约束 UDP echo。
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/oublie6/vpp-cloud-native-service-gateway/scripts/goal009/wire"
)

var (
	dst      = flag.String("dst", "", "IPv4:port")
	mode     = flag.String("mode", "udp", "udp, sink, long, new")
	size     = flag.Int("size", 64, "bytes")
	flows    = flag.Int("flows", 32, "sockets")
	window   = flag.Int("window", 256, "UDP echo global limit")
	rate     = flag.Int("pps", 10000, "aggregate target per second")
	duration = flag.Duration("duration", 3*time.Second, "send interval")
	drain    = flag.Duration("drain", 500*time.Millisecond, "grace period")
	id       = flag.Uint64("id", 0, "registered run")
)

type result struct {
	wire.Stats
	Sent, Late, Timeout, Lost                    int
	P50us, P95us, P99us, TxPPS, RxPPS, Mbps, CPU float64
}
type stream struct {
	result
	sync.Mutex
	pending map[uint32]time.Time
	lat     []float64
}

func (s *stream) read(c net.Conn, flow uint32, slots chan struct{}) {
	b := make([]byte, 2048)
	for {
		n, err := c.Read(b)
		if err != nil {
			if e, ok := err.(*net.OpError); ok && !e.Timeout() && !time.Now().After(deadline) {
				continue
			}
			return
		}
		now := time.Now()
		s.Lock()
		run, k, sink, ok := wire.Decode(b[1:max(1, n)])
		if !ok || sink || n != *size+1 || b[0] != 'A' || run != *id || k.Flow != flow {
			s.Invalid++
		} else if s.Add(k) {
			if sent, found := s.pending[k.Seq]; found {
				delete(s.pending, k.Seq)
				<-slots
				s.lat = append(s.lat, float64(now.Sub(sent))/1e3)
			} else {
				s.Late++
			}
		}
		s.Unlock()
	}
}

var start, end, deadline time.Time

func (s *stream) send(i int, c net.Conn, slots chan struct{}) {
	b := make([]byte, *size)
	reply := make([]byte, *size+1)
	if *mode == "long" {
		defer func() {
			if c != nil {
				c.Close()
			}
		}()
	}
	tcp := *mode == "long" || *mode == "new"
	for seq := 0; ; seq++ {
		due := start.Add(time.Duration(seq*(*flows)+i) * time.Second / time.Duration(*rate))
		if !due.Before(end) {
			return
		}
		if wait := time.Until(due); wait > 0 {
			time.Sleep(wait)
		}
		if !time.Now().Before(end) {
			return
		}
		wire.Encode(b, *id, wire.Key{Flow: uint32(i), Seq: uint32(seq)}, *mode == "sink")
		if tcp {
			now := time.Now()
			if c == nil {
				var err error
				c, err = net.DialTimeout("tcp4", *dst, *drain)
				if err != nil {
					s.SendErrors++
					continue
				}
			}
			_ = c.SetDeadline(minTime(now.Add(*drain), deadline))
			_, err := c.Write(b)
			if err != nil {
				s.SendErrors++
			} else {
				s.Sent++
				_, err = io.ReadFull(c, reply)
				if err != nil {
					s.Timeout++
				} else if reply[0] != 'A' || !bytes.Equal(reply[1:], b) {
					s.Invalid++
				} else {
					s.Received++
					s.lat = append(s.lat, float64(time.Since(now))/1e3)
				}
			}
			if *mode == "new" || err != nil {
				c.Close()
				c = nil
			}
			continue
		}
		if *mode == "udp" {
			select {
			case slots <- struct{}{}:
			case <-stop:
				return
			}
			if !time.Now().Before(end) {
				<-slots
				return
			}
			s.Lock()
			s.pending[uint32(seq)] = time.Now()
			s.Unlock()
		}
		_, err := c.Write(b)
		s.Lock()
		if err == nil {
			s.Sent++
		} else {
			s.SendErrors++
			if _, found := s.pending[uint32(seq)]; found {
				delete(s.pending, uint32(seq))
				<-slots
			}
		}
		s.Unlock()
	}
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

var stop = make(chan struct{})

func summary(ss []*stream, seconds float64) result {
	var r result
	var lat []float64
	for _, s := range ss {
		r.Sent += s.Sent
		r.SendErrors += s.SendErrors
		r.Received += s.Received
		r.Reordered += s.Reordered
		r.Duplicate += s.Duplicate
		r.Invalid += s.Invalid
		r.Late += s.Late
		r.Timeout += s.Timeout + len(s.pending)
		lat = append(lat, s.lat...)
	}
	slices.Sort(lat)
	if n := len(lat); n > 0 {
		r.P50us = lat[n/2]
		r.P95us = lat[n*95/100]
		r.P99us = lat[n*99/100]
	}
	r.TxPPS = float64(r.Sent) / seconds
	r.Lost = r.Sent - r.Received
	r.RxPPS = float64(r.Received) / seconds
	r.Mbps = r.RxPPS * float64(*size) * 8 / 1e6
	return r
}
func main() {
	flag.Parse()
	lab := os.Getenv("LAB")
	self, _ := os.Readlink("/proc/self/ns/net")
	host, _ := os.Readlink("/proc/1/ns/net")
	pid, err := os.ReadFile(filepath.Join(lab, "pid"))
	ns, _ := os.Readlink("/proc/" + strings.TrimSpace(string(pid)) + "/ns/net")
	if err != nil || !strings.HasPrefix(lab, "/tmp/g9.") || self == "" || host == "" || self == host || self != ns {
		log.Fatal("private g9 namespace required")
	}
	a := netip.MustParseAddrPort(*dst)
	if !a.Addr().Is4() || !(a.Addr().IsLoopback() || netip.MustParsePrefix("10.244.0.0/16").Contains(a.Addr()) || netip.MustParsePrefix("10.96.0.0/12").Contains(a.Addr()) || a.Addr().String() == "198.19.0.20") {
		log.Fatal("invalid destination")
	}
	if *size < 25 || *size > 1400 || *rate < 1 || *rate > 1000000 || *window < 1 || *flows < 1 || *flows > 10000 || *duration <= 0 || *drain <= 0 || *id == 0 || !slices.Contains([]string{"udp", "sink", "long", "new"}, *mode) || ((*mode == "long" || *mode == "new") && *size != 64) {
		log.Fatal("invalid parameters")
	}
	conns := make([]net.Conn, *flows)
	ss := make([]*stream, *flows)
	for i := range ss {
		ss[i] = &stream{pending: map[uint32]time.Time{}}
		if *mode != "new" {
			proto := "udp4"
			if *mode == "long" {
				proto = "tcp4"
			}
			conns[i], err = net.DialTimeout(proto, *dst, time.Second)
			if err != nil {
				log.Fatal(err)
			}
			defer conns[i].Close()
		}
	}
	slots := make(chan struct{}, *window)
	start = time.Now().Add(50 * time.Millisecond)
	end = start.Add(*duration)
	deadline = end.Add(*drain)
	time.AfterFunc(time.Until(end), func() { close(stop) })
	var wg sync.WaitGroup
	for i, s := range ss {
		c := conns[i]
		if c != nil {
			_ = c.SetDeadline(deadline)
		}
		if *mode == "udp" {
			wg.Go(func() { s.read(c, uint32(i), slots) })
		}
		wg.Go(func() { s.send(i, c, slots) })
	}
	if *mode == "udp" {
		wg.Go(func() {
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-stop:
					return
				case now := <-tick.C:
					for _, s := range ss {
						s.Lock()
						for seq, sent := range s.pending {
							if now.Sub(sent) >= *drain {
								delete(s.pending, seq)
								<-slots
								s.Timeout++
							}
						}
						s.Unlock()
					}
				}
			}
		})
	}
	wg.Wait()
	time.Sleep(time.Until(deadline))
	r := summary(ss, duration.Seconds())
	if *mode == "sink" {
		r.Lost = 0
	}
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		log.Fatal(err)
	}
	r.CPU = float64(usage.Stime.Nano()+usage.Utime.Nano()) / 1e9
	if err := json.NewEncoder(os.Stdout).Encode(r); err != nil {
		log.Fatal(err)
	}
}
