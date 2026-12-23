package main

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/oublie6/vpp-cloud-native-service-gateway/scripts/goal009/wire"
)

// 只保留显式登记的当前批次。采用独立管理端口读取单向 UDP 计数。
var receiver struct {
	sync.Mutex
	id    uint64
	stats wire.Stats
}

func serveStats() {
	srv := &http.Server{Addr: ":8081", ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseUint(r.URL.Query().Get("id"), 10, 64)
		if err != nil || id == 0 {
			http.Error(w, "invalid run", 400)
			return
		}
		receiver.Lock()
		defer receiver.Unlock()
		if r.Method == "POST" {
			receiver.id = id
			receiver.stats = wire.Stats{}
		}
		if id != receiver.id {
			http.Error(w, "wrong run", 409)
			return
		}
		_ = json.NewEncoder(w).Encode(receiver.stats)
	})}
	log.Fatal(srv.ListenAndServe())
}
func receive(b []byte) bool {
	id, k, sink, ok := wire.Decode(b)
	if !ok {
		return false
	}
	receiver.Lock()
	defer receiver.Unlock()
	if receiver.id == id {
		receiver.stats.Add(k)
	}
	return sink
}
