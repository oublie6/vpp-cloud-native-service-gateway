// 实验后端在回显中附加节点标识，便于识别被选中的 Pod。
package main

import (
	"io"
	"log"
	"net"
	"os"
	"time"
)

func main() {
	name := []byte(os.Getenv("NODE"))
	if len(name) != 1 {
		log.Fatal("NODE must be one byte")
	}
	udp, err := net.ListenPacket("udp4", ":8080")
	if err != nil {
		log.Fatal(err)
	}
	tcp, err := net.Listen("tcp4", ":8080")
	if err != nil {
		log.Fatal(err)
	}
	log.Print("backend ", string(name), " ready")
	go func() {
		b := make([]byte, 2049)
		b[0] = name[0]
		for i := 0; ; i++ {
			n, addr, err := udp.ReadFrom(b[1:])
			if err != nil {
				log.Fatal(err)
			}
			if i < 3 {
				log.Printf("udp from %s bytes=%d", addr, n)
			}
			if _, err := udp.WriteTo(b[:n+1], addr); err != nil {
				log.Print(err)
			}
		}
	}()
	for i := 0; ; i++ {
		c, err := tcp.Accept()
		if err != nil {
			log.Fatal(err)
		}
		if i < 3 {
			log.Printf("tcp from %s", c.RemoteAddr())
		}
		go func() {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(3 * time.Minute))
			b := make([]byte, 65)
			b[0] = name[0]
			for {
				if _, err := io.ReadFull(c, b[1:]); err != nil {
					return
				}
				if _, err := c.Write(b); err != nil {
					return
				}
			}
		}()
	}
}
