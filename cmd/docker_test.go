package cmd

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/moby/moby/api/types/network"
	"github.com/ory/dockertest/v4"
	"github.com/tommi2day/gomodules/common"
)

// startContainer runs an image and returns the host port of the given container port.
func startContainer(t *testing.T, repo, tag, port string) string {
	t.Helper()
	pool, err := common.GetDockerPool()
	if err != nil || pool == nil {
		t.Fatalf("cannot attach to docker: %v", err)
	}
	resource, err := pool.Run(context.Background(), os.Getenv("VENDOR_IMAGE_PREFIX")+repo,
		dockertest.WithTag(tag), dockertest.WithoutReuse())
	if err != nil {
		t.Fatalf("start %s: %v", repo, err)
	}
	t.Cleanup(func() { common.DestroyDockerContainer(resource) })
	return resource.GetPort(port)
}

// retry calls check until it succeeds or a minute passed.
func retry(t *testing.T, check func() error) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func TestMQTTDocker(t *testing.T) {
	if os.Getenv("SKIP_MQTT") != "" {
		t.Skip("SKIP_MQTT set")
	}
	host := common.GetEnv("MQTT_HOST", "127.0.0.1")
	port := startContainer(t, "docker.io/emqx/nanomq", "0.24.4", network.MustParsePort("1883/tcp").String())
	options := mqtt.NewClientOptions().AddBroker("tcp://" + host + ":" + port).SetClientID("read_sma-test")
	subscriber := mqtt.NewClient(options)
	retry(t, func() error { return waitToken(subscriber.Connect()) })
	defer subscriber.Disconnect(0)
	received := make(chan string, 1)
	err := waitToken(subscriber.Subscribe("test/#", 0, func(_ mqtt.Client, m mqtt.Message) { received <- m.Topic() }))
	if err != nil {
		t.Fatal(err)
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	if err := publishMQTT(&mqttConfig{Host: host, Port: number, Topic: "test"}, []reading{testReading()}); err != nil {
		t.Fatal(err)
	}
	select {
	case topic := <-received:
		if topic != "test/inverter/my roof" {
			t.Errorf("topic = %s", topic)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no message received")
	}
}

func TestVictoriaMetricsDocker(t *testing.T) {
	if os.Getenv("SKIP_VM") != "" {
		t.Skip("SKIP_VM set")
	}
	port := startContainer(t, "docker.io/victoriametrics/victoria-metrics", "v1.158.0", "8428/tcp")
	address := "http://" + common.GetEnv("VM_HOST", "127.0.0.1") + ":" + port
	config := &victoriaMetricsCfg{URL: address, Measurement: "SMA", Job: "test", Timeout: 5}
	r := testReading()
	r.time = time.Now()
	retry(t, func() error { return publishVictoriaMetrics(context.Background(), config, []reading{r}) })
	query := address + "/api/v1/query?latency_offset=1ms&query=" + url.QueryEscape(`SMA_inverter_ac_power{job="test"}`)
	retry(t, func() error {
		response, err := http.Get(query)
		if err != nil {
			return err
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(response.Body)
		if err == nil && !strings.Contains(string(body), `"4200"`) {
			err = io.ErrUnexpectedEOF
		}
		return err
	})
}
