// framecheck decodes a single synthetic demonstration packet from stdin.
package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/Fahaxiki123/device-workbench/protocol"
	"io"
	"os"
	"strings"
)

func run() error {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4097))
	if err != nil {
		return err
	}
	if len(raw) > 4096 {
		return fmt.Errorf("hex input exceeds demo limit")
	}
	frame, err := hex.DecodeString(strings.Join(strings.Fields(string(raw)), ""))
	if err != nil {
		return err
	}
	c, err := protocol.New(protocol.Config{
		Version: protocol.LengthAndSequence, Head: [2]byte{0xa5, 0x5a},
		Tail: [2]byte{0x0d, 0x0a}, CRC: protocol.CRC16Modbus,
	})
	if err != nil {
		return err
	}
	value, err := c.DecodeDatagram(frame)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(value)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
