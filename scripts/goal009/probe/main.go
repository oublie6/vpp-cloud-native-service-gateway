// 仅在 goal009 临时目录读取实际 CNAT。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/vppcnat"
	"go.fd.io/govpp"
	"go.fd.io/govpp/binapi/feature"
	interfaces "go.fd.io/govpp/binapi/interface"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	dir := os.Getenv("LAB")
	if !strings.HasPrefix(dir, "/tmp/g9.") || filepath.Dir(dir) != "/tmp" {
		log.Fatal("lab required")
	}
	if len(os.Args) == 2 && os.Args[1] == "feature" {
		if err := featureOn(dir + "/device/api.sock"); err != nil {
			log.Fatal(err)
		}
		return
	}
	c, err := vppcnat.Connect(dir + "/device/api.sock")
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entries, err := c.DumpEntries(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if err = json.NewEncoder(os.Stdout).Encode(entries); err != nil {
		log.Fatal(err)
	}
}

func featureOn(apiSocket string) error {
	conn, err := govpp.Connect(apiSocket)
	if err != nil {
		return fmt.Errorf("连接 VPP Binary API: %w", err)
	}
	defer conn.Disconnect()
	ch, err := conn.NewAPIChannel()
	if err != nil {
		return fmt.Errorf("创建 API channel: %w", err)
	}
	err = ch.CheckCompatiblity(&feature.FeatureEnableDisable{}, &feature.FeatureEnableDisableReply{}, &interfaces.SwInterfaceDump{}, &interfaces.SwInterfaceDetails{})
	ch.Close()
	if err != nil {
		return fmt.Errorf("VPP 24.10 feature/interface API 不兼容: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	stream, err := interfaces.NewServiceClient(conn).SwInterfaceDump(ctx, &interfaces.SwInterfaceDump{})
	if err != nil {
		return fmt.Errorf("查询 VPP interface: %w", err)
	}
	defer stream.Close()
	for {
		detail, err := stream.Recv()
		if err == io.EOF {
			return fmt.Errorf("找不到 Goal009 interface tap102")
		}
		if err != nil {
			return fmt.Errorf("读取 VPP interface dump: %w", err)
		}
		if detail.InterfaceName != "tap102" {
			continue
		}
		reply, err := feature.NewServiceClient(conn).FeatureEnableDisable(ctx, &feature.FeatureEnableDisable{
			SwIfIndex:   detail.SwIfIndex,
			Enable:      true,
			ArcName:     "ip4-unicast",
			FeatureName: "cnat-input-ip4",
		})
		if err != nil {
			return fmt.Errorf("修改 tap102 CNAT input feature: %w", err)
		}
		if reply.Retval != 0 {
			return fmt.Errorf("修改 tap102 CNAT input feature retval=%d", reply.Retval)
		}
		fmt.Printf("tap102 cnat-input-ip4 enabled=%t sw_if_index=%d retval=%d\n", true, detail.SwIfIndex, reply.Retval)
		return nil
	}
}
