package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const maxSubscriptionSize = 10 << 20 // 10 MiB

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

func loadVLESSProfile(ctx context.Context, subscriptionFile, caFile string) (vlessProfile, error) {
	subscriptionURL, err := readSubscriptionURL(subscriptionFile)
	if err != nil {
		return vlessProfile{}, err
	}

	encoded, err := downloadSubscription(ctx, subscriptionURL, caFile)
	if err != nil {
		return vlessProfile{}, fmt.Errorf("download subscription: %w", err)
	}
	decoded, err := decodeSubscription(encoded)
	if err != nil {
		return vlessProfile{}, fmt.Errorf("decode subscription: %w", err)
	}

	return firstCompatibleProfile(decoded)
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

func downloadSubscription(ctx context.Context, address, caFile string) ([]byte, error) {
	client, err := newHTTPClient(caFile)
	if err != nil {
		return nil, err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "vless-keenetic-setup/0.2")

	response, err := client.Do(request)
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

func newHTTPClient(caFile string) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}

	if caFile == "" {
		return &http.Client{Transport: transport}, nil
	}

	certificateData, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read CA bundle %s: %w", caFile, err)
	}

	rootCertificates, err := x509.SystemCertPool()
	if err != nil || rootCertificates == nil {
		rootCertificates = x509.NewCertPool()
	}
	if !rootCertificates.AppendCertsFromPEM(certificateData) {
		return nil, fmt.Errorf("CA bundle %s contains no certificates", caFile)
	}
	transport.TLSClientConfig.RootCAs = rootCertificates

	return &http.Client{Transport: transport}, nil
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
