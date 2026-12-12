// Package config loads Orrby's runtime configuration.
//
// Priority: environment variables, then built-in defaults. The config file
// written by the setup wizard will slot in between them.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds the settings the server needs to start.
type Config struct {
	Port int
	// DataDir holds the database and the server's own files (absolute path).
	DataDir string
	// BaseURL is the public URL of the instance (scheme and host, no trailing
	// slash), or "" when not set. An https URL makes session cookies Secure.
	BaseURL string
	// MountsDir holds the existing folders the setup wizard offers to mount
	// (absolute path).
	MountsDir string
	// TrustedProxies are the reverse proxies whose X-Forwarded-For is believed.
	TrustedProxies []netip.Prefix
	// HeavyJobs is how many heavy jobs (previews, content hashes, video
	// posters) may run at once, from 1 to MaxHeavyJobs.
	HeavyJobs int
	// HashMaxMBps caps the reads of the background content hashes, in
	// megabytes (10^6 bytes) a second, from 0 (no cap) to MaxHashMBps.
	HashMaxMBps int
	// ToolsListen is the host:port of the internal listener the Tools
	// service reads files from (ORRBY_TOOLS_LISTEN; "" when not set). The
	// host is the name or address of Orrby on the internal network only.
	ToolsListen string
	// ToolsURL is the Tools service (ORRBY_TOOLS_URL), with ToolsListen.
	ToolsURL string
	// ToolsSecretFile is where Orrby writes the secret the Tools service
	// asks of every job (ORRBY_TOOLS_SECRET_FILE), with ToolsListen.
	ToolsSecretFile string
	// FFmpeg and FFprobe are the programs of this machine that Orrby runs
	// itself, without the Tools container (ORRBY_FFMPEG, ORRBY_FFPROBE;
	// "" when not set).
	FFmpeg, FFprobe string
	// BackupDir is the folder of the automatic server backups
	// (ORRBY_BACKUP_DIR, an absolute path), by default
	// <DataDir>/server-backups.
	BackupDir string
}

// DefaultToolsURL is the Tools service of deploy/docker-compose.yml.
const DefaultToolsURL = "http://orrby-tools:8081"

// DefaultToolsSecretFile is the shared secret's file in the tools-secret
// volume of deploy/docker-compose.yml, the same path in both containers.
const DefaultToolsSecretFile = "/tools-secret/secret"

// MaxHeavyJobs bounds ORRBY_HEAVY_JOBS.
const MaxHeavyJobs = 64

// DefaultHashMaxMBps and MaxHashMBps are the default and the bound of
// ORRBY_HASH_MAX_MBPS.
const (
	DefaultHashMaxMBps = 50
	MaxHashMBps        = 100000
)

// DBPath is the SQLite database file inside the data directory.
func (c Config) DBPath() string {
	return filepath.Join(c.DataDir, "orrby.db")
}

// SecretKeyPath is the key the secret store encrypts with, inside the data
// directory. It must be backed up with the database.
func (c Config) SecretKeyPath() string {
	return filepath.Join(c.DataDir, "secret.key")
}

// Load reads the configuration from the environment and validates it, so that
// a bad value stops the server at startup with a clear message.
func Load() (Config, error) {
	cfg := Config{Port: 8080, DataDir: "/data", MountsDir: "/mnt", HeavyJobs: 1, HashMaxMBps: DefaultHashMaxMBps}

	if v := os.Getenv("ORRBY_PORT"); v != "" {
		port, err := strconv.Atoi(v)
		if err != nil || port < 1 || port > 65535 {
			return Config{}, fmt.Errorf("ORRBY_PORT must be a port number between 1 and 65535, got %q", v)
		}
		cfg.Port = port
	}

	if v := os.Getenv("ORRBY_DATA_DIR"); v != "" {
		dir, err := filepath.Abs(v)
		if err != nil {
			return Config{}, fmt.Errorf("ORRBY_DATA_DIR %q: %w", v, err)
		}
		cfg.DataDir = dir
	}

	cfg.BackupDir = filepath.Join(cfg.DataDir, "server-backups")
	if v := os.Getenv("ORRBY_BACKUP_DIR"); v != "" {
		if !filepath.IsAbs(v) {
			return Config{}, fmt.Errorf("ORRBY_BACKUP_DIR must be an absolute path (/backups), got %q", v)
		}
		cfg.BackupDir = filepath.Clean(v)
	}

	if v := os.Getenv("ORRBY_MOUNTS_DIR"); v != "" {
		dir, err := filepath.Abs(v)
		if err != nil {
			return Config{}, fmt.Errorf("ORRBY_MOUNTS_DIR %q: %w", v, err)
		}
		cfg.MountsDir = dir
	}

	if v := os.Getenv("ORRBY_BASE_URL"); v != "" {
		base, err := ParseBaseURL(v)
		if err != nil {
			return Config{}, err
		}
		cfg.BaseURL = base
	}

	proxies, err := ParseTrustedProxies(os.Getenv("ORRBY_TRUSTED_PROXIES"))
	if err != nil {
		return Config{}, err
	}
	cfg.TrustedProxies = proxies

	if v := os.Getenv("ORRBY_HEAVY_JOBS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxHeavyJobs {
			return Config{}, fmt.Errorf("ORRBY_HEAVY_JOBS must be a whole number between 1 and %d, got %q", MaxHeavyJobs, v)
		}
		cfg.HeavyJobs = n
	}

	if v := os.Getenv("ORRBY_HASH_MAX_MBPS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > MaxHashMBps {
			return Config{}, fmt.Errorf("ORRBY_HASH_MAX_MBPS must be a whole number between 0 (no limit) and %d, got %q", MaxHashMBps, v)
		}
		cfg.HashMaxMBps = n
	}

	if err := loadTools(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// loadTools reads the variables of the Tools service or of the local ffmpeg.
func loadTools(cfg *Config) error {
	listen, ffmpeg := os.Getenv("ORRBY_TOOLS_LISTEN"), os.Getenv("ORRBY_FFMPEG")
	if listen != "" && ffmpeg != "" {
		return errors.New("set ORRBY_TOOLS_LISTEN (the Tools container) or ORRBY_FFMPEG (ffmpeg on this machine), not both")
	}
	if listen != "" {
		if err := ParseToolsListen(listen); err != nil {
			return err
		}
		cfg.ToolsListen = listen
		cfg.ToolsURL = DefaultToolsURL
		if v := os.Getenv("ORRBY_TOOLS_URL"); v != "" {
			u, err := url.Parse(v)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
				(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
				return fmt.Errorf("ORRBY_TOOLS_URL must look like %s, got %q", DefaultToolsURL, v)
			}
			cfg.ToolsURL = strings.TrimSuffix(v, "/")
		}
		cfg.ToolsSecretFile = DefaultToolsSecretFile
		if v := os.Getenv("ORRBY_TOOLS_SECRET_FILE"); v != "" {
			if !filepath.IsAbs(v) {
				return fmt.Errorf("ORRBY_TOOLS_SECRET_FILE must be an absolute path (%s), got %q", DefaultToolsSecretFile, v)
			}
			cfg.ToolsSecretFile = filepath.Clean(v)
		}
	}
	if ffmpeg != "" {
		if !filepath.IsAbs(ffmpeg) {
			return fmt.Errorf("ORRBY_FFMPEG must be the absolute path of ffmpeg (/usr/bin/ffmpeg), got %q", ffmpeg)
		}
		cfg.FFmpeg = filepath.Clean(ffmpeg)
		cfg.FFprobe = filepath.Join(filepath.Dir(cfg.FFmpeg), "ffprobe")
		if v := os.Getenv("ORRBY_FFPROBE"); v != "" {
			if !filepath.IsAbs(v) {
				return fmt.Errorf("ORRBY_FFPROBE must be the absolute path of ffprobe, got %q", v)
			}
			cfg.FFprobe = filepath.Clean(v)
		}
	}
	return nil
}

// ParseToolsListen checks ORRBY_TOOLS_LISTEN: host:port with a host, never
// every interface (":8090", "0.0.0.0:8090"): the listener must stay on the
// internal network, out of reach of the main one.
func ParseToolsListen(v string) error {
	host, port, err := net.SplitHostPort(v)
	bad := func() error {
		return fmt.Errorf("ORRBY_TOOLS_LISTEN must be the name or address of Orrby on the internal network and a port (orrby-internal:8090), not every interface, got %q", v)
	}
	if err != nil || host == "" || strings.ContainsAny(host, "/@?# ") {
		return bad()
	}
	// Unmapped: "[::ffff:0.0.0.0]:8090" is every interface too (Go listens
	// on "[::]" for it).
	if ip, err := netip.ParseAddr(host); err == nil && ip.Unmap().IsUnspecified() {
		return bad()
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return bad()
	}
	return nil
}

// ParseBaseURL checks ORRBY_BASE_URL: an http or https URL with a host and no
// path, query or fragment. It returns it in the form a browser writes in
// Origin, which the CSRF check compares it with: no trailing slash, the
// host rebuilt from its name and a checked port, so that an empty port
// ("https://x:"), leading zeros (":0443") and the scheme's default port go.
// A port outside 1 to 65535 and an IPv6 zone ("%eth0") are refused: no
// browser sends them, and every write would then be refused.
func ParseBaseURL(v string) (string, error) {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("ORRBY_BASE_URL must look like https://files.example.com, got %q", v)
	}
	name := u.Hostname()
	if name == "" || strings.Contains(name, "%") {
		return "", fmt.Errorf("ORRBY_BASE_URL must look like https://files.example.com (a host name, no IPv6 zone), got %q", v)
	}
	host := name
	if strings.Contains(name, ":") {
		host = "[" + name + "]"
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("ORRBY_BASE_URL: the port of %q must be from 1 to 65535", v)
		}
		// Browsers leave the default port out of Origin: so must the base URL.
		if (u.Scheme != "https" || n != 443) && (u.Scheme != "http" || n != 80) {
			host += ":" + strconv.Itoa(n)
		}
	}
	return u.Scheme + "://" + host, nil
}

// ParseTrustedProxies reads ORRBY_TRUSTED_PROXIES: comma-separated IP
// addresses or CIDR ranges. An empty value trusts no proxy.
func ParseTrustedProxies(v string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for item := range strings.SplitSeq(v, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			p, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("ORRBY_TRUSTED_PROXIES: %q is not a CIDR range", item)
			}
			prefixes = append(prefixes, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(item)
		if err != nil || a.Zone() != "" {
			return nil, fmt.Errorf("ORRBY_TRUSTED_PROXIES: %q is not an IP address", item)
		}
		a = a.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(a, a.BitLen()))
	}
	return prefixes, nil
}

// PrepareDataDir creates the data directory if it is missing and checks that
// the server can write to it. Load only reads values; this touches the disk.
func PrepareDataDir(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("ORRBY_DATA_DIR %s: cannot create it: %w", dir, err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("ORRBY_DATA_DIR %s: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("ORRBY_DATA_DIR %s: not a directory", dir)
	}
	f, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return fmt.Errorf("ORRBY_DATA_DIR %s: not writable: %w", dir, err)
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}
