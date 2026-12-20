# read_sma

[![CI](https://github.com/Tommi2Day/read_sma/actions/workflows/main.yml/badge.svg)](https://github.com/Tommi2Day/read_sma/actions/workflows/main.yml)
[![coverage](docs/coverage.svg)](https://github.com/Tommi2Day/read_sma/actions/workflows/main.yml)
![GitHub release (latest SemVer)](https://img.shields.io/github/v/release/tommi2day/read_sma)

Log SMA Sunny Home Manager / Energy Meter and SMA inverter data to MQTT and VictoriaMetrics.

- **Home Manager / Energy Meter**: received passively from the Speedwire multicast group `239.12.255.254:9522`.
- **Inverters**: read by Modbus TCP. Enable the Modbus TCP server on each inverter first (installer settings in the inverter web UI or Sunny Explorer).

Protocol details are based on [datenschuft/SMA-EM](https://github.com/datenschuft/SMA-EM).

## Setup

```sh
go build -o read_sma .
cp etc/read_sma_config.yml read_sma.yml   # edit the placeholders
./read_sma --once --debug                 # read and publish once to verify
./read_sma -C read_sma.yml
```

Without `--config`, `read_sma.yml`/`.yaml` is searched in `/etc/read_sma`, `$HOME/etc`, `$HOME/.read_sma` and the current directory.

The meter is received by multicast, so the host must be in the same LAN segment. On Windows or Linux allow incoming UDP 9522 in the firewall; a Docker container needs host networking.

### systemd

```sh
sudo install -d -m 750 /etc/read_sma
sudo install -m 600 etc/read_sma_config.yml /etc/read_sma/read_sma.yml
sudoedit /etc/read_sma/read_sma.yml
sudo install -m 755 read_sma /usr/bin/read_sma
sudo install -m 644 etc/read_sma.service /etc/systemd/system/read_sma.service
sudo systemctl daemon-reload
sudo systemctl enable --now read_sma
```

## Configuration

See [`etc/read_sma_config.yml`](etc/read_sma_config.yml). At least one of `homemanager` or `inverters` is required.

| Setting | Default | Description |
| --- | --- | --- |
| `refresh` | `15` | publishing interval in seconds |
| `log_level` | `error` | `info` logs every reading |
| `homemanager.interface` | all active | local IP or interface name to restrict listening to one network |
| `homemanager.serials` | all | list of meter serial numbers to log |
| `homemanager.group`, `.port` | `239.12.255.254`, `9522` | multicast address |
| `homemanager.timeout` | `10` | seconds to wait for the first datagram |
| `homemanager.measurement`, `inverters[].measurement` | `<victoriametrics.measurement>_homemanager`, `..._inverter` | VictoriaMetrics measurement of the device |
| `inverters[].host` | | inverter address (required) |
| `inverters[].name` | host | used in topic and `name` label |
| `inverters[].port`, `.unit`, `.timeout` | `502`, `3`, `5` | Modbus TCP settings |
| `mqtt.mqtthost`, `.mqttport` | `mqtt`, `1883` | broker |
| `mqtt.mqtttopic` | `SMA` | base topic |
| `mqtt.mqttuser`, `.mqttpass` | | used if both are set |
| `victoriametrics.url` | `http://victoriametrics:8428` | |
| `victoriametrics.measurement`, `.job`, `.instance` | `SMA`, `dataload`, hostname | `measurement` is the prefix of the device measurements |
| `victoriametrics.user`, `.password`, `.timeout` | -, -, `5` | basic auth, seconds |

Settings can be overridden by environment variables such as `READ_SMA_MQTT_MQTTHOST` (not the `inverters` and `serials` lists).
The flags `--log-level`, `--debug` and `--info` override `log_level`.

Device and output errors are logged and retried in the next cycle. An inverter which is asleep at night therefore produces an error each interval.

## Data

### MQTT

One JSON message (QoS 0, not retained) per device and interval:

- `SMA/homemanager/<serial>`
- `SMA/inverter/<name>`

```json
{"frequency":49.98,"pconsume":1234.5,"pconsumecounter":2.5,"psupply":0,"serial":1900123456,"timestamp":1797670800}
```

### VictoriaMetrics

Each value becomes a metric `<measurement>_<value>`, by default `SMA_homemanager_<value>` or `SMA_inverter_<value>`, with the labels `job`, `instance`, `device` (`homemanager`/`inverter`), `name` and `serial`.
Text values are only sent to MQTT.

```promql
SMA_homemanager_pconsume - SMA_homemanager_psupply
```

### Home Manager values

`consume` is import from the grid, `supply` is feed-in. Power and energy values come as actual value and as `...counter` value.

| Values | Actual | Counter |
| --- | --- | --- |
| `pconsume`, `psupply`; per phase `p1consume` ... `p3supply` | W | kWh |
| `qconsume`, `qsupply`; `q1consume` ... `q3supply` | var | kvarh |
| `sconsume`, `ssupply`; `s1consume` ... `s3supply` | VA | kVAh |
| `i1`-`i3`, `u1`-`u3` | A, V | |
| `cosphi`, `cosphi1`-`cosphi3`, `frequency` | -, Hz | |

### Inverter values

Registers an inverter does not support, or which are currently not available, are omitted.

| Value | Register | Unit |
| --- | --- | --- |
| `device_name` | 40631 | - |
| `status` | 30201 | - |
| `ac_power` | 30775 | W |
| `ac_power_l1` | 30777 | W |
| `ac_power_l2` | 30779 | W |
| `ac_power_l3` | 30781 | W |
| `ac_voltage_l1` | 30783 | V |
| `ac_voltage_l2` | 30785 | V |
| `ac_voltage_l3` | 30787 | V |
| `ac_current_l1` | 30977 | A |
| `ac_current_l2` | 30979 | A |
| `ac_current_l3` | 30981 | A |
| `grid_frequency` | 30803 | Hz |
| `ac_reactive_power` | 30805 | var |
| `ac_apparent_power` | 30813 | VA |
| `device_temperature` | 30953 | °C |
| `total_yield` | 30513 | kWh |
| `daily_yield` | 30517 | kWh |
| `operating_time` | 30521 | s |
| `feedin_time` | 30525 | s |
| `dc1_current` | 30769 | A |
| `dc1_voltage` | 30771 | V |
| `dc1_power` | 30773 | W |
| `dc2_current` | 30957 | A |
| `dc2_voltage` | 30959 | V |
| `dc2_power` | 30961 | W |
| `intermediate_voltage` | 30975 | V |
| `isolation_resistance` | 30225 | Ω |
| `battery_current` | 30843 | A |
| `battery_charge` | 30845 | % |
| `battery_temperature` | 30849 | °C |
| `battery_voltage` | 30851 | V |
| `battery_state` | 30955 | - |
| `battery_health` | 31391 | - |
| `grid_consume_power` | 30865 | W |
| `grid_supply_power` | 30867 | W |

`dc*`, `intermediate_voltage` and `isolation_resistance` are read from solar inverters; `battery_*` and `grid_*_power` from battery inverters.

## Grafana dashboard

[`grafana/read_sma_dashboard.json`](grafana/read_sma_dashboard.json) shows the data stored in VictoriaMetrics, optionally together with a Tesla Powerwall logged by [read_powerwall](https://github.com/Tommi2Day/read_powerwall). The screenshots use synthetic demo data with one meter, two solar inverters and a Powerwall.

1. In Grafana add a data source of type **Prometheus** with the VictoriaMetrics URL, e.g. `http://victoriametrics:8428`.
2. Open **Dashboards → New → Import**, upload the JSON file and pick a folder.
3. Select data source, meter, inverters and Powerwall job at the top of the dashboard. The inverter selection applies to the **Inverters** section only.

Current power, battery state and the power history:

![Current values, power and battery](docs/images/dashboard-overview.png)

Energy of the selected time range and of the last 14 days:

![Energy totals and energy per day](docs/images/dashboard-energy.png)

Grid values per phase:

![Power, current, voltage and frequency](docs/images/dashboard-phases.png)

Inverter details:

![Inverter overview, AC and DC values and temperatures](docs/images/dashboard-inverters.png)

Notes:

- The queries use the default measurement names `SMA_homemanager` and `SMA_inverter`. Adjust them if you set `measurement` in the configuration.
- **House consumption** is grid import - feed-in + AC power of all inverters + Powerwall power. It is only correct if the meter is at the grid connection point and every PV and battery inverter is configured.
- SMA inverters with a `battery_charge` value count as battery, all others as PV. PV values come from the SMA inverters, not from the Powerwall.
- The Powerwall metrics are `<measurement>_battery`, `_percentage` and `_load` with read_powerwall measurement `Tesla` (any case). Select exactly one job to avoid counting the same Powerwall twice. The charge is the value reported by the gateway, which can differ from the Tesla app.
- Days in **Energy per day** are split at 00:00 UTC.

## Testing

```sh
go test ./...                        # includes NanoMQ and VictoriaMetrics containers, needs Docker
SKIP_MQTT=1 SKIP_VM=1 go test ./...  # without Docker
```

## License

GPL-3.0, see [LICENSE](LICENSE).
