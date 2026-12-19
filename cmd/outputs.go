package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

const mqttTimeout = 5 * time.Second

// mqttMessage returns topic and JSON payload of a reading.
func mqttMessage(base string, r reading) (topic string, payload []byte, err error) {
	content := maps.Clone(r.values)
	content["timestamp"] = r.time.Unix()
	if r.serial != 0 {
		content[keySerial] = r.serial
	}
	payload, err = json.Marshal(content)
	return strings.TrimRight(base, "/") + "/" + r.device + "/" + r.id, payload, err
}

func waitToken(token mqtt.Token) error {
	if !token.WaitTimeout(mqttTimeout) {
		return errors.New("timeout")
	}
	return token.Error()
}

// publishMQTT connects to the broker and publishes one message per reading.
func publishMQTT(config *mqttConfig, readings []reading) error {
	hostname, _ := os.Hostname()
	// unique per program: a shared client ID makes the broker drop the other client
	options := mqtt.NewClientOptions().
		AddBroker("tcp://" + net.JoinHostPort(strings.Trim(config.Host, "[]"), strconv.Itoa(config.Port))).
		SetClientID(appName + "-" + hostname).
		SetConnectTimeout(mqttTimeout).
		SetWriteTimeout(mqttTimeout).
		SetAutoReconnect(false).
		SetConnectRetry(false).
		SetProtocolVersion(4)
	if config.User != "" && config.Password != "" {
		options.SetUsername(config.User).SetPassword(config.Password)
	}
	client := mqtt.NewClient(options)
	if err := waitToken(client.Connect()); err != nil {
		return fmt.Errorf("mqtt connect to %s:%d: %w", config.Host, config.Port, err)
	}
	defer client.Disconnect(250)
	for _, r := range readings {
		topic, payload, err := mqttMessage(config.Topic, r)
		if err != nil {
			return fmt.Errorf("mqtt encode %s: %w", r.id, err)
		}
		if err := waitToken(client.Publish(topic, 0, false, payload)); err != nil {
			return fmt.Errorf("mqtt publish %s: %w", topic, err)
		}
	}
	return nil
}

// escaper escapes measurement, tag and field names of the line protocol.
var escaper = strings.NewReplacer(`\`, `\\`, " ", `\ `, ",", `\,`, "=", `\=`, "\r", "", "\n", "")

// measurementName returns the measurement of a reading: the one configured for
// the device, else <victoriametrics.measurement>_<device type>.
func measurementName(config *victoriaMetricsCfg, r reading) string {
	if r.measurement != "" {
		return r.measurement
	}
	return config.Measurement + "_" + r.device
}

// influxLine renders a reading in InfluxDB line protocol with second precision.
// Text values are not written. It returns "" if there are no numeric values.
func influxLine(config *victoriaMetricsCfg, r reading) string {
	fields := make([]string, 0, len(r.values))
	for _, name := range slices.Sorted(maps.Keys(r.values)) {
		if number, ok := r.values[name].(float64); ok {
			fields = append(fields, escaper.Replace(name)+"="+strconv.FormatFloat(number, 'f', -1, 64))
		}
	}
	if len(fields) == 0 {
		return ""
	}
	tags := [][2]string{{keyJob, config.Job}, {keyInstance, config.Instance}, {"device", r.device}, {"name", r.id}}
	if r.serial != 0 {
		tags = append(tags, [2]string{keySerial, strconv.FormatUint(uint64(r.serial), 10)})
	}
	var line strings.Builder
	_, _ = line.WriteString(escaper.Replace(measurementName(config, r)))
	for _, tag := range tags {
		if tag[1] != "" {
			_, _ = line.WriteString("," + tag[0] + "=" + escaper.Replace(tag[1]))
		}
	}
	fmt.Fprintf(&line, " %s %d", strings.Join(fields, ","), r.time.Unix())
	return line.String()
}

// publishVictoriaMetrics writes all readings in one request.
func publishVictoriaMetrics(ctx context.Context, config *victoriaMetricsCfg, readings []reading) error {
	lines := make([]string, 0, len(readings))
	for _, r := range readings {
		if line := influxLine(config, r); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	endpoint, err := url.Parse(strings.TrimRight(config.URL, "/") + "/write")
	if err != nil || endpoint.Host == "" {
		return errors.New("victoriametrics: invalid url")
	}
	query := endpoint.Query()
	query.Set("precision", "s")
	endpoint.RawQuery = query.Encode()

	ctx, cancel := context.WithTimeout(ctx, time.Duration(config.Timeout*float64(time.Second)))
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(strings.Join(lines, "\n")))
	if err != nil {
		return fmt.Errorf("victoriametrics: %w", err)
	}
	request.Header.Set("Content-Type", "text/plain")
	if config.User != "" && config.Password != "" {
		request.SetBasicAuth(config.User, config.Password)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return fmt.Errorf("victoriametrics: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, response.Body)
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("victoriametrics: HTTP %s", response.Status)
	}
	return nil
}
