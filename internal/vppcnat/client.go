package vppcnat

import (
	"context"
	"fmt"
	"go.fd.io/govpp/binapi/memclnt"
	"io"
	"net/netip"
	"os"
	"slices"

	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/dataplane"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
	"go.fd.io/govpp"
	"go.fd.io/govpp/binapi/cnat"
	"go.fd.io/govpp/binapi/interface_types"
	"go.fd.io/govpp/binapi/ip_types"
	"go.fd.io/govpp/core"
)

type Client struct {
	path   string
	socket os.FileInfo
	conn   *core.Connection
	api    cnat.RPCService
}

func Connect(socket string) (*Client, error) {
	info, err := os.Stat(socket)
	if err != nil {
		return nil, fmt.Errorf("stat API socket: %w", err)
	}
	conn, err := govpp.Connect(socket)
	if err != nil {
		return nil, fmt.Errorf("连接 VPP Binary API %s: %w", socket, err)
	}
	channel, err := conn.NewAPIChannel()
	if err != nil {
		conn.Disconnect()
		return nil, fmt.Errorf("创建 GoVPP channel: %w", err)
	}
	err = channel.CheckCompatiblity(
		&memclnt.ControlPing{}, &memclnt.ControlPingReply{},
		&cnat.CnatTranslationDump{}, &cnat.CnatTranslationDetails{},
		&cnat.CnatTranslationUpdate{}, &cnat.CnatTranslationUpdateReply{},
		&cnat.CnatTranslationDel{}, &cnat.CnatTranslationDelReply{},
	)
	channel.Close()
	if err != nil {
		conn.Disconnect()
		return nil, fmt.Errorf("CNAT Binary API schema 不兼容: %w", err)
	}
	return &Client{path: socket, socket: info, conn: conn, api: cnat.NewServiceClient(conn)}, nil
}

func (c *Client) Close() { c.conn.Disconnect() }

func protocolFromAPI(proto ip_types.IPProto) (service.Protocol, bool) {
	switch proto {
	case ip_types.IP_API_PROTO_TCP:
		return service.TCP, true
	case ip_types.IP_API_PROTO_UDP:
		return service.UDP, true
	default:
		return "", false
	}
}

func protocolToAPI(proto service.Protocol) (ip_types.IPProto, error) {
	switch proto {
	case service.TCP:
		return ip_types.IP_API_PROTO_TCP, nil
	case service.UDP:
		return ip_types.IP_API_PROTO_UDP, nil
	default:
		return 0, fmt.Errorf("不支持 CNAT 协议 %q", proto)
	}
}

func (c *Client) dump(ctx context.Context) ([]cnat.CnatTranslation, error) {
	stream, err := c.api.CnatTranslationDump(ctx, &cnat.CnatTranslationDump{})
	if err != nil {
		return nil, fmt.Errorf("CnatTranslationDump: %w", err)
	}
	defer stream.Close()
	var result []cnat.CnatTranslation
	for {
		item, err := stream.Recv()
		if err == io.EOF {
			return result, nil
		}
		if err != nil {
			return nil, fmt.Errorf("CnatTranslationDump 读取: %w", err)
		}
		result = append(result, item.Translation)
	}
}

func (c *Client) List(ctx context.Context) ([]service.Translation, error) {
	raw, err := c.dump(ctx)
	if err != nil {
		return nil, err
	}
	var result []service.Translation
	for _, item := range raw {
		vip, err := netip.ParseAddr(item.Vip.Addr.String())
		if err != nil || !service.IsManagedVIP(vip) {
			continue
		}
		proto, ok := protocolFromAPI(item.IPProto)
		if !ok {
			return nil, fmt.Errorf("受管 VIP %s 的 VPP 协议不支持: %s", vip, item.IPProto)
		}
		entry := service.Translation{Key: service.TranslationKey{VIP: vip, Protocol: proto, Port: item.Vip.Port}}
		for _, path := range item.Paths {
			addr, err := netip.ParseAddr(path.DstEp.Addr.String())
			if err != nil {
				return nil, fmt.Errorf("VIP %s 的 backend 地址无效: %w", vip, err)
			}
			entry.Backends = append(entry.Backends, service.Backend{Address: addr, Port: path.DstEp.Port})
		}
		slices.SortFunc(entry.Backends, func(a, b service.Backend) int {
			if c := a.Address.Compare(b.Address); c != 0 {
				return c
			}
			return int(a.Port) - int(b.Port)
		})
		result = append(result, entry)
	}
	return result, nil
}

func endpoint(ip netip.Addr, port uint16) (cnat.CnatEndpoint, error) {
	address, err := ip_types.ParseAddress(ip.String())
	if err != nil || address.Af != ip_types.ADDRESS_IP4 {
		return cnat.CnatEndpoint{}, fmt.Errorf("无效 IPv4 endpoint %s:%d: %v", ip, port, err)
	}
	return cnat.CnatEndpoint{Addr: address, Port: port, SwIfIndex: interface_types.InterfaceIndex(^uint32(0))}, nil
}

func (c *Client) Upsert(ctx context.Context, item service.Translation) error {
	_, err := c.UpsertID(ctx, item)
	return err
}

func (c *Client) UpsertID(ctx context.Context, item service.Translation) (uint32, error) {
	if err := item.Key.Validate(); err != nil {
		return 0, err
	}
	proto, err := protocolToAPI(item.Key.Protocol)
	if err != nil {
		return 0, err
	}
	vip, err := endpoint(item.Key.VIP, item.Key.Port)
	if err != nil {
		return 0, err
	}
	source, err := endpoint(netip.IPv4Unspecified(), 0)
	if err != nil {
		return 0, err
	}
	paths := make([]cnat.CnatEndpointTuple, 0, len(item.Backends))
	for _, backend := range item.Backends {
		destination, err := endpoint(backend.Address, backend.Port)
		if err != nil {
			return 0, err
		}
		paths = append(paths, cnat.CnatEndpointTuple{DstEp: destination, SrcEp: source})
	}
	if len(paths) == 0 {
		return 0, fmt.Errorf("VIP %s/%s:%d 不能写入零 backend translation", item.Key.VIP, item.Key.Protocol, item.Key.Port)
	}
	reply, err := c.api.CnatTranslationUpdate(ctx, &cnat.CnatTranslationUpdate{Translation: cnat.CnatTranslation{
		Vip: vip, IPProto: proto, IsRealIP: 0, LbType: cnat.CNAT_LB_TYPE_MAGLEV, Paths: paths,
	}})
	if err != nil {
		return 0, fmt.Errorf("CnatTranslationUpdate %s/%s:%d: %w", item.Key.VIP, item.Key.Protocol, item.Key.Port, err)
	}
	return reply.ID, nil
}

func (c *Client) Delete(ctx context.Context, key service.TranslationKey) error {
	if err := key.Validate(); err != nil {
		return err
	}
	proto, err := protocolToAPI(key.Protocol)
	if err != nil {
		return err
	}
	translations, err := c.dump(ctx)
	if err != nil {
		return err
	}
	for _, item := range translations {
		if item.Vip.Addr.String() == key.VIP.String() && item.Vip.Port == key.Port && item.IPProto == proto {
			if _, err := c.api.CnatTranslationDel(ctx, &cnat.CnatTranslationDel{ID: item.ID}); err != nil {
				return fmt.Errorf("CnatTranslationDel %s/%s:%d id=%d: %w", key.VIP, key.Protocol, key.Port, item.ID, err)
			}
			return nil
		}
	}
	return nil
}

// DumpEntries returns the ID together with normalized translation state.
// The manager uses it only within a single exclusive, non-reconnecting session.
func (c *Client) DumpEntries(ctx context.Context) ([]dataplane.Entry, error) {
	raw, err := c.dump(ctx)
	if err != nil {
		return nil, err
	}
	var result []dataplane.Entry
	for _, item := range raw {
		vip, err := netip.ParseAddr(item.Vip.Addr.String())
		if err != nil || !service.IsManagedVIP(vip) {
			continue
		}
		proto, ok := protocolFromAPI(item.IPProto)
		entry := dataplane.Entry{ID: item.ID, Translation: service.Translation{Key: service.TranslationKey{VIP: vip, Protocol: proto, Port: item.Vip.Port}}}
		const static = interface_types.InterfaceIndex(^uint32(0))
		// v24.10 cnat_translation_send_details 原样返回 ct_flags，bit 0 为 CNAT_TRK_ACTIVE。
		const active = 1
		entry.Unsupported = !ok || item.Vip.SwIfIndex != static || item.IsRealIP != 0
		entry.Recreate = item.LbType != cnat.CNAT_LB_TYPE_MAGLEV
		for _, path := range item.Paths {
			addr, err := netip.ParseAddr(path.DstEp.Addr.String())
			if err != nil || !addr.Is4() || path.DstEp.SwIfIndex != static || path.SrcEp.SwIfIndex != static ||
				path.SrcEp.Addr.String() != "0.0.0.0" || path.SrcEp.Port != 0 || path.Flags != active {
				entry.Unsupported = true
			}
			entry.Backends = append(entry.Backends, service.Backend{Address: addr, Port: path.DstEp.Port})
		}
		slices.SortFunc(entry.Backends, func(a, b service.Backend) int {
			if c := a.Address.Compare(b.Address); c != 0 {
				return c
			}
			return int(a.Port) - int(b.Port)
		})
		result = append(result, entry)
	}
	return result, nil
}

func (c *Client) DeleteID(ctx context.Context, id uint32) error {
	_, err := c.api.CnatTranslationDel(ctx, &cnat.CnatTranslationDel{ID: id})
	return err
}

// 不使用自动重连，避免绕过 Manager 的 epoch 和 ID 索引失效。
func (c *Client) Ping(ctx context.Context) error {
	current, err := os.Stat(c.path)
	if err != nil {
		return fmt.Errorf("stat API socket: %w", err)
	}
	if !os.SameFile(c.socket, current) {
		return fmt.Errorf("API socket replaced")
	}
	_, err = memclnt.NewServiceClient(c.conn).ControlPing(ctx, &memclnt.ControlPing{})
	return err
}
