package cmd

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

type registerType int

const (
	typeU32 registerType = iota
	typeS32
	typeU64
	typeEnum
	typeString
)

// register describes an SMA Modbus register; scale is the number of decimals.
type register struct {
	address uint16
	name    string
	kind    registerType
	scale   int
}

const (
	registerDeviceClass uint16 = 30051
	registerSerial      uint16 = 30057
	classBatteryInv            = 8007
	enumNaN                    = 0x00FFFFFD
	keySerial                  = "serial"
)

// commonRegisters are read from every inverter. Units: W, var, VA, V, A, Hz,
// °C, kWh and seconds.
var commonRegisters = []register{
	{40631, "device_name", typeString, 0},
	{30201, "status", typeEnum, 0},
	{30775, "ac_power", typeS32, 0},
	{30777, "ac_power_l1", typeS32, 0},
	{30779, "ac_power_l2", typeS32, 0},
	{30781, "ac_power_l3", typeS32, 0},
	{30783, "ac_voltage_l1", typeU32, 2},
	{30785, "ac_voltage_l2", typeU32, 2},
	{30787, "ac_voltage_l3", typeU32, 2},
	{30977, "ac_current_l1", typeS32, 3},
	{30979, "ac_current_l2", typeS32, 3},
	{30981, "ac_current_l3", typeS32, 3},
	{30803, "grid_frequency", typeU32, 2},
	{30805, "ac_reactive_power", typeS32, 0},
	{30813, "ac_apparent_power", typeS32, 0},
	{30953, "device_temperature", typeS32, 1},
	{30513, "total_yield", typeU64, 3},
	{30517, "daily_yield", typeU64, 3},
	{30521, "operating_time", typeU64, 0},
	{30525, "feedin_time", typeU64, 0},
}

var solarRegisters = []register{
	{30769, "dc1_current", typeS32, 3},
	{30771, "dc1_voltage", typeS32, 2},
	{30773, "dc1_power", typeS32, 0},
	{30957, "dc2_current", typeS32, 3},
	{30959, "dc2_voltage", typeS32, 2},
	{30961, "dc2_power", typeS32, 0},
	{30975, "intermediate_voltage", typeS32, 2},
	{30225, "isolation_resistance", typeU32, 0},
}

var batteryRegisters = []register{
	{30843, "battery_current", typeS32, 3},
	{30845, "battery_charge", typeU32, 0}, // state of charge in %
	{30849, "battery_temperature", typeS32, 1},
	{30851, "battery_voltage", typeU32, 2},
	{30955, "battery_state", typeEnum, 0},
	{31391, "battery_health", typeEnum, 0},
	{30865, "grid_consume_power", typeS32, 0},
	{30867, "grid_supply_power", typeS32, 0},
}

var enumTexts = map[uint32]string{
	35: "Error", 303: "Off", 307: "OK", 455: "Warning",
	2291: "Standby", 2292: "Charging", 2293: "Discharging",
}

func (r register) words() uint16 {
	switch r.kind {
	case typeU64:
		return 4
	case typeString:
		return 16
	case typeU32, typeS32, typeEnum:
		return 2
	default:
		return 2
	}
}

// decode converts the raw register bytes. It returns false for the SMA
// "not available" markers.
func (r register) decode(data []byte) (any, bool) {
	var number float64
	switch r.kind {
	case typeString:
		text, _, _ := bytes.Cut(data, []byte{0})
		value := strings.TrimSpace(strings.ToValidUTF8(string(text), "?"))
		return value, value != ""
	case typeU64:
		raw := binary.BigEndian.Uint64(data)
		if raw == math.MaxUint64 || raw == 1<<63 {
			return nil, false
		}
		number = float64(raw)
	case typeS32:
		raw := int32(binary.BigEndian.Uint32(data)) // #nosec G115 -- two's complement by design
		if raw == math.MinInt32 {
			return nil, false
		}
		number = float64(raw)
	case typeU32, typeEnum:
		raw := binary.BigEndian.Uint32(data)
		if raw == math.MaxUint32 || (r.kind == typeEnum && raw == enumNaN) {
			return nil, false
		}
		number = float64(raw)
	default:
		return nil, false
	}
	return number / math.Pow10(r.scale), true
}

// readValue reads one register. Unsupported and unavailable registers return
// ok=false without an error.
func readValue(client *modbusClient, r register) (value any, ok bool, err error) {
	data, err := client.readRegisters(r.address, r.words())
	var exception modbusException
	if errors.As(err, &exception) && exception.unsupported() {
		log.Debugf("inverter: register %d (%s): %s", r.address, r.name, err)
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("register %d (%s): %w", r.address, r.name, err)
	}
	value, ok = r.decode(data)
	return value, ok, nil
}

func readRegisterSet(client *modbusClient, registers []register, values map[string]any) error {
	for _, r := range registers {
		value, ok, err := readValue(client, r)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		values[r.name] = value
		if number, isNumber := value.(float64); isNumber && r.kind == typeEnum {
			if text, known := enumTexts[uint32(number)]; known {
				values[r.name+"_text"] = text
			}
		}
	}
	return nil
}

// readInverter reads all values of one inverter over a fresh connection.
func readInverter(ctx context.Context, config inverterConfig) (reading, error) {
	result := reading{device: deviceInverter, id: config.Name, values: map[string]any{}}
	client, err := dialModbus(ctx, config)
	if err != nil {
		return result, err
	}
	defer client.close()

	serial, ok, err := readValue(client, register{registerSerial, keySerial, typeU32, 0})
	if err != nil {
		return result, err
	}
	if number, isNumber := serial.(float64); ok && isNumber {
		result.serial = uint32(number)
	}
	class, _, err := readValue(client, register{registerDeviceClass, "device_class", typeEnum, 0})
	if err != nil {
		return result, err
	}
	registers := solarRegisters
	if class == float64(classBatteryInv) {
		registers = batteryRegisters
	}
	for _, set := range [][]register{commonRegisters, registers} {
		if err := readRegisterSet(client, set, result.values); err != nil {
			return result, err
		}
	}
	result.time = time.Now()
	if len(result.values) == 0 {
		return result, errors.New("no values available, check the unit ID")
	}
	return result, nil
}
