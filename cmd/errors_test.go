package cmd

import (
	"context"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFindInterface(t *testing.T) {
	if iface, err := findInterface(""); iface != nil || err != nil {
		t.Errorf("default = %v, %v", iface, err)
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, wanted := range interfaces {
		if wanted.Flags&net.FlagLoopback == 0 {
			continue
		}
		for _, value := range []string{wanted.Name, "127.0.0.1"} {
			iface, err := findInterface(value)
			if err != nil || iface == nil || iface.Index != wanted.Index {
				t.Errorf("findInterface(%q) = %v, %v", value, iface, err)
			}
		}
	}
	if _, err := findInterface("192.0.2.123"); err == nil {
		t.Error("expected error for unknown address")
	}
}

func TestListenHomeManager(t *testing.T) {
	for _, group := range []string{"", "192.168.1.1", "ff02::1"} {
		if _, err := listenHomeManager(&homeManagerConfig{Group: group}); err == nil {
			t.Errorf("group %q: expected error", group)
		}
	}
	conn, err := listenHomeManager(&homeManagerConfig{Group: "239.12.255.254", Port: 0})
	if err != nil {
		t.Skipf("no multicast available: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Error(err)
	}
}

func TestMeterWaitAndTake(t *testing.T) {
	meters := startMeter(t)
	meters.wait(context.Background(), 5*time.Second)
	if got := meters.take(); len(got) != 1 || got[0].serial != testSerial {
		t.Fatalf("readings = %v", got)
	}
	if got := meters.take(); len(got) != 0 {
		t.Errorf("readings are returned twice: %v", got)
	}
}

func TestRunnerWithoutMeterData(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	meters := newMeterCollector(conn, nil)
	defer meters.close()
	config := &appConfig{Refresh: 1, HomeManager: &homeManagerConfig{Timeout: 0.1}}
	err = (&runner{config: config, meters: meters}).loop(context.Background(), true)
	if err == nil || !strings.Contains(err.Error(), "no data") {
		t.Errorf("error = %v", err)
	}
}

// startRawServer answers each Modbus request with the result of respond.
func startRawServer(t *testing.T, respond func(request []byte) []byte) inverterConfig {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		request := make([]byte, 12)
		for {
			if _, err := io.ReadFull(conn, request); err != nil {
				return
			}
			if _, err := conn.Write(respond(request)); err != nil {
				return
			}
		}
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	return inverterConfig{Name: "raw", Host: "127.0.0.1", Port: port, Unit: 3, Timeout: 0.5}
}

func TestModbusInvalidResponses(t *testing.T) {
	// MBAP header for the transaction of the request, followed by the given PDU
	answer := func(pdu ...byte) func([]byte) []byte {
		return func(r []byte) []byte {
			return append([]byte{r[0], r[1], 0, 0, 0, byte(len(pdu) + 1), 3}, pdu...)
		}
	}
	for name, respond := range map[string]func([]byte) []byte{
		"device failure":    answer(0x83, 4),
		"wrong function":    answer(0x04, 4, 0, 0, 0, 1),
		"wrong size":        answer(0x03, 2, 0, 1),
		"too short":         answer(0x03),
		"wrong transaction": func([]byte) []byte { return []byte{9, 9, 0, 0, 0, 3, 3, 0x83, 2} },
		"truncated":         func(r []byte) []byte { return []byte{r[0], r[1], 0} },
		"silent":            func([]byte) []byte { return nil },
	} {
		if _, err := readInverter(context.Background(), startRawServer(t, respond)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestModbusExceptionText(t *testing.T) {
	err := modbusException(4)
	if err.Error() != "modbus exception 4" || err.unsupported() {
		t.Errorf("%v", err)
	}
}

func TestReadInverterCanceled(t *testing.T) {
	config := startRawServer(t, func([]byte) []byte { return nil })
	config.Timeout = 30
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := readInverter(ctx, config); err == nil {
		t.Error("expected error")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("cancel took %s", elapsed)
	}
}

func TestVictoriaMetricsErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, ok := r.BasicAuth(); !ok || user != "u" || password != "p" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	publish := func(config victoriaMetricsCfg, readings ...reading) error {
		config.Timeout = 2
		return publishVictoriaMetrics(context.Background(), &config, readings)
	}
	if err := publish(victoriaMetricsCfg{URL: server.URL, User: "u", Password: "p"}, testReading()); err != nil {
		t.Error(err)
	}
	for name, url := range map[string]string{
		"unauthorized": server.URL, "no host": "victoria", "syntax": "http://[", "unreachable": "http://127.0.0.1:1",
	} {
		if err := publish(victoriaMetricsCfg{URL: url}, testReading()); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	textOnly := testReading()
	textOnly.values = map[string]any{"status_text": "OK"}
	if err := publish(victoriaMetricsCfg{URL: "victoria"}, textOnly); err != nil {
		t.Errorf("nothing to write: %v", err)
	}
}

func TestMQTTErrors(t *testing.T) {
	err := publishMQTT(&mqttConfig{Host: "127.0.0.1", Port: 1, User: "u", Password: "secret"}, []reading{testReading()})
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("error = %v", err)
	}
	port, _ := startMQTTBroker(t)
	invalid := testReading()
	invalid.values = map[string]any{"ac_power": math.NaN()}
	if err := publishMQTT(&mqttConfig{Host: "127.0.0.1", Port: port}, []reading{invalid}); err == nil {
		t.Error("expected encode error")
	}
}

func TestDecodeSpeedwireRecords(t *testing.T) {
	_, values, err := decodeSpeedwire(testDatagram(protocolEnergyMeter, 1,
		obisRecord(999, obisActual, 1), obisRecord(999, obisCounter, 1), obisRecord(13, obisActual, 990)))
	if err != nil || len(values) != 1 || values["cosphi"] != 0.99 {
		t.Errorf("unknown channels must be skipped: %v, %v", values, err)
	}
	for name, record := range map[string][]byte{
		"unknown type": obisRecord(1, 5, 1),
		"truncated":    {0, 1, obisActual},
	} {
		if _, _, err := decodeSpeedwire(testDatagram(protocolEnergyMeter, 1, record)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	for want, version := range map[string][]byte{"1.2.3.R": {1, 2, 3, 4}, "1.2.3.S": {1, 2, 3, 'S'}, "1.2.3.200": {1, 2, 3, 200}} {
		if got := formatVersion(version); got != want {
			t.Errorf("version = %s, want %s", got, want)
		}
	}
}
