// Command get_subscription downloads and decodes VPN subscription profiles.
package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

const maxSubscriptionSize = 10 << 20 // 10 MiB

func main() {
	envFile := flag.String("env", ".env", "path to the environment file")
	outputFile := flag.String("output", "vpn-configs.txt", "path for decoded VPN configurations")
	flag.Parse()

	if err := run(*envFile, *outputFile); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(envFile, outputFile string) error {
	if err := loadEnv(envFile); err != nil {
		return err
	}

	subscriptionURL := strings.TrimSpace(os.Getenv("VPN_SUBSCRIPTION_URL"))
	if subscriptionURL == "" {
		return errors.New("VPN_SUBSCRIPTION_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	encoded, err := download(ctx, subscriptionURL)
	if err != nil {
		return fmt.Errorf("download subscription: %w", err)
	}

	decoded, err := decodeSubscription(encoded)
	if err != nil {
		return fmt.Errorf("decode subscription: %w", err)
	}

	profiles, protocols, err := parseProfiles(decoded)
	if err != nil {
		return fmt.Errorf("parse subscription: %w", err)
	}

	if err := writePrivateFile(outputFile, decoded); err != nil {
		return fmt.Errorf("save configurations: %w", err)
	}

	fmt.Printf("Saved %d VPN configurations to %s\n", len(profiles), outputFile)
	keys := make([]string, 0, len(protocols))
	for protocol := range protocols {
		keys = append(keys, protocol)
	}
	sort.Strings(keys)
	for _, protocol := range keys {
		fmt.Printf("  %s: %d\n", protocol, protocols[protocol])
	}

	return nil
}

func loadEnv(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("invalid line in %s", path)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 && ((value[0] == '\'' && value[len(value)-1] == '\'') || (value[0] == '"' && value[len(value)-1] == '"')) {
			value = value[1 : len(value)-1]
		}
		if key == "" {
			return fmt.Errorf("empty variable name in %s", path)
		}
		if _, exists := os.LookupEnv(key); !exists {
			if err := os.Setenv(key, value); err != nil {
				return fmt.Errorf("set %s: %w", key, err)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

func download(ctx context.Context, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "vless-keenetic-setup/0.1")

	response, err := http.DefaultClient.Do(req)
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

func parseProfiles(decoded []byte) ([]*url.URL, map[string]int, error) {
	lines := strings.Split(strings.TrimSpace(string(decoded)), "\n")
	profiles := make([]*url.URL, 0, len(lines))
	protocols := make(map[string]int)

	for index, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		profile, err := url.Parse(line)
		if err != nil || profile.Scheme == "" || profile.Host == "" {
			return nil, nil, fmt.Errorf("invalid profile on line %d", index+1)
		}
		profiles = append(profiles, profile)
		protocols[strings.ToLower(profile.Scheme)]++
	}
	if len(profiles) == 0 {
		return nil, nil, errors.New("subscription contains no profiles")
	}
	return profiles, protocols, nil
}

func writePrivateFile(path string, data []byte) error {
	if len(data) == 0 || data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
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
