package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
)

var dedicatedYouTubeSuffixes = []string{
	"googlevideo.com",
	"youtu.be",
	"youtube-nocookie.com",
	"youtube.com",
	"ytimg.com",
}

type domainFile struct {
	Domains []string `json:"domains"`
}

type xrayConfig struct {
	Log       logConfig     `json:"log"`
	Inbounds  []inbound     `json:"inbounds"`
	Outbounds []outbound    `json:"outbounds"`
	Routing   routingConfig `json:"routing"`
}

type logConfig struct {
	LogLevel string `json:"loglevel"`
}

type inbound struct {
	Tag      string         `json:"tag"`
	Listen   string         `json:"listen"`
	Port     int            `json:"port"`
	Protocol string         `json:"protocol"`
	Settings socksSettings  `json:"settings"`
	Sniffing sniffingConfig `json:"sniffing"`
}

type socksSettings struct {
	Auth string `json:"auth"`
	UDP  bool   `json:"udp"`
}

type sniffingConfig struct {
	Enabled      bool     `json:"enabled"`
	DestOverride []string `json:"destOverride"`
	RouteOnly    bool     `json:"routeOnly"`
}

type outbound struct {
	Tag            string          `json:"tag"`
	Protocol       string          `json:"protocol"`
	Settings       any             `json:"settings"`
	StreamSettings *streamSettings `json:"streamSettings,omitempty"`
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

type routingConfig struct {
	DomainStrategy string        `json:"domainStrategy"`
	Rules          []routingRule `json:"rules"`
}

type routingRule struct {
	Type        string   `json:"type"`
	Domain      []string `json:"domain,omitempty"`
	Network     string   `json:"network,omitempty"`
	OutboundTag string   `json:"outboundTag"`
}

func loadYouTubeDomains(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read YouTube domains: %w", err)
	}

	var file domainFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("decode YouTube domains: %w", err)
	}
	if len(file.Domains) == 0 {
		return nil, errors.New("YouTube domain list is empty")
	}

	unique := make(map[string]struct{}, len(file.Domains))
	for _, rawDomain := range file.Domains {
		domain := strings.ToLower(strings.Trim(strings.TrimSpace(rawDomain), "."))
		if !validDomain(domain) {
			return nil, fmt.Errorf("invalid domain %q in %s", rawDomain, path)
		}
		unique[domain] = struct{}{}
	}

	domains := make([]string, 0, len(unique))
	for domain := range unique {
		domains = append(domains, domain)
	}
	sort.Strings(domains)
	return domains, nil
}

func validDomain(domain string) bool {
	if domain == "" || len(domain) > 253 || net.ParseIP(domain) != nil || !strings.Contains(domain, ".") {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, character := range label {
			if (character < 'a' || character > 'z') && (character < '0' || character > '9') && character != '-' {
				return false
			}
		}
	}
	return true
}

func buildXrayConfig(profile vlessProfile, domains []string, listenAddress string, listenPort int) xrayConfig {
	stream := &streamSettings{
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
	}

	return xrayConfig{
		Log: logConfig{LogLevel: "info"},
		Inbounds: []inbound{
			{
				Tag:      "socks-in",
				Listen:   listenAddress,
				Port:     listenPort,
				Protocol: "socks",
				Settings: socksSettings{Auth: "noauth", UDP: true},
				Sniffing: sniffingConfig{
					Enabled:      true,
					DestOverride: []string{"http", "tls", "quic"},
					RouteOnly:    true,
				},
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
				StreamSettings: stream,
			},
			{
				Tag:      "direct-out",
				Protocol: "freedom",
				Settings: struct{}{},
			},
		},
		Routing: routingConfig{
			DomainStrategy: "AsIs",
			Rules: []routingRule{
				{
					Type:        "field",
					Domain:      xrayDomainRules(domains),
					OutboundTag: "vless-out",
				},
				{
					Type:        "field",
					Network:     "tcp,udp",
					OutboundTag: "direct-out",
				},
			},
		},
	}
}

func xrayDomainRules(domains []string) []string {
	rules := make(map[string]struct{}, len(domains))
	for _, domain := range domains {
		if suffix := dedicatedYouTubeSuffix(domain); suffix != "" {
			rules["domain:"+suffix] = struct{}{}
			continue
		}
		rules["full:"+domain] = struct{}{}
	}

	result := make([]string, 0, len(rules))
	for rule := range rules {
		result = append(result, rule)
	}
	sort.Strings(result)
	return result
}

func dedicatedYouTubeSuffix(domain string) string {
	for _, suffix := range dedicatedYouTubeSuffixes {
		if domain == suffix || strings.HasSuffix(domain, "."+suffix) {
			return suffix
		}
	}
	return ""
}
