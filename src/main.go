// Command src keeps an Xray process configured from a VPN subscription and routing rules.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

type options struct {
	SubscriptionFile string
	CAFile           string
	DomainsFile      string
	XrayPath         string
	ConfigPath       string
	ListenAddress    string
	ListenPort       int
	Timeout          time.Duration
	RefreshInterval  time.Duration
}

type xrayProcess struct {
	command *exec.Cmd
	done    chan error
}

func main() {
	settings := options{}
	flag.StringVar(&settings.SubscriptionFile, "subscription-file", "/opt/etc/xray/subscription.url", "file containing the VPN subscription URL")
	flag.StringVar(&settings.CAFile, "ca-file", "/opt/etc/ssl/ca-certificates.crt", "PEM CA bundle for subscription HTTPS; empty uses system roots")
	flag.StringVar(&settings.DomainsFile, "domains-file", "/opt/etc/xray/youtube-domains.json", "JSON file containing domains routed through VPN")
	flag.StringVar(&settings.XrayPath, "xray", "/opt/bin/xray", "path to the Xray executable")
	flag.StringVar(&settings.ConfigPath, "config", "/opt/etc/xray/config.json", "path to the generated Xray configuration")
	flag.StringVar(&settings.ListenAddress, "listen", "192.168.2.1", "SOCKS5 listen address")
	flag.IntVar(&settings.ListenPort, "port", 1080, "SOCKS5 listen port")
	flag.DurationVar(&settings.Timeout, "timeout", 30*time.Second, "timeout for one refresh attempt")
	flag.DurationVar(&settings.RefreshInterval, "refresh", 6*time.Hour, "subscription refresh interval; zero disables periodic refresh")
	flag.Parse()

	if err := run(settings); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(settings options) error {
	if err := validateOptions(settings); err != nil {
		return err
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	changed, err := refreshConfiguration(ctx, settings)
	if err != nil {
		return err
	}
	if changed {
		fmt.Println("Activated a new validated Xray configuration.")
	} else {
		fmt.Println("The validated Xray configuration is unchanged.")
	}

	process := &xrayProcess{}
	if err := process.start(settings.XrayPath, settings.ConfigPath); err != nil {
		return err
	}
	fmt.Printf("Xray started with selective SOCKS5 routing on %s:%d\n", settings.ListenAddress, settings.ListenPort)

	var refreshChannel <-chan time.Time
	var refreshTicker *time.Ticker
	if settings.RefreshInterval > 0 {
		refreshTicker = time.NewTicker(settings.RefreshInterval)
		defer refreshTicker.Stop()
		refreshChannel = refreshTicker.C
	}

	for {
		select {
		case <-ctx.Done():
			fmt.Println("Stopping Xray.")
			return process.stop()

		case err := <-process.done:
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("Xray stopped unexpectedly: %w", err)

		case <-refreshChannel:
			changed, err := refreshConfiguration(ctx, settings)
			if err != nil {
				fmt.Fprintf(os.Stderr, "refresh failed; keeping the current Xray process: %v\n", err)
				continue
			}
			if !changed {
				fmt.Println("Refresh completed; configuration is unchanged.")
				continue
			}

			fmt.Println("Configuration changed; restarting Xray.")
			if err := process.stop(); err != nil {
				return err
			}
			if err := process.start(settings.XrayPath, settings.ConfigPath); err != nil {
				return err
			}
		}
	}
}

func validateOptions(settings options) error {
	if settings.Timeout <= 0 {
		return errors.New("timeout must be greater than zero")
	}
	if settings.RefreshInterval < 0 {
		return errors.New("refresh interval cannot be negative")
	}
	if settings.ListenPort < 1 || settings.ListenPort > 65535 {
		return fmt.Errorf("invalid SOCKS5 port %d", settings.ListenPort)
	}
	if net.ParseIP(settings.ListenAddress) == nil {
		return fmt.Errorf("invalid SOCKS5 listen address %q", settings.ListenAddress)
	}

	paths := map[string]string{
		"subscription":  settings.SubscriptionFile,
		"domain list":   settings.DomainsFile,
		"Xray":          settings.XrayPath,
		"configuration": settings.ConfigPath,
	}
	if settings.CAFile != "" {
		paths["CA bundle"] = settings.CAFile
	}
	for name, path := range paths {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("%s path must be absolute: %s", name, path)
		}
	}
	return nil
}

func refreshConfiguration(parent context.Context, settings options) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, settings.Timeout)
	defer cancel()

	profile, err := loadVLESSProfile(ctx, settings.SubscriptionFile, settings.CAFile)
	if err != nil {
		return false, err
	}
	domains, err := loadYouTubeDomains(settings.DomainsFile)
	if err != nil {
		return false, err
	}

	config := buildXrayConfig(profile, domains, settings.ListenAddress, settings.ListenPort)
	configData, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return false, fmt.Errorf("encode Xray configuration: %w", err)
	}
	configData = append(configData, '\n')

	temporaryPath, err := writeTemporaryConfig(settings.ConfigPath, configData)
	if err != nil {
		return false, err
	}
	defer os.Remove(temporaryPath)

	if err := validateXrayConfig(ctx, settings.XrayPath, temporaryPath); err != nil {
		return false, err
	}

	currentData, err := os.ReadFile(settings.ConfigPath)
	if err == nil && bytes.Equal(currentData, configData) {
		return false, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("read active Xray configuration: %w", err)
	}
	if err := os.Rename(temporaryPath, settings.ConfigPath); err != nil {
		return false, fmt.Errorf("activate Xray configuration: %w", err)
	}
	return true, nil
}

func writeTemporaryConfig(finalPath string, data []byte) (string, error) {
	directory := filepath.Dir(finalPath)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", fmt.Errorf("create configuration directory: %w", err)
	}

	file, err := os.CreateTemp(directory, ".config-*.json")
	if err != nil {
		return "", fmt.Errorf("create temporary configuration: %w", err)
	}
	temporaryPath := file.Name()
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		os.Remove(temporaryPath)
		return "", fmt.Errorf("protect temporary configuration: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		os.Remove(temporaryPath)
		return "", fmt.Errorf("write temporary configuration: %w", err)
	}
	if err := file.Close(); err != nil {
		os.Remove(temporaryPath)
		return "", fmt.Errorf("close temporary configuration: %w", err)
	}
	return temporaryPath, nil
}

func validateXrayConfig(ctx context.Context, xrayPath, configPath string) error {
	command := exec.CommandContext(ctx, xrayPath, "run", "-test", "-config", configPath)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("validate Xray configuration: %w: %s", err, bytes.TrimSpace(output))
	}
	return nil
}

func (process *xrayProcess) start(xrayPath, configPath string) error {
	command := exec.Command(xrayPath, "run", "-config", configPath)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Start(); err != nil {
		return fmt.Errorf("start Xray: %w", err)
	}

	process.command = command
	process.done = make(chan error, 1)
	go func() {
		process.done <- command.Wait()
	}()
	return nil
}

func (process *xrayProcess) stop() error {
	if process.command == nil || process.command.Process == nil {
		return nil
	}

	if err := process.command.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("signal Xray: %w", err)
	}

	select {
	case <-process.done:
		process.command = nil
		return nil
	case <-time.After(10 * time.Second):
		if err := process.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("kill Xray after timeout: %w", err)
		}
		<-process.done
		process.command = nil
		return nil
	}
}
