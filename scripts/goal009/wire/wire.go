// Package wire 定义实验报文及按 run、流、序号去重的接收统计。
package wire

import (
	"encoding/binary"
	"hash/crc32"
)

var order = binary.BigEndian

type Key struct{ Flow, Seq uint32 }

func Encode(b []byte, run uint64, k Key, sink bool) {
	copy(b, "G9R2")
	order.PutUint64(b[4:], run)
	order.PutUint32(b[12:], k.Flow)
	order.PutUint32(b[16:], k.Seq)
	b[20] = 0
	if sink {
		b[20] = 1
	}
	order.PutUint32(b[len(b)-4:], crc32.ChecksumIEEE(b[:len(b)-4]))
}
func Decode(b []byte) (uint64, Key, bool, bool) {
	if len(b) < 25 || string(b[:4]) != "G9R2" || order.Uint32(b[len(b)-4:]) != crc32.ChecksumIEEE(b[:len(b)-4]) {
		return 0, Key{}, false, false
	}
	return order.Uint64(b[4:]), Key{order.Uint32(b[12:]), order.Uint32(b[16:])}, b[20] == 1, true
}

type Stats struct {
	Received, Duplicate, Reordered, Invalid, SendErrors int
	seen                                                map[Key]bool
	high                                                map[uint32]uint32
}

func (s *Stats) Add(k Key) bool {
	if s.seen == nil {
		s.seen = map[Key]bool{}
		s.high = map[uint32]uint32{}
	}
	if s.seen[k] {
		s.Duplicate++
		return false
	}
	s.seen[k] = true
	s.Received++
	if k.Seq < s.high[k.Flow] {
		s.Reordered++
	} else {
		s.high[k.Flow] = k.Seq
	}
	return true
}
