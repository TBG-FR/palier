// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

// Package config reads Palier's configuration from the environment.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kolapsis/palier/internal/decision"
	"github.com/kolapsis/palier/internal/notify"
)

// Config is the whole configuration of a Palier process.
type Config struct {
	Planner             string
	Decision            decision.Endpoint
	DecisionConcurrency int

	DockerHost     string
	DataDir        string
	Listen         string
	AIProvider     string
	AIURL          string
	AIKey          string
	AIModel        string
	AITimeout      time.Duration
	AIConcurrency  int
	AI             bool
	ScanInterval   time.Duration
	Maturation     time.Duration
	StableSeconds  int
	Auto           string
	WebhookURL     string
	WebhookSecret  string
	Chats          []notify.Chat
	GitHubToken    string
	GitLabToken    string
	RegistryMirror string
	DockerConfig   string
	OIDCIssuer     string
	OIDCClientID   string
	OIDCSecret     string
	OIDCAdmins     []string
	SMTPHost       string
	SMTPPort       int
	SMTPUser       string
	SMTPPassword   string
	SMTPFrom       string
	EmailTo        []string
	EmailLevel     string
	PublicURL      string
	HookSecret     string
	BackupTo       string
	BackupKeep     int
}

// Load reads the environment through getenv and applies the defaults.
func Load(getenv func(string) string) (Config, error) {
	get := func(name, def string) string {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			return v
		}
		return def
	}
	c := Config{
		DockerHost:     get("PALIER_DOCKER_HOST", "unix:///var/run/docker.sock"),
		DataDir:        get("PALIER_DATA_DIR", "/var/lib/palier"),
		Listen:         get("PALIER_LISTEN", ""),
		AIKey:          get("PALIER_AI_KEY", ""),
		AIProvider:     get("PALIER_AI_PROVIDER", "anthropic"),
		AIURL:          strings.TrimSuffix(get("PALIER_AI_URL", ""), "/"),
		AIModel:        get("PALIER_AI_MODEL", ""),
		Auto:           get("PALIER_AUTO", "all"),
		WebhookURL:     get("PALIER_WEBHOOK_URL", ""),
		WebhookSecret:  getenv("PALIER_WEBHOOK_SECRET"),
		GitHubToken:    get("PALIER_GITHUB_TOKEN", ""),
		GitLabToken:    get("PALIER_GITLAB_TOKEN", ""),
		RegistryMirror: get("PALIER_REGISTRY_MIRROR", ""),
		DockerConfig:   get("DOCKER_CONFIG", filepath.Join(get("HOME", "/"), ".docker")),
		OIDCIssuer:     get("PALIER_OIDC_ISSUER", ""),
		OIDCClientID:   get("PALIER_OIDC_CLIENT_ID", ""),
		OIDCSecret:     get("PALIER_OIDC_CLIENT_SECRET", ""),
		OIDCAdmins:     list(get("PALIER_OIDC_ADMINS", "")),
		SMTPHost:       get("PALIER_SMTP_HOST", ""),
		SMTPUser:       get("PALIER_SMTP_USER", ""),
		SMTPPassword:   getenv("PALIER_SMTP_PASSWORD"),
		SMTPFrom:       get("PALIER_SMTP_FROM", ""),
		EmailTo:        list(get("PALIER_EMAIL_TO", "")),
		EmailLevel:     get("PALIER_EMAIL_LEVEL", "info"),
		PublicURL:      strings.TrimSuffix(get("PALIER_PUBLIC_URL", ""), "/"),
		HookSecret:     get("PALIER_REGISTRY_WEBHOOK_SECRET", ""),
		BackupTo:       get("PALIER_BACKUP_TO", ""),
	}
	var errs []error
	duration := func(name, def string) time.Duration {
		d, err := time.ParseDuration(get(name, def))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s: invalid duration %q", name, get(name, def)))
		}
		return d
	}
	concurrency := func(name, def string) int {
		v, err := strconv.Atoi(get(name, def))
		if err != nil || v < 1 || v > 64 {
			errs = append(errs, fmt.Errorf("%s: expected a number between 1 and 64", name))
		}
		return v
	}
	c.AIConcurrency = concurrency("PALIER_AI_CONCURRENCY", "4")
	c.ScanInterval = duration("PALIER_SCAN_INTERVAL", "1h")
	c.Maturation = duration("PALIER_MATURATION", "72h")
	c.AITimeout = duration("PALIER_AI_TIMEOUT", "30m")
	stable, err := strconv.Atoi(get("PALIER_STABLE_SECONDS", "60"))
	if err != nil || stable <= 0 {
		errs = append(errs, fmt.Errorf("PALIER_STABLE_SECONDS: invalid number of seconds %q", get("PALIER_STABLE_SECONDS", "60")))
	}
	c.StableSeconds = stable
	keep, err := strconv.Atoi(get("PALIER_BACKUP_KEEP", "7"))
	if err != nil || keep <= 0 {
		errs = append(errs, fmt.Errorf("PALIER_BACKUP_KEEP: invalid number of backups %q", get("PALIER_BACKUP_KEEP", "7")))
	}
	c.BackupKeep = keep
	if c.BackupTo != "" && !Destination.MatchString(c.BackupTo) {
		errs = append(errs, fmt.Errorf("PALIER_BACKUP_TO: %q, expected an rclone remote and a path such as offsite:palier, the remote set by RCLONE_CONFIG_OFFSITE_TYPE and the other RCLONE_CONFIG_OFFSITE_ variables", c.BackupTo))
	}
	switch c.Auto {
	case "off", "patch", "minor", "all":
	default:
		errs = append(errs, fmt.Errorf("PALIER_AUTO: %q, expected all, minor, patch or off", c.Auto))
	}
	switch c.AIProvider {
	case "anthropic":
		c.AI = c.AIKey != ""
		if c.AIModel == "" {
			c.AIModel = "claude-sonnet-5-5"
		}
		if c.AIURL != "" {
			errs = append(errs, errors.New("PALIER_AI_URL: only with PALIER_AI_PROVIDER=openai"))
		}
	case "openai":
		c.AI = true
		if c.AIURL == "" {
			c.AIURL = "https://api.openai.com/v1"
			if c.AIKey == "" {
				errs = append(errs, errors.New("PALIER_AI_KEY: required with PALIER_AI_PROVIDER=openai, unless PALIER_AI_URL names a server without key"))
			}
		}
		if u, err := url.Parse(c.AIURL); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
			errs = append(errs, fmt.Errorf("PALIER_AI_URL: %q, expected an address such as http://ollama:11434/v1", c.AIURL))
		}
		if c.AIModel == "" {
			errs = append(errs, errors.New("PALIER_AI_MODEL: required with PALIER_AI_PROVIDER=openai"))
		}
	default:
		errs = append(errs, fmt.Errorf("PALIER_AI_PROVIDER: %q, expected anthropic or openai", c.AIProvider))
	}
	c.Planner = get("PALIER_PLANNER", "llm")
	switch c.Planner {
	case "llm":
	case "shadow", "hybrid":
		if !c.AI {
			errs = append(errs, errors.New("PALIER_PLANNER: shadow and hybrid require a configured LLM"))
		}
		if get("PALIER_DECISION_PROVIDER", "systemone") != "systemone" {
			errs = append(errs, errors.New("PALIER_DECISION_PROVIDER: expected systemone"))
		}
		c.Decision = decision.Endpoint{
			URL:     strings.TrimRight(get("PALIER_DECISION_URL", ""), "/"),
			Model:   get("PALIER_DECISION_MODEL", ""),
			Key:     get("PALIER_DECISION_KEY", ""),
			Timeout: duration("PALIER_DECISION_TIMEOUT", "30s"),
		}
		c.DecisionConcurrency = concurrency("PALIER_DECISION_CONCURRENCY", "1")
		if c.Decision.Model == "" {
			errs = append(errs, errors.New("PALIER_DECISION_MODEL: required in shadow and hybrid modes"))
		}
		u, err := url.Parse(c.Decision.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
			u.Scheme != "https" && !(u.Scheme == "http" && notify.Local(u.Hostname())) {
			errs = append(errs, errors.New("PALIER_DECISION_URL: expected an HTTPS base URL without credentials, query or fragment (HTTP allowed on local networks)"))
		}
	default:
		errs = append(errs, errors.New("PALIER_PLANNER: expected llm, shadow or hybrid"))
	}
	if _, err := strconv.Atoi(c.Listen); err == nil {
		c.Listen = ":" + c.Listen
	}
	if _, p, err := net.SplitHostPort(c.Listen); c.Listen != "" && (err != nil || p == "") {
		errs = append(errs, fmt.Errorf("PALIER_LISTEN: %q, expected a port such as 8080 or an address such as 127.0.0.1:8080", c.Listen))
	}
	port, err := strconv.Atoi(get("PALIER_SMTP_PORT", "587"))
	if err != nil || port <= 0 || port > 65535 {
		errs = append(errs, fmt.Errorf("PALIER_SMTP_PORT: invalid port %q", get("PALIER_SMTP_PORT", "587")))
	}
	c.SMTPPort = port
	if c.SMTPFrom == "" && strings.Contains(c.SMTPUser, "@") {
		c.SMTPFrom = c.SMTPUser
	}
	if c.SMTPHost != "" {
		if len(c.EmailTo) == 0 {
			errs = append(errs, errors.New("PALIER_EMAIL_TO: required with PALIER_SMTP_HOST"))
		}
		if !strings.Contains(c.SMTPFrom, "@") {
			errs = append(errs, errors.New("PALIER_SMTP_FROM: required with PALIER_SMTP_HOST, unless PALIER_SMTP_USER is an email address"))
		}
	}
	if c.EmailLevel != "alert" && c.EmailLevel != "info" {
		errs = append(errs, fmt.Errorf("PALIER_EMAIL_LEVEL: %q, expected alert or info", c.EmailLevel))
	}
	for _, t := range notify.ChatTypes {
		name := "PALIER_" + strings.ToUpper(t)
		addr := get(name+"_URL", "")
		if addr == "" {
			continue
		}
		u, err := url.Parse(addr)
		switch {
		case err != nil || u.Host == "" || u.Scheme != "https" && !(u.Scheme == "http" && notify.Local(u.Hostname())):
			errs = append(errs, fmt.Errorf("%s_URL: expected an https address (http only on a local network)", name))
		case t == "telegram" && (!strings.HasSuffix(u.Path, "/sendMessage") || u.Query().Get("chat_id") == ""):
			errs = append(errs, fmt.Errorf("%s_URL: expected https://api.telegram.org/bot<token>/sendMessage?chat_id=<chat>", name))
		}
		level := get(name+"_LEVEL", "info")
		if level != "alert" && level != "info" {
			errs = append(errs, fmt.Errorf("%s_LEVEL: %q, expected alert or info", name, level))
		}
		c.Chats = append(c.Chats, notify.Chat{Type: t, URL: addr, Level: level})
	}
	if c.WebhookSecret != "" && c.WebhookURL == "" {
		errs = append(errs, errors.New("PALIER_WEBHOOK_SECRET: only with PALIER_WEBHOOK_URL"))
	}
	if c.PublicURL != "" {
		if u, err := url.Parse(c.PublicURL); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
			errs = append(errs, fmt.Errorf("PALIER_PUBLIC_URL: %q, expected an address such as https://palier.example.com", c.PublicURL))
		}
	}
	if c.HookSecret != "" && (len(c.HookSecret) < 32 || strings.ContainsAny(c.HookSecret, "/?#%")) {
		errs = append(errs, errors.New("PALIER_REGISTRY_WEBHOOK_SECRET: at least 32 characters, without / ? # or %, for example the output of openssl rand -hex 32"))
	}
	if c.OIDCIssuer != "" {
		if u, err := url.Parse(c.OIDCIssuer); err != nil || u.Host == "" || u.Scheme != "https" && !(u.Scheme == "http" && localHost(u.Hostname())) {
			errs = append(errs, fmt.Errorf("PALIER_OIDC_ISSUER: %q, expected an https address (http only on a local network)", c.OIDCIssuer))
		}
		if c.OIDCClientID == "" {
			errs = append(errs, errors.New("PALIER_OIDC_CLIENT_ID: required with PALIER_OIDC_ISSUER"))
		}
		if len(c.OIDCAdmins) == 0 {
			errs = append(errs, errors.New("PALIER_OIDC_ADMINS: required with PALIER_OIDC_ISSUER, otherwise nobody could sign in"))
		}
	}
	return c, errors.Join(errs...)
}

// Destination matches an rclone remote with its path, without the inline parameters that could hold a secret.
var Destination = regexp.MustCompile(`^[A-Za-z0-9_.+@][A-Za-z0-9_.+@-]*:`)

func list(v string) []string {
	var out []string
	for _, a := range strings.Split(v, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

func localHost(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}
