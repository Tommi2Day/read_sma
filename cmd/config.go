package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
	"go.yaml.in/yaml/v3"
)

const (
	envPrefix      = "READ_SMA"
	defaultTopic   = "SMA"
	sectionMQTT    = "mqtt"
	keyInstance    = "instance"
	keyJob         = "job"
	keyTimeout     = "timeout"
	keyMeasurement = "measurement"
)

type appConfig struct {
	Refresh         float64             `mapstructure:"refresh"`
	LogLevel        string              `mapstructure:"log_level"`
	HomeManager     *homeManagerConfig  `mapstructure:"homemanager"`
	Inverters       []inverterConfig    `mapstructure:"inverters"`
	MQTT            *mqttConfig         `mapstructure:"mqtt"`
	VictoriaMetrics *victoriaMetricsCfg `mapstructure:"victoriametrics"`
}

type homeManagerConfig struct {
	Group       string   `mapstructure:"group"`
	Port        int      `mapstructure:"port"`
	Interface   string   `mapstructure:"interface"`
	Serials     []uint32 `mapstructure:"serials"`
	Timeout     float64  `mapstructure:"timeout"`
	Measurement string   `mapstructure:"measurement"` // VictoriaMetrics measurement
}

type inverterConfig struct {
	Name        string  `mapstructure:"name"`
	Host        string  `mapstructure:"host"`
	Port        int     `mapstructure:"port"`
	Unit        int     `mapstructure:"unit"`
	Timeout     float64 `mapstructure:"timeout"`
	Measurement string  `mapstructure:"measurement"` // VictoriaMetrics measurement
}

type mqttConfig struct {
	Host     string `mapstructure:"mqtthost"`
	Port     int    `mapstructure:"mqttport"`
	Topic    string `mapstructure:"mqtttopic"`
	User     string `mapstructure:"mqttuser"`
	Password string `mapstructure:"mqttpass"`
}

type victoriaMetricsCfg struct {
	URL         string  `mapstructure:"url"`
	Measurement string  `mapstructure:"measurement"`
	Job         string  `mapstructure:"job"`
	Instance    string  `mapstructure:"instance"`
	Timeout     float64 `mapstructure:"timeout"`
	User        string  `mapstructure:"user"`
	Password    string  `mapstructure:"password"`
}

// sectionKeys lists the settings per optional section, all overridable by environment.
var sectionKeys = map[string][]string{
	"homemanager":     {"group", "port", "interface", keyTimeout, keyMeasurement},
	sectionMQTT:       {"mqtthost", "mqttport", "mqtttopic", "mqttuser", "mqttpass"},
	"victoriametrics": {"url", keyMeasurement, keyJob, keyInstance, keyTimeout, "user", "password"},
}

// configSearchPaths lists the default config directories, highest priority first.
func configSearchPaths() []string {
	paths := []string{filepath.Join(string(filepath.Separator), "etc", appName)}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		paths = append(paths, filepath.Join(home, "etc"), filepath.Join(home, "."+appName))
	}
	return append(paths, ".")
}

// findConfig returns the first existing default config file. Only YAML
// extensions are considered so the binary "read_sma" itself never matches.
func findConfig() (string, error) {
	for _, dir := range configSearchPaths() {
		for _, ext := range []string{".yml", ".yaml"} {
			path := filepath.Join(dir, appName+ext)
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path, nil
			}
		}
	}
	return "", fmt.Errorf("no %s.yml found in %s", appName, strings.Join(configSearchPaths(), ", "))
}

func loadConfig(path string) (*appConfig, error) {
	if path == "" {
		found, err := findConfig()
		if err != nil {
			return nil, err
		}
		path = found
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}
	var file map[string]any
	if err := yaml.Unmarshal(content, &file); err != nil {
		return nil, fmt.Errorf("decode config file %s: %w", path, err)
	}

	v := viper.New()
	v.SetConfigType("yaml")
	v.SetConfigFile(path)
	v.SetEnvPrefix(envPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	if err := bindEnv(v); err != nil {
		return nil, err
	}
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("parse config file %s: %w", path, err)
	}

	config := &appConfig{Refresh: 15, LogLevel: "error"}
	enableSections(config, v, lowerKeys(file))
	if err := v.Unmarshal(config); err != nil {
		return nil, fmt.Errorf("decode config file %s: %w", path, err)
	}
	return config, config.validate()
}

func bindEnv(v *viper.Viper) error {
	keys := []string{"refresh", "log_level"}
	for section, names := range sectionKeys {
		for _, name := range names {
			keys = append(keys, section+"."+name)
		}
	}
	for _, key := range keys {
		if err := v.BindEnv(key); err != nil {
			return fmt.Errorf("bind environment variable for %s: %w", key, err)
		}
	}
	return nil
}

func lowerKeys(source map[string]any) map[string]any {
	result := make(map[string]any, len(source))
	for key, value := range source {
		result[strings.ToLower(key)] = value
	}
	return result
}

// enableSections creates the optional sections, with their defaults, which are
// configured in the file or by environment.
func enableSections(config *appConfig, v *viper.Viper, file map[string]any) {
	enabled := func(section string) bool {
		if file[section] != nil {
			return true
		}
		for _, name := range sectionKeys[section] {
			if v.IsSet(section + "." + name) {
				return true
			}
		}
		return false
	}
	if enabled("homemanager") {
		config.HomeManager = &homeManagerConfig{Group: "239.12.255.254", Port: 9522, Timeout: 10}
	}
	if enabled(sectionMQTT) {
		config.MQTT = &mqttConfig{Host: sectionMQTT, Port: 1883, Topic: defaultTopic}
	}
	if enabled("victoriametrics") {
		hostname, _ := os.Hostname()
		config.VictoriaMetrics = &victoriaMetricsCfg{
			URL: "http://victoriametrics:8428", Measurement: defaultTopic, Job: "dataload", Instance: hostname, Timeout: 5,
		}
	}
}

func (c *appConfig) validate() error {
	if c.Refresh <= 0 {
		return errors.New("config error: refresh must be greater than 0")
	}
	if c.HomeManager == nil && len(c.Inverters) == 0 {
		return errors.New("config error: neither homemanager nor inverters configured")
	}
	if c.HomeManager != nil && c.HomeManager.Timeout <= 0 {
		return errors.New("config error: homemanager.timeout must be greater than 0")
	}
	names := map[string]bool{}
	for i := range c.Inverters {
		if err := c.Inverters[i].complete(); err != nil {
			return fmt.Errorf("config error: inverters[%d]: %w", i, err)
		}
		name := c.Inverters[i].Name
		if names[name] {
			return fmt.Errorf("config error: duplicate inverter name %q", name)
		}
		names[name] = true
	}
	return nil
}

// complete checks an inverter entry and fills in its defaults.
func (c *inverterConfig) complete() error {
	if c.Host == "" {
		return errors.New("host is missing")
	}
	if c.Name == "" {
		c.Name = c.Host
	}
	if strings.ContainsAny(c.Name, "/+#\r\n") {
		return fmt.Errorf("name %q must not contain /, +, # or newlines", c.Name)
	}
	if c.Port == 0 {
		c.Port = 502
	}
	if c.Unit == 0 {
		c.Unit = 3
	}
	if c.Unit < 1 || c.Unit > 247 {
		return fmt.Errorf("unit %d out of range 1-247", c.Unit)
	}
	if c.Timeout <= 0 {
		c.Timeout = 5
	}
	return nil
}
