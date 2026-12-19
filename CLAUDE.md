# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```bash
go build ./...
golangci-lint run ./...              # golangci-lint v2
go test ./...                        # needs Docker
SKIP_MQTT=1 SKIP_VM=1 go test ./...  # without Docker
```

## Architecture

`main.go` calls `cmd.Execute()`. In `cmd/`: `rootcmd.go` (flags), `config.go`, `runner.go` (poll loop),
`speedwire.go` and `homemanager.go` (Home Manager multicast), `modbus.go` and `inverter.go` (inverters),
`outputs.go` (MQTT and VictoriaMetrics).

Never commit a real `read_sma.yml`; `etc/read_sma_config.yml` is the placeholder example.
