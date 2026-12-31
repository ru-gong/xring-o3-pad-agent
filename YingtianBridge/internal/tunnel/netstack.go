package tunnel

// A minimal TCP-only, single-host TUN over gVisor. We read directly from
// channel.Endpoint instead of sending from a WriteNotify callback into a second
// unbuffered channel. Outstanding TCP acknowledgements can race a callback's
// channel close. Here Endpoint.Close serializes with its queue's own writers,
// and Stack.Destroy waits for protocol goroutines to finish.
import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

type privateNetwork struct {
	ip     *stack.Stack
	ep     *channel.Endpoint
	proto  tcpip.NetworkProtocolNumber
	events chan tun.Event
	mu     sync.RWMutex
	closed bool
}

func newNetwork(local, client netip.Addr, mtu int) (*privateNetwork, error) {
	factory, proto := ipv4.NewProtocol, ipv4.ProtocolNumber
	if local.Is6() {
		factory, proto = ipv6.NewProtocol, ipv6.ProtocolNumber
	}
	n := &privateNetwork{
		ip:     stack.New(stack.Options{NetworkProtocols: []stack.NetworkProtocolFactory{factory}, TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol}, HandleLocal: true}),
		ep:     channel.New(256, uint32(mtu), ""),
		proto:  proto,
		events: make(chan tun.Event),
	}
	localIP := tcpip.ProtocolAddress{Protocol: proto, AddressWithPrefix: tcpip.AddrFromSlice(local.AsSlice()).WithPrefix()}
	if n.ip.CreateNIC(1, n.ep) != nil || n.ip.AddProtocolAddress(1, localIP, stack.AddressProperties{}) != nil {
		n.Close()
		return nil, errors.New("failed to configure application TCP stack")
	}
	// No default route, and no DNS, ICMP, UDP or forwarding service.
	n.ip.AddRoute(tcpip.Route{NIC: 1, Destination: tcpip.AddrFromSlice(client.AsSlice()).WithPrefix().Subnet()})
	return n, nil
}

func (n *privateNetwork) Name() (string, error)    { return "yingtian-memory", nil }
func (n *privateNetwork) File() *os.File           { return nil }
func (n *privateNetwork) Events() <-chan tun.Event { return n.events }
func (n *privateNetwork) MTU() (int, error)        { return int(n.ep.MTU()), nil }
func (n *privateNetwork) BatchSize() int           { return 1 }

func (n *privateNetwork) Read(buf [][]byte, sizes []int, offset int) (int, error) {
	pkt := n.ep.ReadContext(context.Background())
	if pkt == nil {
		return 0, os.ErrClosed
	}
	defer pkt.DecRef()
	dest := buf[0][offset:]
	total := 0
	for _, piece := range pkt.AsSlices() {
		if len(piece) > len(dest)-total {
			return 0, io.ErrShortBuffer
		}
		total += copy(dest[total:], piece)
	}
	sizes[0] = total
	return 1, nil
}

func (n *privateNetwork) Write(buf [][]byte, offset int) (int, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.closed {
		return 0, os.ErrClosed
	}
	for _, b := range buf {
		b = b[offset:]
		if len(b) == 0 || (n.proto == ipv4.ProtocolNumber && b[0]>>4 != 4) || (n.proto == ipv6.ProtocolNumber && b[0]>>4 != 6) {
			continue
		}
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(b)})
		n.ep.InjectInbound(n.proto, pkt)
		pkt.DecRef()
	}
	return len(buf), nil
}

func (n *privateNetwork) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.closed {
		n.closed = true
		close(n.events)
		n.ep.Close()
		n.ip.Destroy()
	}
	return nil
}

func fullAddress(a netip.AddrPort) tcpip.FullAddress {
	return tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFromSlice(a.Addr().AsSlice()), Port: a.Port()}
}

func (n *privateNetwork) listen(a netip.AddrPort) (net.Listener, error) {
	return gonet.ListenTCP(n.ip, fullAddress(a), n.proto)
}
