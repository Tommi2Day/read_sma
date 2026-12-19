// Package cmd implements the read_sma command.
package cmd

import (
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	prefixed "github.com/x-cray/logrus-prefixed-formatter"
)

const appName = "read_sma"

// Execute runs the root command.
func Execute() error {
	return newRootCmd().Execute()
}

func newRootCmd() *cobra.Command {
	command := &cobra.Command{
		Use:           appName + " [config-file]",
		Short:         "Log SMA Home Manager and inverter data",
		Long:          "Read SMA Home Manager (Speedwire) and inverter (Modbus TCP) data and publish it to MQTT and VictoriaMetrics.",
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          cobra.MaximumNArgs(1),
		RunE:          runRoot,
	}
	flags := command.PersistentFlags()
	flags.StringP("config", "C", "", "config file name")
	flags.String("log-level", "", "logging level (panic, fatal, error, warn, info, debug, trace)")
	flags.Bool("debug", false, "shorthand for --log-level debug")
	flags.Bool("info", false, "shorthand for --log-level info")
	command.MarkFlagsMutuallyExclusive("log-level", "debug", "info")
	command.Flags().Bool("once", false, "read and publish once, then exit")
	command.AddCommand(newVersionCmd())
	return command
}

func runRoot(command *cobra.Command, args []string) error {
	flags := command.Flags()
	path, err := flags.GetString("config")
	if err != nil {
		return err
	}
	if path == "" && len(args) > 0 {
		path = args[0]
	}
	config, err := loadConfig(path)
	if err != nil {
		return err
	}
	if level, _ := flags.GetString("log-level"); level != "" {
		config.LogLevel = level
	}
	for _, name := range []string{"debug", "info"} {
		if enabled, _ := flags.GetBool(name); enabled {
			config.LogLevel = name
		}
	}
	if err := configureLogger(config.LogLevel, command.ErrOrStderr()); err != nil {
		return err
	}
	once, err := flags.GetBool("once")
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(command.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, config, once)
}

func configureLogger(levelName string, output io.Writer) error {
	level, err := log.ParseLevel(strings.TrimSpace(levelName))
	if err != nil {
		return err
	}
	log.SetOutput(output)
	log.SetLevel(level)
	log.SetReportCaller(level >= log.DebugLevel)
	log.SetFormatter(&prefixed.TextFormatter{DisableColors: true, FullTimestamp: true, TimestampFormat: time.RFC1123})
	return nil
}
