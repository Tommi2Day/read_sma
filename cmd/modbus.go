package cmd

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

const (
	modbusReadHolding = 0x03
	modbusHeaderLen   = 7
	modbusMaxLen      = 254

	exceptionIllegalFunction = 0x01
	exceptionIllegalAddress  = 0x02
	exceptionIllegalValue    = 0x03
)

// modbusException is an error response of the device; the connection stays usable.
type modbusException byte

func (e modbusException) Error() string {
	return fmt.Sprintf("modbus exception %d", byte(e))
}

// unsupported reports whether the device does not know the requested register.
func (e modbusException) unsupported() bool {
	return e == exceptionIllegalFunction || e == exceptionIllegalAddress || e == exceptionIllegalValue
}

// modbusClient is a minimal Modbus TCP client for reading registers.
type modbusClient struct {
	conn        net.Conn
	unit        byte
	timeout     time.Duration
	transaction uint16
	stopCancel  func() bool
}

func dialModbus(ctx context.Context, config inverterConfig) (*modbusClient, error) {
	timeout := time.Duration(config.Timeout * float64(time.Second))
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(config.Host, strconv.Itoa(config.Port)))
	if err != nil {
		return nil, err
	}
	return &modbusClient{
		conn:       conn,
		unit:       byte(config.Unit), // #nosec G115 -- validated to 1-247
		timeout:    timeout,
		stopCancel: context.AfterFunc(ctx, func() { _ = conn.Close() }),
	}, nil
}

func (c *modbusClient) close() {
	c.stopCancel()
	_ = c.conn.Close()
}

// readRegisters returns the raw bytes of count registers starting at address.
func (c *modbusClient) readRegisters(address, count uint16) ([]byte, error) {
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return nil, err
	}
	c.transaction++
	request := make([]byte, 12)
	binary.BigEndian.PutUint16(request[0:], c.transaction)
	binary.BigEndian.PutUint16(request[4:], 6) // remaining length
	request[6] = c.unit
	request[7] = modbusReadHolding
	binary.BigEndian.PutUint16(request[8:], address)
	binary.BigEndian.PutUint16(request[10:], count)
	if _, err := c.conn.Write(request); err != nil {
		return nil, err
	}
	pdu, err := c.readResponse()
	if err != nil {
		return nil, err
	}
	if pdu[0] == modbusReadHolding|0x80 {
		return nil, modbusException(pdu[1])
	}
	size := int(count) * 2
	if pdu[0] != modbusReadHolding || int(pdu[1]) != size || len(pdu) != size+2 {
		return nil, fmt.Errorf("invalid modbus response for register %d", address)
	}
	return pdu[2:], nil
}

func (c *modbusClient) readResponse() ([]byte, error) {
	header := make([]byte, modbusHeaderLen)
	if _, err := io.ReadFull(c.conn, header); err != nil {
		return nil, err
	}
	length := int(binary.BigEndian.Uint16(header[4:])) // unit ID and PDU
	if binary.BigEndian.Uint16(header) != c.transaction || length < 3 || length > modbusMaxLen {
		return nil, fmt.Errorf("invalid modbus response header % x", header)
	}
	pdu := make([]byte, length-1)
	_, err := io.ReadFull(c.conn, pdu)
	return pdu, err
}
