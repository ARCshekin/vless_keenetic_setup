// Command transfer_config generates an Xray client configuration from a VLESS profile.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type vlessProfile struct {
	Name        string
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
	inputFile := flag.String("input", "vpn-configs.txt", "path to decoded VPN profiles")
	outputFile := flag.String("output", "xray-config.json", "path for the generated Xray configuration")
	listenAddress := flag.String("listen", "192.168.2.1", "SOCKS5 listen address on the router")
	listenPort := flag.Int("port", 1080, "SOCKS5 listen port on the router")
	flag.Parse()

	if err := run(*inputFile, *outputFile, *listenAddress, *listenPort); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(inputFile, outputFile, listenAddress string, listenPort int) error {
	if listenPort < 1 || listenPort > 65535 {
		return fmt.Errorf("invalid SOCKS5 port %d", listenPort)
	}
	if net.ParseIP(listenAddress) == nil {
		return fmt.Errorf("invalid SOCKS5 listen address %q", listenAddress)
	}

	profile, err := readFirstCompatibleProfile(inputFile)
	if err != nil {
		return err
	}

	config := buildXrayConfig(profile, listenAddress, listenPort)
	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("encode Xray configuration: %w", err)
	}
	encoded = append(encoded, '\n')

	if err := writePrivateFile(outputFile, encoded); err != nil {
		return fmt.Errorf("save Xray configuration: %w", err)
	}

	profileName := profile.Name
	if profileName == "" {
		profileName = "unnamed profile"
	}
	fmt.Printf("Generated %s from %s\n", outputFile, profileName)
	fmt.Printf("SOCKS5 endpoint: %s:%d\n", listenAddress, listenPort)
	return nil
}

func readFirstCompatibleProfile(path string) (vlessProfile, error) {
	file, err := os.Open(path)
	if err != nil {
		return vlessProfile{}, fmt.Errorf("open %s: %w", path, err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(strings.ToLower(line), "vless://") {
			continue
		}

		profile, compatible, err := parseVLESSProfile(line)
		if err != nil {
			return vlessProfile{}, fmt.Errorf("parse VLESS profile on line %d: %w", lineNumber, err)
		}
		if compatible {
			return profile, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return vlessProfile{}, fmt.Errorf("read %s: %w", path, err)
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

	name, err := url.QueryUnescape(parsed.Fragment)
	if err != nil {
		name = parsed.Fragment
	}

	return vlessProfile{
		Name:        name,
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

func writePrivateFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}
