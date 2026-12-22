package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const defaultOutputPath = "youtube-domains.json"

type harEntry struct {
	Request struct {
		URL string `json:"url"`
	} `json:"request"`
}

type domainFile struct {
	Domains []string `json:"domains"`
}

func main() {
	outputPath := flag.String("output", defaultOutputPath, "path to the resulting JSON file")
	flag.Parse()

	inputPaths, err := findInputFiles(flag.Args())
	if err != nil {
		exitWithError(err)
	}

	domains := make(map[string]struct{})
	requestCount := 0

	for _, inputPath := range inputPaths {
		count, err := collectDomains(inputPath, domains)
		if err != nil {
			exitWithError(err)
		}
		requestCount += count
	}

	result := domainFile{Domains: sortedDomains(domains)}
	if err := writeJSON(*outputPath, result); err != nil {
		exitWithError(err)
	}

	fmt.Printf(
		"saved %d unique domains from %d requests to %s\n",
		len(result.Domains),
		requestCount,
		*outputPath,
	)
}

func findInputFiles(arguments []string) ([]string, error) {
	if len(arguments) > 0 {
		return arguments, nil
	}

	paths, err := filepath.Glob("*.har")
	if err != nil {
		return nil, fmt.Errorf("find HAR files: %w", err)
	}
	if len(paths) == 0 {
		return nil, errors.New("no HAR files found; pass their paths as arguments")
	}

	sort.Strings(paths)
	return paths, nil
}

func collectDomains(path string, domains map[string]struct{}) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", path, err)
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	count, err := readHAR(decoder, domains)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", path, err)
	}

	return count, nil
}

func readHAR(decoder *json.Decoder, domains map[string]struct{}) (int, error) {
	if err := expectDelimiter(decoder, '{'); err != nil {
		return 0, err
	}

	requestCount := 0
	for decoder.More() {
		key, err := readObjectKey(decoder)
		if err != nil {
			return 0, err
		}

		if key == "log" {
			count, err := readLog(decoder, domains)
			if err != nil {
				return 0, err
			}
			requestCount += count
			continue
		}

		if err := skipValue(decoder); err != nil {
			return 0, err
		}
	}

	if err := expectDelimiter(decoder, '}'); err != nil {
		return 0, err
	}
	return requestCount, nil
}

func readLog(decoder *json.Decoder, domains map[string]struct{}) (int, error) {
	if err := expectDelimiter(decoder, '{'); err != nil {
		return 0, err
	}

	requestCount := 0
	for decoder.More() {
		key, err := readObjectKey(decoder)
		if err != nil {
			return 0, err
		}

		if key == "entries" {
			count, err := readEntries(decoder, domains)
			if err != nil {
				return 0, err
			}
			requestCount += count
			continue
		}

		if err := skipValue(decoder); err != nil {
			return 0, err
		}
	}

	if err := expectDelimiter(decoder, '}'); err != nil {
		return 0, err
	}
	return requestCount, nil
}

func readEntries(decoder *json.Decoder, domains map[string]struct{}) (int, error) {
	if err := expectDelimiter(decoder, '['); err != nil {
		return 0, err
	}

	requestCount := 0
	for decoder.More() {
		var entry harEntry
		if err := decoder.Decode(&entry); err != nil {
			return 0, err
		}

		requestCount++
		if domain := domainFromURL(entry.Request.URL); domain != "" {
			domains[domain] = struct{}{}
		}
	}

	if err := expectDelimiter(decoder, ']'); err != nil {
		return 0, err
	}
	return requestCount, nil
}

func domainFromURL(rawURL string) string {
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}

	domain := strings.ToLower(strings.TrimRight(parsedURL.Hostname(), "."))
	if domain == "" || net.ParseIP(domain) != nil {
		return ""
	}

	return domain
}

func sortedDomains(domains map[string]struct{}) []string {
	result := make([]string, 0, len(domains))
	for domain := range domains {
		result = append(result, domain)
	}
	sort.Strings(result)
	return result
}

func writeJSON(path string, value domainFile) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode JSON: %w", err)
	}
	data = append(data, '\n')

	directory := filepath.Dir(path)
	temporaryFile, err := os.CreateTemp(directory, ".domains-*.json")
	if err != nil {
		return fmt.Errorf("create temporary output: %w", err)
	}
	temporaryPath := temporaryFile.Name()
	defer os.Remove(temporaryPath)

	if _, err := temporaryFile.Write(data); err != nil {
		temporaryFile.Close()
		return fmt.Errorf("write temporary output: %w", err)
	}
	if err := temporaryFile.Chmod(0o644); err != nil {
		temporaryFile.Close()
		return fmt.Errorf("set output permissions: %w", err)
	}
	if err := temporaryFile.Close(); err != nil {
		return fmt.Errorf("close temporary output: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}

	return nil
}

func expectDelimiter(decoder *json.Decoder, expected json.Delim) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok || delimiter != expected {
		return fmt.Errorf("expected %q, got %v", expected, token)
	}
	return nil
}

func readObjectKey(decoder *json.Decoder) (string, error) {
	token, err := decoder.Token()
	if err != nil {
		return "", err
	}
	key, ok := token.(string)
	if !ok {
		return "", fmt.Errorf("expected object key, got %v", token)
	}
	return key, nil
}

func skipValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}

	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}

	switch delimiter {
	case '{':
		for decoder.More() {
			if _, err := readObjectKey(decoder); err != nil {
				return err
			}
			if err := skipValue(decoder); err != nil {
				return err
			}
		}
		return expectDelimiter(decoder, '}')
	case '[':
		for decoder.More() {
			if err := skipValue(decoder); err != nil {
				return err
			}
		}
		return expectDelimiter(decoder, ']')
	default:
		return fmt.Errorf("unexpected delimiter %q", delimiter)
	}
}

func exitWithError(err error) {
	if errors.Is(err, io.EOF) {
		fmt.Fprintln(os.Stderr, "error: unexpected end of JSON")
	} else {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
	}
	os.Exit(1)
}
