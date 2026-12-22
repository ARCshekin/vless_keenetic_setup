// Command router_agent refreshes an Xray configuration and then starts Xray.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const maxSubscriptionSize = 10 << 20 // 10 MiB

type options struct {
	SubscriptionFile string
	XrayPath         string
	ConfigPath       string
	ListenAddress    string
	ListenPort       int
	Timeout          time.Duration
}

type vlessProfile struct {
	Server      string
	Port        int
	ID          string
	Encryption  string
	Flow        string
	Fingerprint string
	ServerName  string
	PublicKey   string
	ShortID     string
	SpiderX     string
}

type xrayConfig struct {
	Log       logConfig  `json:"log"`
	Inbounds  []inbound  `json:"inbounds"`
	Outbounds []outbound `json:"outbounds"`
}

type logConfig struct {
	LogLevel string `json:"loglevel"`
}

type inbound struct {
	Tag      string        `json:"tag"`
	Listen   string        `json:"listen"`
	Port     int           `json:"port"`
	Protocol string        `json:"protocol"`
	Settings socksSettings `json:"settings"`
}

type socksSettings struct {
	Auth string `json:"auth"`
	UDP  bool   `json:"udp"`
}

type outbound struct {
	Tag            string         `json:"tag"`
	Protocol       string         `json:"protocol"`
	Settings       vlessSettings  `json:"settings"`
	StreamSettings streamSettings `json:"streamSettings"`
}

type vlessSettings struct {
	Address    string `json:"address"`
	Port       int    `json:"port"`
	ID         string `json:"id"`
	Encryption string `json:"encryption"`
	Flow       string `json:"flow,omitempty"`
}

type streamSettings struct {
	Network         string          `json:"network"`
	Security        string          `json:"security"`
	RealitySettings realitySettings `json:"realitySettings"`
}

type realitySettings struct {
	Show        bool   `json:"show"`
	Fingerprint string `json:"fingerprint"`
	ServerName  string `json:"serverName"`
	PublicKey   string `json:"publicKey"`
	ShortID     string `json:"shortId"`
	SpiderX     string `json:"spiderX"`
}

func main() {
	settings := options{}
	flag.StringVar(&settings.SubscriptionFile, "subscription-file", "/opt/etc/xray/subscription.url", "file containing the VPN subscription URL")
	flag.StringVar(&settings.XrayPath, "xray", "/opt/bin/xray", "path to the Xray executable")
	flag.StringVar(&settings.ConfigPath, "config", "/opt/etc/xray/config.json", "path to the generated Xray configuration")
	flag.StringVar(&settings.ListenAddress, "listen", "192.168.2.1", "SOCKS5 listen address")
	flag.IntVar(&settings.ListenPort, "port", 1080, "SOCKS5 listen port")
	flag.DurationVar(&settings.Timeout, "timeout", 30*time.Second, "subscription download timeout")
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

	subscriptionURL, err := readSubscriptionURL(settings.SubscriptionFile)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), settings.Timeout)
	defer cancel()

	encodedSubscription, err := downloadSubscription(ctx, subscriptionURL)
	if err != nil {
		return fmt.Errorf("download subscription: %w", err)
	}
	decodedSubscription, err := decodeSubscription(encodedSubscription)
	if err != nil {
		return fmt.Errorf("decode subscription: %w", err)
	}
	profile, err := firstCompatibleProfile(decodedSubscription)
	if err != nil {
		return err
	}

	config := buildXrayConfig(profile, settings.ListenAddress, settings.ListenPort)
	configData, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("encode Xray configuration: %w", err)
	}
	configData = append(configData, '\n')

	temporaryPath, err := writeTemporaryConfig(settings.ConfigPath, configData)
	if err != nil {
		return err
	}
	defer os.Remove(temporaryPath)

	if err := validateXrayConfig(ctx, settings.XrayPath, temporaryPath); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, settings.ConfigPath); err != nil {
		return fmt.Errorf("activate Xray configuration: %w", err)
	}

	fmt.Printf("Subscription refreshed and configuration validated.\n")
	fmt.Printf("Starting Xray with SOCKS5 on %s:%d\n", settings.ListenAddress, settings.ListenPort)
	return startXray(settings.XrayPath, settings.ConfigPath)
}

func validateOptions(settings options) error {
	if settings.Timeout <= 0 {
		return errors.New("timeout must be greater than zero")
	}
	if settings.ListenPort < 1 || settings.ListenPort > 65535 {
		return fmt.Errorf("invalid SOCKS5 port %d", settings.ListenPort)
	}
	if net.ParseIP(settings.ListenAddress) == nil {
		return fmt.Errorf("invalid SOCKS5 listen address %q", settings.ListenAddress)
	}
	if !filepath.IsAbs(settings.SubscriptionFile) || !filepath.IsAbs(settings.XrayPath) || !filepath.IsAbs(settings.ConfigPath) {
		return errors.New("subscription, Xray, and configuration paths must be absolute")
	}
	return nil
}

func readSubscriptionURL(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read subscription URL: %w", err)
	}
	if len(data) > 4096 {
		return "", errors.New("subscription URL file is unexpectedly large")
	}

	address := strings.TrimSpace(string(data))
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return "", errors.New("subscription file must contain one valid HTTPS URL")
	}
	return address, nil
}

func downloadSubscription(ctx context.Context, address string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "vless-keenetic-setup/0.1")

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected HTTP status %s", response.Status)
	}

	reader := io.LimitReader(response.Body, maxSubscriptionSize+1)
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if len(body) > maxSubscriptionSize {
		return nil, fmt.Errorf("response exceeds %d bytes", maxSubscriptionSize)
	}
	return body, nil
}

func decodeSubscription(encoded []byte) ([]byte, error) {
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, string(encoded))

	decoded, err := base64.StdEncoding.DecodeString(compact)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(compact)
	}
	if err != nil {
		return nil, err
	}
	return decoded, nil
}

func firstCompatibleProfile(decoded []byte) (vlessProfile, error) {
	for index, raw := range strings.Split(strings.TrimSpace(string(decoded)), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || !strings.HasPrefix(strings.ToLower(line), "vless://") {
			continue
		}
		profile, compatible, err := parseVLESSProfile(line)
		if err != nil {
			return vlessProfile{}, fmt.Errorf("parse VLESS profile on line %d: %w", index+1, err)
		}
		if compatible {
			return profile, nil
		}
	}
	return vlessProfile{}, errors.New("no compatible VLESS Reality TCP profile found")
}

func parseVLESSProfile(raw string) (vlessProfile, bool, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return vlessProfile{}, false, err
	}
	if !strings.EqualFold(parsed.Scheme, "vless") {
		return vlessProfile{}, false, nil
	}

	query := parsed.Query()
	security := strings.ToLower(query.Get("security"))
	transport := strings.ToLower(query.Get("type"))
	if security != "reality" || (transport != "tcp" && transport != "raw") {
		return vlessProfile{}, false, nil
	}

	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port < 1 || port > 65535 {
		return vlessProfile{}, false, errors.New("invalid server port")
	}
	if parsed.User == nil || parsed.User.Username() == "" {
		return vlessProfile{}, false, errors.New("missing VLESS user ID")
	}

	serverName := query.Get("sni")
	publicKey := query.Get("pbk")
	if parsed.Hostname() == "" || serverName == "" || publicKey == "" {
		return vlessProfile{}, false, errors.New("missing Reality server, SNI, or public key")
	}

	encryption := query.Get("encryption")
	if encryption == "" {
		encryption = "none"
	}
	fingerprint := query.Get("fp")
	if fingerprint == "" {
		fingerprint = "chrome"
	}
	spiderX := query.Get("spx")
	if spiderX == "" {
		spiderX = "/"
	}

	return vlessProfile{
		Server:      parsed.Hostname(),
		Port:        port,
		ID:          parsed.User.Username(),
		Encryption:  encryption,
		Flow:        query.Get("flow"),
		Fingerprint: fingerprint,
		ServerName:  serverName,
		PublicKey:   publicKey,
		ShortID:     query.Get("sid"),
		SpiderX:     spiderX,
	}, true, nil
}

func buildXrayConfig(profile vlessProfile, listenAddress string, listenPort int) xrayConfig {
	return xrayConfig{
		Log: logConfig{LogLevel: "warning"},
		Inbounds: []inbound{
			{
				Tag:      "socks-in",
				Listen:   listenAddress,
				Port:     listenPort,
				Protocol: "socks",
				Settings: socksSettings{Auth: "noauth", UDP: false},
			},
		},
		Outbounds: []outbound{
			{
				Tag:      "vless-out",
				Protocol: "vless",
				Settings: vlessSettings{
					Address:    profile.Server,
					Port:       profile.Port,
					ID:         profile.ID,
					Encryption: profile.Encryption,
					Flow:       profile.Flow,
				},
				StreamSettings: streamSettings{
					Network:  "raw",
					Security: "reality",
					RealitySettings: realitySettings{
						Show:        false,
						Fingerprint: profile.Fingerprint,
						ServerName:  profile.ServerName,
						PublicKey:   profile.PublicKey,
						ShortID:     profile.ShortID,
						SpiderX:     profile.SpiderX,
					},
				},
			},
		},
	}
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
		return fmt.Errorf("validate Xray configuration: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func startXray(xrayPath, configPath string) error {
	arguments := []string{xrayPath, "run", "-config", configPath}
	if err := syscall.Exec(xrayPath, arguments, os.Environ()); err != nil {
		return fmt.Errorf("start Xray: %w", err)
	}
	return nil
}
