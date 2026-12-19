package cmd

import (
	"context"
	"errors"
	"fmt"
	"time"

	log "github.com/sirupsen/logrus"
)

type runner struct {
	config *appConfig
	meters *meterCollector // nil without homemanager
}

func run(ctx context.Context, config *appConfig, once bool) error {
	r := &runner{config: config}
	if config.HomeManager != nil {
		conn, err := listenHomeManager(config.HomeManager)
		if err != nil {
			return err
		}
		r.meters = newMeterCollector(conn, config.HomeManager.Serials)
		defer r.meters.close()
	}
	return r.loop(ctx, once)
}

// loop reads and publishes every refresh interval. Device and output errors are
// logged and retried in the next cycle; with once they are returned.
func (r *runner) loop(ctx context.Context, once bool) error {
	if r.meters != nil {
		r.meters.wait(ctx, time.Duration(r.config.HomeManager.Timeout*float64(time.Second)))
	}
	ticker := time.NewTicker(time.Duration(r.config.Refresh * float64(time.Second)))
	defer ticker.Stop()
	for ctx.Err() == nil {
		err := r.cycle(ctx)
		if ctx.Err() != nil {
			break
		}
		if once {
			return err
		}
		if err != nil {
			log.Error(err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return nil
}

func (r *runner) cycle(ctx context.Context) error {
	readings, readErr := r.collect(ctx)
	for _, item := range readings {
		log.Infof("Readings %s %s: %v", item.device, item.id, item.values)
	}
	if len(readings) == 0 || ctx.Err() != nil {
		return readErr
	}
	return errors.Join(readErr, r.publish(ctx, readings))
}

// collect returns the readings of all devices which answered.
func (r *runner) collect(ctx context.Context) ([]reading, error) {
	var readings []reading
	var problems []error
	for _, inverter := range r.config.Inverters {
		result, err := readInverter(ctx, inverter)
		if err != nil {
			problems = append(problems, fmt.Errorf("inverter %s: %w", inverter.Name, err))
			continue
		}
		result.measurement = inverter.Measurement
		readings = append(readings, result)
	}
	// taken after the slow inverter reads to get the newest meter values
	if r.meters != nil {
		meters := r.meters.take()
		if len(meters) == 0 {
			problems = append(problems, errors.New("homemanager: no data received, check network, interface and serials"))
		}
		for i := range meters {
			meters[i].measurement = r.config.HomeManager.Measurement
		}
		readings = append(readings, meters...)
	}
	return readings, errors.Join(problems...)
}

func (r *runner) publish(ctx context.Context, readings []reading) error {
	var mqttErr, vmErr error
	if r.config.MQTT != nil {
		mqttErr = publishMQTT(r.config.MQTT, readings)
	}
	if r.config.VictoriaMetrics != nil {
		vmErr = publishVictoriaMetrics(ctx, r.config.VictoriaMetrics, readings)
	}
	return errors.Join(mqttErr, vmErr)
}
