package cmd

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const testSerial = 1900123456

func obisRecord(index uint16, kind byte, value uint64) []byte {
	record := binary.BigEndian.AppendUint16(nil, index)
	record = append(record, kind, 0)
	if kind == obisCounter {
		return binary.BigEndian.AppendUint64(record, value)
	}
	return binary.BigEndian.AppendUint32(record, uint32(value))
}

// testDatagram builds a meter datagram like the Home Manager sends it.
func testDatagram(protocol uint16, serial uint32, records ...[]byte) []byte {
	payload := binary.BigEndian.AppendUint16(nil, protocol)
	payload = binary.BigEndian.AppendUint16(payload, 372)
	payload = binary.BigEndian.AppendUint32(payload, serial)
	payload = binary.BigEndian.AppendUint32(payload, 12345)
	for _, record := range records {
		payload = append(payload, record...)
	}
	data := []byte("SMA\x00\x00\x04\x02\xa0\x00\x00\x00\x01")
	data = binary.BigEndian.AppendUint16(data, uint16(len(payload)))
	data = append(data, 0x00, 0x10)
	data = append(data, payload...)
	return append(data, 0, 0, 0, 0) // end tag
}

func sampleDatagram() []byte {
	return testDatagram(protocolEnergyMeter, testSerial,
		obisRecord(1, obisActual, 12345),
		obisRecord(1, obisCounter, 7200000),
		obisRecord(14, obisActual, 49980),
		obisRecord(22, obisActual, 50),
		obisRecord(23, obisActual, 70),
		obisRecord(72, obisActual, 231500),
		obisRecord(obisVersion, 0, 0x02030452),
	)
}

func TestDecodeSpeedwire(t *testing.T) {
	serial, values, err := decodeSpeedwire(sampleDatagram())
	if err != nil {
		t.Fatal(err)
	}
	if serial != testSerial {
		t.Errorf("serial = %d", serial)
	}
	want := map[string]any{
		"pconsume": 1234.5, "pconsumecounter": 2.0, "frequency": 49.98,
		"p1supply": 5.0, "q1consume": 7.0, "u3": 231.5, "speedwire_version": "2.3.4.R",
	}
	for key, value := range want {
		if values[key] != value {
			t.Errorf("%s = %v, want %v", key, values[key], value)
		}
	}
}

func TestDecodeSpeedwireRejects(t *testing.T) {
	valid := sampleDatagram()
	tests := map[string][]byte{
		"empty":     nil,
		"not SMA":   append([]byte("XXX"), valid[3:]...),
		"protocol":  testDatagram(0x6065, 1, obisRecord(1, obisActual, 1)),
		"truncated": valid[:40],
		"short rec": testDatagram(protocolEnergyMeter, 1, []byte{0, 1, obisCounter, 0, 0, 0, 0, 1}),
		"no values": testDatagram(protocolEnergyMeter, 1),
	}
	for name, data := range tests {
		if _, _, err := decodeSpeedwire(data); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestRegisterDecode(t *testing.T) {
	u32 := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	negative := int32(-1500)
	if v, ok := (register{kind: typeS32, scale: 1}).decode(u32(uint32(negative))); !ok || v != -150.0 {
		t.Errorf("S32 = %v %v", v, ok)
	}
	unavailable := map[registerType][]byte{
		typeS32:    u32(0x80000000),
		typeU32:    u32(math.MaxUint32),
		typeEnum:   u32(enumNaN),
		typeU64:    binary.BigEndian.AppendUint64(nil, math.MaxUint64),
		typeString: make([]byte, 32),
	}
	for kind, data := range unavailable {
		if v, ok := (register{kind: kind}).decode(data); ok {
			t.Errorf("type %d: NaN decoded as %v", kind, v)
		}
	}
}

// startModbusServer serves the given registers; others get exception 2.
func startModbusServer(t *testing.T, registers map[uint16][]byte) inverterConfig {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveModbus(conn, registers)
		}
	}()
	config := inverterConfig{Name: "roof", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port}
	if err := config.complete(); err != nil {
		t.Fatal(err)
	}
	return config
}

func serveModbus(conn net.Conn, registers map[uint16][]byte) {
	defer func() { _ = conn.Close() }()
	request := make([]byte, 12)
	for {
		if _, err := io.ReadFull(conn, request); err != nil {
			return
		}
		data, ok := registers[binary.BigEndian.Uint16(request[8:])]
		pdu := []byte{modbusReadHolding | 0x80, exceptionIllegalAddress}
		if ok {
			pdu = append([]byte{modbusReadHolding, byte(len(data))}, data...)
		}
		response := append([]byte{request[0], request[1], 0, 0, 0, byte(len(pdu) + 1), request[6]}, pdu...)
		if _, err := conn.Write(response); err != nil {
			return
		}
	}
}

func testRegisters() map[uint16][]byte {
	u32 := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	name := make([]byte, 32)
	copy(name, "SN: 42")
	return map[uint16][]byte{
		registerSerial:      u32(3001234567),
		registerDeviceClass: u32(8001),
		40631:               name,
		30201:               u32(307),
		30775:               u32(4200),
		30779:               u32(0x80000000),
		30513:               binary.BigEndian.AppendUint64(nil, 12345678),
		30771:               u32(41050),
		30845:               u32(80), // battery only
	}
}

func TestReadInverter(t *testing.T) {
	result, err := readInverter(context.Background(), startModbusServer(t, testRegisters()))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"device_name": "SN: 42", "status": 307.0, "status_text": "OK",
		"ac_power": 4200.0, "total_yield": 12345.678, "dc1_voltage": 410.5,
	}
	if result.serial != 3001234567 || len(result.values) != len(want) {
		t.Errorf("serial %d values %v", result.serial, result.values)
	}
	for key, value := range want {
		if result.values[key] != value {
			t.Errorf("%s = %v, want %v", key, result.values[key], value)
		}
	}
}

func TestReadBatteryInverter(t *testing.T) {
	registers := testRegisters()
	registers[registerDeviceClass] = binary.BigEndian.AppendUint32(nil, classBatteryInv)
	result, err := readInverter(context.Background(), startModbusServer(t, registers))
	if err != nil {
		t.Fatal(err)
	}
	if result.values["battery_charge"] != 80.0 || result.values["dc1_voltage"] != nil {
		t.Errorf("values = %v", result.values)
	}
}

func TestReadInverterWithoutValues(t *testing.T) {
	if _, err := readInverter(context.Background(), startModbusServer(t, nil)); err == nil {
		t.Fatal("expected error")
	}
}

func testReading() reading {
	return reading{
		device: deviceInverter, id: "my roof", serial: 42, time: time.Unix(1000, 0),
		values: map[string]any{"ac_power": 4200.0, "total_yield": 12345.678, "status_text": "OK"},
	}
}

func TestOutputFormats(t *testing.T) {
	config := &victoriaMetricsCfg{Measurement: "SMA", Job: "j", Instance: "i"}
	line := influxLine(config, testReading())
	want := `SMA_inverter,job=j,instance=i,device=inverter,name=my\ roof,serial=42 ac_power=4200,total_yield=12345.678 1000`
	if line != want {
		t.Errorf("line = %s", line)
	}
	custom := testReading()
	custom.measurement = "roof power"
	if line := influxLine(config, custom); !strings.HasPrefix(line, `roof\ power,job=j,`) {
		t.Errorf("line = %s", line)
	}
	topic, payload, err := mqttMessage("SMA/", testReading())
	if err != nil {
		t.Fatal(err)
	}
	wantPayload := `{"ac_power":4200,"serial":42,"status_text":"OK","timestamp":1000,"total_yield":12345.678}`
	if topic != "SMA/inverter/my roof" || string(payload) != wantPayload {
		t.Errorf("%s %s", topic, payload)
	}
}

// startMQTTBroker is a minimal broker which records the raw published packets.
func startMQTTBroker(t *testing.T) (int, <-chan string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	received := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		buffer := make([]byte, 4096)
		if _, err := conn.Read(buffer); err != nil { // CONNECT
			return
		}
		if _, err := conn.Write([]byte{0x20, 2, 0, 0}); err != nil { // CONNACK
			return
		}
		data, _ := io.ReadAll(conn)
		received <- string(data)
	}()
	return listener.Addr().(*net.TCPAddr).Port, received
}

// startMeter returns a collector which already received two meters.
func startMeter(t *testing.T) *meterCollector {
	t.Helper()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	meters := newMeterCollector(conn, []uint32{testSerial})
	t.Cleanup(meters.close)
	sender, err := net.Dial("udp4", conn.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sender.Close() })
	other := testDatagram(protocolEnergyMeter, 7, obisRecord(1, obisActual, 1))
	for _, datagram := range [][]byte{other, sampleDatagram()} {
		if _, err := sender.Write(datagram); err != nil {
			t.Fatal(err)
		}
	}
	return meters
}

// TestRunnerOnce runs the whole chain: meter datagram and inverter to MQTT and VictoriaMetrics.
func TestRunnerOnce(t *testing.T) {
	var mu sync.Mutex
	var written string
	vm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		written = r.URL.String() + "\n" + string(body)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer vm.Close()
	port, published := startMQTTBroker(t)

	config := &appConfig{
		Refresh:         1,
		HomeManager:     &homeManagerConfig{Timeout: 5, Measurement: "grid"},
		Inverters:       []inverterConfig{startModbusServer(t, testRegisters())},
		MQTT:            &mqttConfig{Host: "127.0.0.1", Port: port, Topic: "SMA"},
		VictoriaMetrics: &victoriaMetricsCfg{URL: vm.URL, Measurement: "SMA", Timeout: 5},
	}
	if err := (&runner{config: config, meters: startMeter(t)}).loop(context.Background(), true); err != nil {
		t.Fatal(err)
	}

	select {
	case packets := <-published:
		for _, want := range []string{"SMA/inverter/roof", "SMA/homemanager/" + strconv.Itoa(testSerial), `"pconsume":1234.5`} {
			if !strings.Contains(packets, want) {
				t.Errorf("MQTT packets lack %s: %q", want, packets)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no MQTT data")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"/write?precision=s", "\nSMA_inverter,device=inverter", "device=inverter,name=roof", "\ngrid,", "pconsume=1234.5"} {
		if !strings.Contains(written, want) {
			t.Errorf("VictoriaMetrics request lacks %s: %s", want, written)
		}
	}
	if strings.Contains(written, "name=7,") {
		t.Errorf("filtered serial was published: %s", written)
	}
}

func TestLoopReportsMissingDevices(t *testing.T) {
	config := &appConfig{Refresh: 1, Inverters: []inverterConfig{{Name: "off", Host: "127.0.0.1", Port: 1, Unit: 3, Timeout: 1}}}
	if err := (&runner{config: config}).loop(context.Background(), true); err == nil {
		t.Fatal("expected error")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if err := (&runner{config: config}).loop(ctx, false); err != nil {
		t.Fatalf("loop must continue on device errors: %v", err)
	}
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "read_sma.yml")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadConfig(t *testing.T) {
	t.Setenv("READ_SMA_MQTT_MQTTPORT", "1999")
	config, err := loadConfig(writeConfig(t, "Refresh: 5\nhomemanager: {}\nmqtt:\n  mqtthost: broker\nvictoriametrics: null\ninverters:\n  - host: inv\n"))
	if err != nil {
		t.Fatal(err)
	}
	if config.Refresh != 5 || config.HomeManager == nil || config.HomeManager.Port != 9522 || config.VictoriaMetrics != nil {
		t.Errorf("config = %+v", config)
	}
	if *config.MQTT != (mqttConfig{Host: "broker", Port: 1999, Topic: "SMA"}) {
		t.Errorf("mqtt = %+v", config.MQTT)
	}
	if inverter := config.Inverters[0]; inverter.Name != "inv" || inverter.Port != 502 || inverter.Unit != 3 {
		t.Errorf("inverter = %+v", inverter)
	}
}

func TestExampleConfig(t *testing.T) {
	config, err := loadConfig(filepath.Join("..", "etc", "read_sma_config.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if config.HomeManager == nil || config.MQTT == nil || config.VictoriaMetrics == nil || len(config.Inverters) != 1 {
		t.Errorf("config = %+v", config)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	for name, content := range map[string]string{
		"no source": "refresh: 5\n",
		"refresh":   "refresh: 0\nhomemanager: {}\n",
		"no host":   "inverters:\n  - name: a\n",
		"duplicate": "inverters:\n  - host: a\n  - host: a\n",
		"bad name":  "inverters:\n  - host: a\n    name: a/b\n",
		"yaml":      "a: [\n",
	} {
		if _, err := loadConfig(writeConfig(t, content)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}
