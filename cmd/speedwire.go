package cmd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
)

// Speedwire energy meter datagram:
//
//	0  "SMA\0"
//	12 uint16 data length, counted from offset 16
//	16 uint16 protocol ID (0x6069)
//	18 uint16 SUSy ID
//	20 uint32 serial number
//	24 uint32 ticker in ms
//	28 OBIS records: channel, index, type, tariff, value
const (
	protocolEnergyMeter = 0x6069
	offsetData          = 16
	offsetProtocol      = 16
	offsetSerial        = 20
	offsetRecords       = 28

	obisActual  = 4 // 4 byte value
	obisCounter = 8 // 8 byte value
	obisVersion = 0x9000

	wsPerKWh = 3600000

	consume = "consume"
	supply  = "supply"
)

var errNotEnergyMeter = errors.New("not an energy meter datagram")

type obisChannel struct {
	name    string
	divisor float64 // divisor of the actual value
}

// obisChannels maps the OBIS index to the value name. Actual values are in
// W, var, VA, A, V, Hz; counters are published as <name>counter in kWh, kvarh, kVAh.
// Names follow https://github.com/datenschuft/SMA-EM.
var obisChannels = buildChannels()

func buildChannels() map[uint16]obisChannel {
	channels := map[uint16]obisChannel{
		13: {"cosphi", 1000},
		14: {"frequency", 1000},
	}
	// power values of the totals; the phases repeat them with an offset of 20, 40 and 60
	powers := map[uint16][2]string{
		1: {"p", consume}, 2: {"p", supply},
		3: {"q", consume}, 4: {"q", supply},
		9: {"s", consume}, 10: {"s", supply},
	}
	for offset, phase := range map[uint16]string{0: "", 20: "1", 40: "2", 60: "3"} {
		for index, name := range powers {
			channels[offset+index] = obisChannel{name[0] + phase + name[1], 10}
		}
		if phase != "" {
			channels[offset+11] = obisChannel{"i" + phase, 1000}
			channels[offset+12] = obisChannel{"u" + phase, 1000}
			channels[offset+13] = obisChannel{"cosphi" + phase, 1000}
		}
	}
	return channels
}

// decodeSpeedwire decodes an energy meter datagram into serial number and values.
func decodeSpeedwire(data []byte) (uint32, map[string]any, error) {
	if len(data) < offsetRecords || !bytes.HasPrefix(data, []byte("SMA\x00")) ||
		binary.BigEndian.Uint16(data[offsetProtocol:]) != protocolEnergyMeter {
		return 0, nil, errNotEnergyMeter
	}
	end := offsetData + int(binary.BigEndian.Uint16(data[12:]))
	if end > len(data) || end < offsetRecords {
		return 0, nil, fmt.Errorf("invalid data length %d in datagram of %d bytes", end, len(data))
	}
	values := map[string]any{}
	for records := data[offsetRecords:end]; len(records) > 0; {
		size, err := decodeRecord(records, values)
		if err != nil {
			return 0, nil, err
		}
		records = records[size:]
	}
	if len(values) == 0 {
		return 0, nil, errors.New("datagram contains no known values")
	}
	return binary.BigEndian.Uint32(data[offsetSerial:]), values, nil
}

// decodeRecord adds the first OBIS record to values and returns its size.
func decodeRecord(record []byte, values map[string]any) (int, error) {
	if len(record) < 8 {
		return 0, errors.New("truncated OBIS record")
	}
	id := binary.BigEndian.Uint16(record)
	channel, known := obisChannels[id]
	switch kind := record[2]; {
	case kind == obisActual:
		if known {
			values[channel.name] = float64(binary.BigEndian.Uint32(record[4:])) / channel.divisor
		}
		return 8, nil
	case kind == obisCounter:
		if len(record) < 12 {
			return 0, errors.New("truncated OBIS counter")
		}
		if known {
			values[channel.name+"counter"] = float64(binary.BigEndian.Uint64(record[4:])) / wsPerKWh
		}
		return 12, nil
	case kind == 0 && id == obisVersion:
		values["speedwire_version"] = formatVersion(record[4:8])
		return 8, nil
	default:
		return 0, fmt.Errorf("unknown OBIS record %d type %d", id, kind)
	}
}

// formatVersion formats major, minor, build and revision of the meter firmware.
func formatVersion(v []byte) string {
	revisions := []string{"N", "S", "A", "B", "R", "E"}
	revision := strconv.Itoa(int(v[3]))
	switch {
	case v[3] >= 'A' && v[3] <= 'Z':
		revision = string(rune(v[3]))
	case int(v[3]) < len(revisions):
		revision = revisions[v[3]]
	}
	return fmt.Sprintf("%d.%d.%d.%s", v[0], v[1], v[2], revision)
}
