package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"golang.org/x/net/ipv4"
)

const (
	deviceHomeManager = "homemanager"
	deviceInverter    = "inverter"
)

// reading is one set of values of one device. Values are float64 or string.
type reading struct {
	device string // deviceHomeManager or deviceInverter
	id     string // serial of the meter or configured inverter name
	serial uint32 // 0 if unknown
	time   time.Time
	// measurement overrides the default VictoriaMetrics measurement
	measurement string
	values      map[string]any
}

// meterCollector receives meter datagrams in the background and keeps the
// latest reading of each meter until it is taken.
type meterCollector struct {
	conn    net.PacketConn
	serials []uint32

	mu     sync.Mutex
	latest map[uint32]reading

	first     chan struct{} // closed on the first accepted reading
	firstOnce sync.Once
	done      chan struct{} // closed when receiving stopped
}

// listenHomeManager joins the Speedwire multicast group, on the configured
// interface or else on all active ones.
func listenHomeManager(config *homeManagerConfig) (net.PacketConn, error) {
	group := net.ParseIP(config.Group)
	if group == nil || !group.IsMulticast() || group.To4() == nil {
		return nil, fmt.Errorf("homemanager.group %q is not an IPv4 multicast address", config.Group)
	}
	iface, err := findInterface(config.Interface)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenMulticastUDP("udp4", iface, &net.UDPAddr{IP: group, Port: config.Port})
	if err != nil {
		return nil, fmt.Errorf("join multicast group %s:%d: %w", config.Group, config.Port, err)
	}
	if iface == nil {
		joinAllInterfaces(conn, group)
	}
	return conn, nil
}

// joinAllInterfaces adds the group membership on every active interface. The
// system default is only one of them and may be on a network without the meter,
// e.g. a second LAN, a VPN or a virtual adapter.
func joinAllInterfaces(conn net.PacketConn, group net.IP) {
	interfaces, err := net.Interfaces()
	if err != nil {
		log.Warnf("homemanager: list network interfaces: %s", err)
		return
	}
	packetConn := ipv4.NewPacketConn(conn)
	const wanted = net.FlagUp | net.FlagMulticast
	for _, iface := range interfaces {
		if iface.Flags&wanted != wanted || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		// fails for the default interface, which is joined already
		if err := packetConn.JoinGroup(&iface, &net.UDPAddr{IP: group}); err != nil {
			log.Debugf("homemanager: join on %s: %s", iface.Name, err)
			continue
		}
		log.Debugf("homemanager: joined on %s", iface.Name)
	}
}

// findInterface resolves an interface name or local IP address. An empty value
// selects the system default.
func findInterface(nameOrIP string) (*net.Interface, error) {
	if nameOrIP == "" {
		return nil, nil
	}
	if iface, err := net.InterfaceByName(nameOrIP); err == nil {
		return iface, nil
	}
	wanted := net.ParseIP(nameOrIP)
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}
	for _, iface := range interfaces {
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			if ipNet, ok := address.(*net.IPNet); ok && ipNet.IP.Equal(wanted) {
				return &iface, nil
			}
		}
	}
	return nil, fmt.Errorf("homemanager.interface %q not found", nameOrIP)
}

func newMeterCollector(conn net.PacketConn, serials []uint32) *meterCollector {
	collector := &meterCollector{
		conn:    conn,
		serials: serials,
		latest:  map[uint32]reading{},
		first:   make(chan struct{}),
		done:    make(chan struct{}),
	}
	go collector.receive()
	return collector
}

func (m *meterCollector) receive() {
	defer close(m.done)
	buffer := make([]byte, 65535)
	for {
		n, source, err := m.conn.ReadFrom(buffer)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			log.Errorf("homemanager: receive: %s", err)
			time.Sleep(time.Second)
			continue
		}
		m.handle(buffer[:n], source)
	}
}

func (m *meterCollector) handle(datagram []byte, source net.Addr) {
	serial, values, err := decodeSpeedwire(datagram)
	if err != nil {
		log.Tracef("homemanager: ignoring datagram from %s: %s", source, err)
		return
	}
	if len(m.serials) > 0 && !slices.Contains(m.serials, serial) {
		log.Tracef("homemanager: ignoring serial %d", serial)
		return
	}
	m.mu.Lock()
	m.latest[serial] = reading{
		device: deviceHomeManager,
		id:     strconv.FormatUint(uint64(serial), 10),
		serial: serial,
		time:   time.Now(),
		values: values,
	}
	m.mu.Unlock()
	m.firstOnce.Do(func() { close(m.first) })
}

// wait blocks until a first reading arrived, the timeout passed or ctx is done.
func (m *meterCollector) wait(ctx context.Context, timeout time.Duration) {
	select {
	case <-m.first:
	case <-time.After(timeout):
	case <-ctx.Done():
	}
}

// take returns the readings received since the last call.
func (m *meterCollector) take() []reading {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]reading, 0, len(m.latest))
	for _, r := range m.latest {
		result = append(result, r)
	}
	clear(m.latest)
	sort.Slice(result, func(i, j int) bool { return result[i].serial < result[j].serial })
	return result
}

func (m *meterCollector) close() {
	if err := m.conn.Close(); err != nil {
		log.Warnf("homemanager: close: %s", err)
	}
	<-m.done
}
